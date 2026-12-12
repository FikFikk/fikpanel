package database

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PmaSSOSession menyimpan parameter sesi SSO sementara untuk injeksi form phpMyAdmin
type PmaSSOSession struct {
	Token     string
	Database  string
	Username  string
	Password  string
	CreatedAt time.Time
}

var (
	ssoMu       sync.RWMutex
	ssoSessions = make(map[string]PmaSSOSession)
)

// StorePmaSSOSession menyimpan sesi SSO sementara sekali pakai (berlaku 45 detik)
func StorePmaSSOSession(token, db, username, password string) {
	ssoMu.Lock()
	defer ssoMu.Unlock()
	now := time.Now()
	for k, v := range ssoSessions {
		if now.Sub(v.CreatedAt) > 45*time.Second {
			delete(ssoSessions, k)
		}
	}
	ssoSessions[token] = PmaSSOSession{
		Token:     token,
		Database:  db,
		Username:  username,
		Password:  password,
		CreatedAt: now,
	}
}

// GetPmaSSOSession mengambil sesi SSO selama masih dalam masa berlaku (45 detik)
func GetPmaSSOSession(token string) (PmaSSOSession, bool) {
	ssoMu.RLock()
	defer ssoMu.RUnlock()
	s, found := ssoSessions[token]
	if !found {
		return PmaSSOSession{}, false
	}
	if time.Since(s.CreatedAt) > 45*time.Second {
		return PmaSSOSession{}, false
	}
	return s, true
}

// ConsumePmaSSOSession mengambil dan langsung menghapus sesi SSO secara atomik (strictly single-use)
func ConsumePmaSSOSession(token string) (PmaSSOSession, bool) {
	ssoMu.Lock()
	defer ssoMu.Unlock()
	s, found := ssoSessions[token]
	if !found {
		return PmaSSOSession{}, false
	}
	delete(ssoSessions, token)
	if time.Since(s.CreatedAt) > 45*time.Second {
		return PmaSSOSession{}, false
	}
	return s, true
}

// encodeSafeJSString menyerialisasi string menjadi literal JSON/JS yang kebal breakout `</script>` dan U+2028/U+2029
func encodeSafeJSString(v string) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `""`
	}
	s := string(b)
	s = strings.ReplaceAll(s, "\u2028", `\u2028`)
	s = strings.ReplaceAll(s, "\u2029", `\u2029`)
	s = strings.ReplaceAll(s, "</", `<\/`)
	return s
}

// stripPanelSessionCookie menghapus cookie sesi utama panel sebelum proxy meneruskan request ke upstream phpMyAdmin
func stripPanelSessionCookie(cookieHeader string) string {
	if strings.TrimSpace(cookieHeader) == "" {
		return ""
	}
	parts := strings.Split(cookieHeader, ";")
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		kv := strings.SplitN(trimmed, "=", 2)
		if strings.EqualFold(strings.TrimSpace(kv[0]), "panel_session") {
			continue
		}
		kept = append(kept, trimmed)
	}
	return strings.Join(kept, "; ")
}

// PhpMyAdminDaemon mengelola siklus hidup proses PHP built-in server untuk phpMyAdmin resmi
type PhpMyAdminDaemon struct {
	mu        sync.Mutex
	cmd       *exec.Cmd
	port      int
	docRoot   string
	folder    string
	proxy     *httputil.ReverseProxy
	isStarted bool
}

// Global daemon instance untuk reverse proxy phpMyAdmin resmi (memakai port ephemeral milik proses anak sendiri)
var globalPmaDaemon = &PhpMyAdminDaemon{
	port: 0,
}

// FindPhpMyAdminLocation mencari keberadaan berkas direktori instalasi phpMyAdmin fisik
func FindPhpMyAdminLocation() (docRoot string, folder string, fullPath string, found bool) {
	// 1. Cek kandidat lokasi instalasi standar di Linux dan Windows (termasuk Laragon/XAMPP/WAMP di berbagai drive)
	candidates := []string{
		"C:\\laragon\\etc\\apps\\phpMyAdmin",
		"D:\\laragon\\etc\\apps\\phpMyAdmin",
		"E:\\laragon\\etc\\apps\\phpMyAdmin",
		"C:\\xampp\\phpMyAdmin",
		"D:\\xampp\\phpMyAdmin",
		"E:\\xampp\\phpMyAdmin",
		"C:\\wamp64\\apps\\phpmyadmin",
		"C:\\wamp\\apps\\phpmyadmin",
		"/usr/share/phpmyadmin",
		"/www/server/phpmyadmin",
		"/var/www/html/phpmyadmin",
		"/var/lib/fikpanel/phpmyadmin",
	}

	// 2. Cek direktori storage lokal workspace bila dipasang mandiri
	cwd, err := os.Getwd()
	if err == nil {
		candidates = append(candidates, filepath.Join(cwd, "storage", "phpmyadmin"))
	}

	for _, cand := range candidates {
		idx := filepath.Join(cand, "index.php")
		if _, err := os.Stat(idx); err == nil {
			parent := filepath.Dir(cand)
			base := filepath.Base(cand)
			return parent, base, cand, true
		}
	}

	return "", "", "", false
}

// findPhpBinary mencari binary PHP yang tersedia di sistem
func findPhpBinary() string {
	if p, err := exec.LookPath("php"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		candidates := []string{
			"C:\\laragon\\bin\\php\\php-8.3.28-nts-Win32-vs16-x64\\php.exe",
			"C:\\laragon\\bin\\php\\php-8.2.0-Win32-vs16-x64\\php.exe",
			"C:\\xampp\\php\\php.exe",
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
		matches, _ := filepath.Glob("C:\\laragon\\bin\\php\\*\\php.exe")
		if len(matches) > 0 {
			return matches[0]
		}
	}
	return "php"
}

// isPortListening memeriksa apakah port lokal sedang mendengarkan
func isPortListening(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 250*time.Millisecond)
	if err == nil {
		conn.Close()
		return true
	}
	return false
}

// pickFreeLoopbackPort memilih port loopback acak yang benar-benar bebas agar tidak pernah membajak/dibajak port statis
func pickFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("gagal membaca alamat port loopback bebas")
	}
	return addr.Port, nil
}

// isOwnDaemonAlive memeriksa apakah proses anak PHP milik FikPanel sendiri masih hidup dan merespons
func (d *PhpMyAdminDaemon) isOwnDaemonAlive() bool {
	if d.cmd == nil || d.cmd.Process == nil || d.port <= 0 {
		return false
	}
	if d.cmd.ProcessState != nil && d.cmd.ProcessState.Exited() {
		return false
	}
	return isPortListening(d.port)
}

// startServer menyalakan proses PHP built-in server terisolasi (hak akses unprivileged www-data, docRoot langsung ke fullPath)
func (d *PhpMyAdminDaemon) startServer() error {
	phpBin := findPhpBinary()

	// Hanya percaya instance yang benar-benar dimiliki proses anak FikPanel sendiri (cegah pembajakan port oleh tenant)
	if d.isOwnDaemonAlive() {
		d.isStarted = true
		return nil
	}

	port, err := pickFreeLoopbackPort()
	if err != nil {
		return fmt.Errorf("gagal mengalokasikan port loopback bebas untuk phpMyAdmin: %w", err)
	}
	d.port = port
	d.proxy = nil

	// Jalankan php -S dengan docRoot langsung pada direktori phpMyAdmin (bukan parent dir) serta turunkan hak akses ke www-data
	cmd := exec.Command(phpBin, "-S", fmt.Sprintf("127.0.0.1:%d", d.port), "-t", d.docRoot)
	configureUnprivilegedPHPProc(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("gagal mengeksekusi biner php (%s): %w", phpBin, err)
	}

	d.cmd = cmd
	d.isStarted = true
	go func(c *exec.Cmd) {
		_ = c.Wait()
	}(cmd)

	// Tunggu port siap mendengarkan hingga 2 detik
	ready := false
	for i := 0; i < 20; i++ {
		time.Sleep(100 * time.Millisecond)
		if isPortListening(d.port) {
			ready = true
			break
		}
	}

	if !ready {
		return fmt.Errorf("server PHP phpMyAdmin pada 127.0.0.1:%d tidak merespons dalam 2 detik", d.port)
	}

	return nil
}

// EnsurePhpMyAdminAvailable memastikan berkas fisik phpMyAdmin tersedia di server, mengunduhnya secara otomatis jika belum ada
func EnsurePhpMyAdminAvailable(ctx context.Context) (docRoot string, folder string, fullPath string, err error) {
	docRoot, folder, fullPath, found := FindPhpMyAdminLocation()
	if found {
		return docRoot, folder, fullPath, nil
	}

	// Unduh dan pasang berkas fisik phpMyAdmin secara mandiri
	_, err = InstallPhpMyAdminFiles(ctx, "5.2.1", nil)
	if err != nil {
		return "", "", "", fmt.Errorf("gagal mengunduh dan menyiapkan berkas resmi phpMyAdmin: %w", err)
	}

	docRoot, folder, fullPath, found = FindPhpMyAdminLocation()
	if !found {
		return "", "", "", fmt.Errorf("direktori fisik paket resmi phpMyAdmin tidak ditemukan setelah instalasi")
	}

	return docRoot, folder, fullPath, nil
}

// EnsurePhpMyAdminConfigSettings memastikan konfigurasi phpMyAdmin memiliki direktif penting seperti hide_db
func EnsurePhpMyAdminConfigSettings(fullPath string) {
	cfgPath := filepath.Join(fullPath, "config.inc.php")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return
	}
	content := string(data)
	if !strings.Contains(content, "hide_db") {
		hideDbDirective := "\n$cfg['Servers'][$i]['hide_db'] = '^(information_schema|performance_schema|mysql|sys)$';\n"
		if strings.Contains(content, "$cfg['Servers'][$i]['AllowNoPassword']") {
			content = strings.Replace(content, "$cfg['Servers'][$i]['AllowNoPassword'] = true;", "$cfg['Servers'][$i]['AllowNoPassword'] = true;"+hideDbDirective, 1)
		} else if strings.Contains(content, "$cfg['Servers'][$i]['compress']") {
			content = strings.Replace(content, "$cfg['Servers'][$i]['compress'] = false;", "$cfg['Servers'][$i]['compress'] = false;"+hideDbDirective, 1)
		} else {
			content += hideDbDirective
		}
		_ = os.WriteFile(cfgPath, []byte(content), 0644)
	}
}

// GetPhpMyAdminProxy mengembalikan ReverseProxy aktif yang mengarah ke instance resmi phpMyAdmin
func GetPhpMyAdminProxy() (*httputil.ReverseProxy, error) {
	globalPmaDaemon.mu.Lock()
	defer globalPmaDaemon.mu.Unlock()

	_, folder, fullPath, found := FindPhpMyAdminLocation()
	if !found {
		var err error
		_, folder, fullPath, err = EnsurePhpMyAdminAvailable(context.Background())
		if err != nil {
			return nil, fmt.Errorf("direktori fisik paket resmi phpMyAdmin tidak ditemukan di server: %w", err)
		}
	}

	EnsurePhpMyAdminConfigSettings(fullPath)

	// Gunakan fullPath sebagai docRoot agar direktori tetangga (/var/lib/fikpanel, /usr/share, /var/www/html) tidak pernah terekspos
	globalPmaDaemon.docRoot = fullPath
	globalPmaDaemon.folder = folder

	// Pastikan server PHP built-in milik FikPanel sendiri berjalan
	if !globalPmaDaemon.isOwnDaemonAlive() {
		if err := globalPmaDaemon.startServer(); err != nil {
			return nil, err
		}
	}

	if globalPmaDaemon.proxy == nil {
		targetURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", globalPmaDaemon.port))
		proxy := httputil.NewSingleHostReverseProxy(targetURL)

		originalDirector := proxy.Director
		proxy.Director = func(req *http.Request) {
			clientHost := req.Host
			clientProto := "http"
			if req.TLS != nil || req.Header.Get("X-Forwarded-Proto") == "https" {
				clientProto = "https"
			}

			originalDirector(req)
			req.Host = targetURL.Host

			// Hapus cookie sesi utama FikPanel agar tidak pernah diteruskan ke proses PHP upstream
			if rawCookie := req.Header.Get("Cookie"); rawCookie != "" {
				cleaned := stripPanelSessionCookie(rawCookie)
				if cleaned == "" {
					req.Header.Del("Cookie")
				} else {
					req.Header.Set("Cookie", cleaned)
				}
			}

			// Normalisasi path langsung ke akar fullPath phpMyAdmin
			lowerPath := strings.ToLower(req.URL.Path)
			if strings.HasPrefix(lowerPath, "/pma/") {
				req.URL.Path = "/" + req.URL.Path[5:]
			} else if lowerPath == "/pma" {
				req.URL.Path = "/"
			} else if strings.HasPrefix(lowerPath, "/phpmyadmin/") {
				req.URL.Path = "/" + req.URL.Path[12:]
			} else if lowerPath == "/phpmyadmin" {
				req.URL.Path = "/"
			}

			// Teruskan header proxy standar agar URL dan skema klien tetap konsisten
			if clientHost != "" {
				req.Header.Set("X-Forwarded-Host", clientHost)
			}
			req.Header.Set("X-Forwarded-Proto", clientProto)
			// Hapus kompresi agar proxy dapat memeriksa dan menginjeksi field login secara efisien
			req.Header.Del("Accept-Encoding")
		}

		proxy.ModifyResponse = func(resp *http.Response) error {
			// Normalisasi Location redirect agar tetap berada di bawah /phpmyadmin/
			if loc := resp.Header.Get("Location"); loc != "" {
				if strings.HasPrefix(loc, "/") && !strings.HasPrefix(strings.ToLower(loc), "/phpmyadmin/") {
					resp.Header.Set("Location", "/phpmyadmin"+loc)
				} else if strings.Contains(loc, "/"+globalPmaDaemon.folder+"/") {
					resp.Header.Set("Location", strings.Replace(loc, "/"+globalPmaDaemon.folder+"/", "/phpmyadmin/", 1))
				}
			}

			// Normalisasi path Set-Cookie agar sesi tersimpan untuk rute /phpmyadmin/
			cookies := resp.Header.Values("Set-Cookie")
			if len(cookies) > 0 {
				resp.Header.Del("Set-Cookie")
				for _, c := range cookies {
					cNorm := strings.Replace(c, "Path=/"+globalPmaDaemon.folder, "Path=/phpmyadmin", 1)
					cNorm = strings.Replace(cNorm, "path=/"+globalPmaDaemon.folder, "path=/phpmyadmin", 1)
					resp.Header.Add("Set-Cookie", cNorm)
				}
			}

			// Injeksi auto-fill HANYA dari sesi SSO server-side tervalidasi (dilarang keras memantulkan query parameter mentah ke HTML/JS)
			if strings.Contains(resp.Header.Get("Content-Type"), "text/html") && resp.Request != nil {
				bodyBytes, err := io.ReadAll(resp.Body)
				if err == nil {
					htmlStr := string(bodyBytes)
					if strings.Contains(htmlStr, "login_form") || strings.Contains(htmlStr, "input_username") {
						q := resp.Request.URL.Query()
						ssoToken := strings.TrimSpace(q.Get("sso_token"))
						var targetDb, targetUser, targetPass, targetRoute string

						if ssoToken != "" {
							if sso, ok := ConsumePmaSSOSession(ssoToken); ok {
								if sso.Database == "" || IsValidIdentifier(sso.Database) {
									targetDb = sso.Database
								}
								if sso.Username == "" || IsValidIdentifier(sso.Username) {
									targetUser = sso.Username
								}
								targetPass = sso.Password
								if targetDb != "" {
									targetRoute = "/database/structure"
								}
							}
						}

						if targetUser != "" || targetDb != "" {
							// 1. Matikan autocomplete peramban agar tidak menginjeksi kredensial usang
							htmlStr = strings.Replace(htmlStr, `<form method="post" id="login_form"`, `<form method="post" id="login_form" autocomplete="off"`, 1)
							htmlStr = strings.Replace(htmlStr, `id="input_username"`, `id="input_username" autocomplete="off"`, 1)
							htmlStr = strings.Replace(htmlStr, `id="input_password"`, `id="input_password" autocomplete="new-password"`, 1)

							// 2. Isi field username secara langsung di HTML
							if targetUser != "" {
								escapedUser := html.EscapeString(targetUser)
								htmlStr = strings.Replace(htmlStr, `id="input_username" value=""`, fmt.Sprintf(`id="input_username" value="%s"`, escapedUser), 1)
								htmlStr = strings.Replace(htmlStr, `name="pma_username" id="input_username" value=""`, fmt.Sprintf(`name="pma_username" id="input_username" value="%s"`, escapedUser), 1)
							}

							// 3. Isi field password bila tersedia di sesi SSO
							if targetPass != "" {
								escapedPass := html.EscapeString(targetPass)
								htmlStr = strings.Replace(htmlStr, `id="input_password" value=""`, fmt.Sprintf(`id="input_password" value="%s"`, escapedPass), 1)
								htmlStr = strings.Replace(htmlStr, `name="pma_password" id="input_password" value=""`, fmt.Sprintf(`name="pma_password" id="input_password" value="%s"`, escapedPass), 1)
							}

							// 4. Kunci rute dan target database saat form login dikirim
							if targetRoute == "" && targetDb != "" {
								targetRoute = "/database/structure"
							}
							if targetRoute != "" {
								htmlStr = strings.Replace(htmlStr, `<input type="hidden" name="route" value="/">`, fmt.Sprintf(`<input type="hidden" name="route" value="%s">`, html.EscapeString(targetRoute)), 1)
							}
							if targetDb != "" {
								if !strings.Contains(htmlStr, `name="db"`) {
									htmlStr = strings.Replace(htmlStr, `<input type="hidden" name="server" value="1">`, fmt.Sprintf(`<input type="hidden" name="db" value="%s"><input type="hidden" name="server" value="1">`, html.EscapeString(targetDb)), 1)
								}
								htmlStr = strings.Replace(htmlStr, `action="index.php?route=/"`, fmt.Sprintf(`action="index.php?route=%s&db=%s"`, url.QueryEscape(targetRoute), url.QueryEscape(targetDb)), 1)

								// Badge visual database di header kartu login
								badgeHtml := fmt.Sprintf(`<div class="card-header d-flex justify-content-between align-items-center"><span>Log in <span style="font-size:11px;font-weight:600;color:#235a81;background:#e2e8f0;padding:2px 8px;border-radius:4px;margin-left:8px;">Database: %s</span></span>`, html.EscapeString(targetDb))
								htmlStr = strings.Replace(htmlStr, `<div class="card-header">`, badgeHtml, 1)
							}

							// 5. Injeksi skrip klien sinkronisasi dengan encoding JSON/JS aman anti `</script>` breakout
							syncScript := fmt.Sprintf(`<script>
(function() {
  var tUser = %s;
  var tPass = %s;
  var tDb = %s;
  var tRoute = %s;
  function syncPma() {
    var u = document.getElementById('input_username');
    var p = document.getElementById('input_password');
    var form = document.getElementById('login_form');
    if (u && tUser && u.value !== tUser) {
      u.value = tUser;
      u.dispatchEvent(new Event('input', { bubbles: true }));
      u.dispatchEvent(new Event('change', { bubbles: true }));
    }
    if (p && tPass && p.value !== tPass) {
      p.value = tPass;
      p.dispatchEvent(new Event('input', { bubbles: true }));
      p.dispatchEvent(new Event('change', { bubbles: true }));
    }
    if (form) {
      if (tRoute) {
        var r = form.querySelector('input[name="route"]');
        if (r) { r.value = tRoute; }
        else {
          var ni = document.createElement('input');
          ni.type = 'hidden'; ni.name = 'route'; ni.value = tRoute;
          form.appendChild(ni);
        }
      }
      if (tDb) {
        var d = form.querySelector('input[name="db"]');
        if (d) { d.value = tDb; }
        else {
          var ni2 = document.createElement('input');
          ni2.type = 'hidden'; ni2.name = 'db'; ni2.value = tDb;
          form.appendChild(ni2);
        }
      }
    }
    // Bersihkan parameter sso_token dari URL address bar agar tidak tersisa di history peramban
    try {
      if (window.history && window.history.replaceState) {
        var uObj = new URL(window.location.href);
        if (uObj.searchParams.has('sso_token')) {
          uObj.searchParams.delete('sso_token');
          uObj.searchParams.delete('pma_username');
          window.history.replaceState({}, document.title, uObj.pathname + uObj.search);
        }
      }
    } catch (e) {}

    // Auto-submit formulir masuk secara instan saat kredensial SSO tersedia dan cocok
    if (tUser && tPass && form && !window.__pma_sso_submitted) {
      if (u && p && u.value === tUser && p.value === tPass) {
        window.__pma_sso_submitted = true;
        setTimeout(function() {
          var btn = document.getElementById('input_go');
          if (btn && typeof btn.click === 'function') {
            btn.click();
          } else if (typeof form.requestSubmit === 'function') {
            form.requestSubmit();
          } else {
            form.submit();
          }
        }, 80);
      }
    }
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', syncPma);
  } else {
    syncPma();
  }
  setTimeout(syncPma, 50);
  setTimeout(syncPma, 150);
  setTimeout(syncPma, 300);
  setTimeout(syncPma, 600);
  setTimeout(syncPma, 1000);
})();
</script>`, encodeSafeJSString(targetUser), encodeSafeJSString(targetPass), encodeSafeJSString(targetDb), encodeSafeJSString(targetRoute))

							if strings.Contains(htmlStr, "</body>") {
								htmlStr = strings.Replace(htmlStr, "</body>", syncScript+"\n</body>", 1)
							} else {
								htmlStr += syncScript
							}

							resp.Body = io.NopCloser(strings.NewReader(htmlStr))
							resp.ContentLength = int64(len(htmlStr))
							resp.Header.Set("Content-Length", strconv.Itoa(len(htmlStr)))
						} else {
							resp.Body = io.NopCloser(strings.NewReader(htmlStr))
						}
					} else {
						resp.Body = io.NopCloser(strings.NewReader(htmlStr))
					}
				}
			}
			return nil
		}

		globalPmaDaemon.proxy = proxy
	}

	return globalPmaDaemon.proxy, nil
}
