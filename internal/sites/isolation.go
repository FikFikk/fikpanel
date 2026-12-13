package sites

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"fikpanel/internal/store"
)

const siteHomesBaseDir = "/var/lib/fikpanel/site-homes"

// SiteUnixUser menghasilkan nama pengguna Unix deterministik yang sah POSIX (maks 31 karakter)
// khusus untuk satu situs, berbentuk "fik_<slug>_<hash6>" guna mencegah bentrokan lintas domain.
func SiteUnixUser(domain string) string {
	clean := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(domain, "*.")))
	if clean == "" {
		clean = "site"
	}
	sum := sha256.Sum256([]byte(clean))
	hash6 := hex.EncodeToString(sum[:3])

	var b strings.Builder
	prevUnderscore := false
	for _, r := range clean {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevUnderscore = false
		} else if !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	slug := strings.Trim(b.String(), "_")
	if slug == "" {
		slug = "site"
	}
	// Total panjang: "fik_" (4) + slug (maks 20) + "_" (1) + hash6 (6) = maks 31 karakter
	if len(slug) > 20 {
		slug = strings.TrimRight(slug[:20], "_")
		if slug == "" {
			slug = "site"
		}
	}
	return "fik_" + slug + "_" + hash6
}

// SiteHomeDir mengembalikan direktori home/cache privat (0700) milik pengguna terisolasi situs
func SiteHomeDir(domain string) string {
	return filepath.Join(siteHomesBaseDir, SiteUnixUser(domain))
}

// SitePHPPoolPath mengembalikan lokasi berkas konfigurasi pool PHP-FPM khusus situs
func SitePHPPoolPath(phpVersion, domain string) string {
	return fmt.Sprintf("/etc/php/%s/fpm/pool.d/fikpanel-%s.conf", phpVersion, SiteUnixUser(domain))
}

// SitePHPSocketPath mengembalikan lokasi Unix socket PHP-FPM khusus situs
func SitePHPSocketPath(domain string) string {
	return fmt.Sprintf("/run/php/fikpanel-%s.sock", SiteUnixUser(domain))
}

// ProjectDirForSite menentukan direktori proyek utama situs (naik satu tingkat bila root mengarah ke /public)
func ProjectDirForSite(site *store.Site) string {
	if site == nil {
		return ""
	}
	dir := strings.TrimSpace(site.RootPath)
	if dir == "" {
		return ""
	}
	if filepath.Base(dir) == "public" {
		return filepath.Dir(dir)
	}
	return dir
}

// IsSharedSystemRoot menolak penguncian kepemilikan pada direktori sistem bersama
// atau subdirektori sistem/data internal FikPanel agar tidak memutus situs lain maupun membocorkan kunci panel
func IsSharedSystemRoot(dir string) bool {
	clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(dir)))
	switch clean {
	case "", ".", "/", "/var", "/var/www", "/var/www/html",
		"/home", "/home/fikpanel", "/home/fikpanel/web", "/home/fikpanel/static",
		"/home/fikpanel/node", "/home/fikpanel/go", "/home/fikpanel/python",
		"/www", "/www/wwwroot", "/tmp":
		return true
	}
	return isProtectedSystemPrefix(clean)
}

// SiteUserExists memeriksa apakah pengguna Unix terisolasi milik domain sudah terdaftar di sistem operasi
func SiteUserExists(domain string) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	_, err := user.Lookup(SiteUnixUser(domain))
	return err == nil
}

// RenderPHPPoolConfig menghasilkan berkas konfigurasi pool PHP-FPM ondemand yang terisolasi per situs
func RenderPHPPoolConfig(domain, projectDir, phpVersion string) (string, error) {
	dom := strings.TrimSpace(domain)
	if dom == "" || strings.ContainsAny(dom, "\r\n\x00;") {
		return "", &ValidationError{Msg: "domain situs tidak valid untuk konfigurasi pool PHP-FPM"}
	}
	proj := strings.TrimSpace(projectDir)
	if proj == "" || strings.ContainsAny(proj, "\r\n\x00;") {
		return "", &ValidationError{Msg: "direktori proyek situs tidak valid untuk konfigurasi pool PHP-FPM"}
	}
	if phpVersion != "" && !phpVersionRe.MatchString(phpVersion) {
		return "", &ValidationError{Msg: "versi PHP tidak valid untuk konfigurasi pool PHP-FPM"}
	}

	proj = filepath.ToSlash(filepath.Clean(proj))
	siteUser := SiteUnixUser(dom)
	sockPath := SitePHPSocketPath(dom)
	homeDir := filepath.ToSlash(SiteHomeDir(dom))
	sessionDir := homeDir + "/sessions"
	tmpDir := homeDir + "/tmp"
	openBasedir := strings.Join([]string{proj, homeDir, "/tmp", "/usr/share/php"}, ":")

	var b strings.Builder
	fmt.Fprintf(&b, "; Pool PHP-FPM terisolasi yang dikelola otomatis oleh FikPanel untuk %s\n", dom)
	fmt.Fprintf(&b, "[%s]\n", siteUser)
	fmt.Fprintf(&b, "user = %s\n", siteUser)
	fmt.Fprintf(&b, "group = %s\n\n", siteUser)
	fmt.Fprintf(&b, "; Socket hanya dapat diakses oleh Nginx (www-data) dan pemilik pool\n")
	fmt.Fprintf(&b, "listen = %s\n", sockPath)
	fmt.Fprintf(&b, "listen.owner = www-data\n")
	fmt.Fprintf(&b, "listen.group = www-data\n")
	fmt.Fprintf(&b, "listen.mode = 0660\n\n")
	fmt.Fprintf(&b, "; Mode ondemand agar situs menganggur memakai 0 MB RAM pada server kecil\n")
	fmt.Fprintf(&b, "pm = ondemand\n")
	fmt.Fprintf(&b, "pm.max_children = 8\n")
	fmt.Fprintf(&b, "pm.process_idle_timeout = 30s\n")
	fmt.Fprintf(&b, "pm.max_requests = 500\n\n")
	fmt.Fprintf(&b, "chdir = %s\n", proj)
	fmt.Fprintf(&b, "env[HOME] = %s\n", homeDir)
	fmt.Fprintf(&b, "env[TMP] = %s\n", tmpDir)
	fmt.Fprintf(&b, "env[TMPDIR] = %s\n", tmpDir)
	fmt.Fprintf(&b, "env[TEMP] = %s\n\n", tmpDir)
	fmt.Fprintf(&b, "; Batasi akses berkas PHP ke folder proyek dan direktori sesi/temporer privat situs\n")
	fmt.Fprintf(&b, "php_admin_value[open_basedir] = %s\n", openBasedir)
	fmt.Fprintf(&b, "php_admin_value[session.save_path] = %s\n", sessionDir)
	fmt.Fprintf(&b, "php_admin_value[upload_tmp_dir] = %s\n", tmpDir)
	fmt.Fprintf(&b, "php_admin_value[sys_temp_dir] = %s\n", tmpDir)
	fmt.Fprintf(&b, "php_admin_flag[expose_php] = off\n")
	fmt.Fprintf(&b, "php_admin_flag[allow_url_include] = off\n")
	fmt.Fprintf(&b, "php_admin_flag[log_errors] = on\n")
	return b.String(), nil
}

// EnsureSiteUser membuat pengguna sistem Unix khusus situs beserta direktori home/cache/sesi privat (0700).
// Bila projectDir tidak kosong dan bukan direktori bersama, izin kepemilikan folder proyek ikut diterapkan.
func EnsureSiteUser(ctx context.Context, domain, projectDir string) (string, error) {
	siteUser := SiteUnixUser(domain)
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return siteUser, nil
	}

	homeDir := SiteHomeDir(domain)
	if _, err := user.Lookup(siteUser); err != nil {
		cmd := exec.CommandContext(ctx, "useradd",
			"--system",
			"--user-group",
			"--no-create-home",
			"--home-dir", homeDir,
			"--shell", "/usr/sbin/nologin",
			siteUser,
		)
		if out, runErr := cmd.CombinedOutput(); runErr != nil {
			// Periksa ulang bila terjadi race condition pembuatan pengguna secara paralel
			if _, lookupErr := user.Lookup(siteUser); lookupErr != nil {
				return "", fmt.Errorf("gagal membuat pengguna sistem situs %s: %s (%w)", siteUser, strings.TrimSpace(string(out)), runErr)
			}
		}
	}

	// Siapkan direktori home privat situs (0711 pada induk agar tenant tidak bisa mendaftar pengguna lain)
	if err := os.MkdirAll(siteHomesBaseDir, 0o711); err == nil {
		_ = os.Chmod(siteHomesBaseDir, 0o711)
	}
	for _, sub := range []string{
		homeDir,
		filepath.Join(homeDir, "sessions"),
		filepath.Join(homeDir, "tmp"),
		filepath.Join(homeDir, ".cache"),
		filepath.Join(homeDir, ".composer"),
		filepath.Join(homeDir, ".npm"),
	} {
		_ = os.MkdirAll(sub, 0o700)
		_ = os.Chmod(sub, 0o700)
	}
	_ = exec.CommandContext(ctx, "chown", "-R", "-h", siteUser+":"+siteUser, homeDir).Run()

	if strings.TrimSpace(projectDir) != "" && !IsSharedSystemRoot(projectDir) {
		if err := ApplySitePermissions(ctx, domain, projectDir); err != nil {
			return siteUser, err
		}
	}
	return siteUser, nil
}

// ApplySitePermissions menerapkan kepemilikan dan izin berkas isolasi lintas tenant pada direktori proyek.
// Pemilik berkas adalah pengguna situs dan grup adalah www-data (mode 0750/0640, other=0) sehingga
// Nginx tetap melayani aset statis tanpa restart sementara situs lain mendapat EACCES dari kernel.
func ApplySitePermissions(ctx context.Context, domain, projectDir string) error {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return nil
	}
	proj := strings.TrimSpace(projectDir)
	if proj == "" {
		return nil
	}
	if IsSharedSystemRoot(proj) {
		return &ValidationError{Msg: fmt.Sprintf("direktori sistem bersama %s tidak dapat dikunci ke satu situs; pindahkan proyek ke folder khusus domain terlebih dahulu", proj)}
	}
	st, err := os.Lstat(proj)
	if err != nil {
		return nil
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return &ValidationError{Msg: fmt.Sprintf("direktori proyek %s tidak boleh berupa symlink", proj)}
	}
	if !st.IsDir() {
		return nil
	}
	if realProj, evalErr := filepath.EvalSymlinks(proj); evalErr == nil && IsSharedSystemRoot(realProj) {
		return &ValidationError{Msg: fmt.Sprintf("jalur kanonik direktori proyek %s mengarah ke direktori sistem terproteksi", realProj)}
	}

	siteUser := SiteUnixUser(domain)
	isolated := false
	if _, err := user.Lookup(siteUser); err == nil {
		isolated = true
	} else {
		siteUser = "www-data"
	}

	// Pastikan rantai direktori induk di bawah /home/ dapat dilintasi oleh Nginx dan pengguna situs
	if strings.HasPrefix(proj, "/home/") {
		parentDir := filepath.Dir(proj)
		parts := strings.Split(strings.TrimPrefix(parentDir, "/"), "/")
		curr := ""
		for _, part := range parts {
			if part == "" {
				continue
			}
			curr += "/" + part
			_ = os.Chmod(curr, 0o755)
		}
	}

	if isolated {
		// Kepemilikan <siteUser>:www-data dan cabut seluruh bit izin 'other' agar tenant lain ditolak kernel
		_ = exec.CommandContext(ctx, "chown", "-R", "-h", siteUser+":www-data", proj).Run()
		_ = exec.CommandContext(ctx, "chmod", "-R", "o-rwx", proj).Run()
		_ = os.Chmod(proj, 0o750)
		pubDir := filepath.Join(proj, "public")
		if pubSt, statErr := os.Lstat(pubDir); statErr == nil && pubSt.IsDir() {
			_ = os.Chmod(pubDir, 0o750)
		}

		// Buka lintasan storage/app/public untuk Nginx (symlink public/storage) sambil mengunci log/sesi/cache privat
		storageDir := filepath.Join(proj, "storage")
		if stStorage, statErr := os.Lstat(storageDir); statErr == nil && stStorage.IsDir() {
			_ = os.Chmod(storageDir, 0o750)
			if stApp, e := os.Lstat(filepath.Join(storageDir, "app")); e == nil && stApp.IsDir() {
				_ = os.Chmod(filepath.Join(storageDir, "app"), 0o750)
			}
			if stAppPub, e := os.Lstat(filepath.Join(storageDir, "app", "public")); e == nil && stAppPub.IsDir() {
				_ = exec.CommandContext(ctx, "chown", "-R", "-h", siteUser+":www-data", filepath.Join(storageDir, "app", "public")).Run()
				_ = exec.CommandContext(ctx, "chmod", "-R", "u+rwX,g+rX,o-rwx", filepath.Join(storageDir, "app", "public")).Run()
			}
		}
		for _, privDir := range []string{
			filepath.Join(proj, "storage", "logs"),
			filepath.Join(proj, "storage", "framework"),
			filepath.Join(proj, "storage", "app", "private"),
			filepath.Join(proj, "bootstrap", "cache"),
		} {
			if subSt, statErr := os.Lstat(privDir); statErr == nil && subSt.IsDir() {
				_ = exec.CommandContext(ctx, "chown", "-R", "-h", siteUser+":"+siteUser, privDir).Run()
				_ = exec.CommandContext(ctx, "chmod", "-R", "u+rwX,g+rwX,o-rwx", privDir).Run()
			}
		}

		// Kunci berkas rahasia hanya untuk pengguna situs (0600); bahkan Nginx (www-data) tidak dapat membacanya
		for _, secretName := range []string{
			".env", ".env.local", ".env.production",
			"wp-config.php", "wp-config-sample-fikpanel.php",
			"fikpanel-deploy.log",
		} {
			for _, base := range []string{proj, filepath.Join(proj, "public")} {
				secretPath := filepath.Join(base, secretName)
				if fSt, statErr := os.Lstat(secretPath); statErr == nil && fSt.Mode().IsRegular() {
					_ = exec.CommandContext(ctx, "chown", "-h", siteUser+":"+siteUser, secretPath).Run()
					_ = os.Chmod(secretPath, 0o600)
				}
			}
		}
		return nil
	}

	// Mode fallback situs lama (belum dimigrasi ke pengguna terisolasi)
	_ = exec.CommandContext(ctx, "chown", "-R", "-h", "www-data:www-data", proj).Run()
	for _, secretName := range []string{".env", "wp-config.php", "fikpanel-deploy.log"} {
		secretPath := filepath.Join(proj, secretName)
		if fSt, statErr := os.Lstat(secretPath); statErr == nil && fSt.Mode().IsRegular() {
			_ = os.Chmod(secretPath, 0o640)
		}
	}
	for _, writableSub := range []string{"storage", "bootstrap/cache"} {
		subPath := filepath.Join(proj, writableSub)
		if subSt, statErr := os.Lstat(subPath); statErr == nil && subSt.IsDir() {
			_ = exec.CommandContext(ctx, "chmod", "-R", "775", subPath).Run()
		}
	}
	return nil
}

// resolveInstalledPHPVersion memilih versi PHP-FPM terpasang yang sesuai untuk pool situs
func resolveInstalledPHPVersion(preferred string) string {
	if preferred != "" && phpVersionRe.MatchString(preferred) {
		poolDir := fmt.Sprintf("/etc/php/%s/fpm/pool.d", preferred)
		if st, err := os.Stat(poolDir); err == nil && st.IsDir() {
			return preferred
		}
	}
	dirs, _ := filepath.Glob("/etc/php/*/fpm/pool.d")
	var vers []string
	for _, d := range dirs {
		// Format: /etc/php/<ver>/fpm/pool.d
		v := filepath.Base(filepath.Dir(filepath.Dir(d)))
		if phpVersionRe.MatchString(v) {
			vers = append(vers, v)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(vers)))
	if len(vers) > 0 {
		return vers[0]
	}
	return ""
}

// EnsureSitePHPPool memasang dan memvalidasi pool PHP-FPM khusus situs dengan rollback otomatis bila gagal
func EnsureSitePHPPool(ctx context.Context, site *store.Site) (string, error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || site == nil || site.Kind != "php" {
		return "", nil
	}
	phpVer := resolveInstalledPHPVersion(site.PHPVersion)
	if phpVer == "" {
		return "", nil
	}
	projectDir := ProjectDirForSite(site)
	if projectDir == "" {
		return "", nil
	}

	// Pastikan pengguna Unix dan direktori sesi/tmp privat situs sudah tersedia
	if _, err := EnsureSiteUser(ctx, site.Domain, ""); err != nil {
		return "", err
	}

	poolConf, err := RenderPHPPoolConfig(site.Domain, projectDir, phpVer)
	if err != nil {
		return "", err
	}

	poolPath := SitePHPPoolPath(phpVer, site.Domain)
	snaps := []fileSnapshot{snapshot(poolPath)}

	// Cari pool usang milik situs yang sama pada versi PHP berbeda untuk dibersihkan
	siteUser := SiteUnixUser(site.Domain)
	var staleVersions []string
	oldMatches, _ := filepath.Glob(fmt.Sprintf("/etc/php/*/fpm/pool.d/fikpanel-%s.conf", siteUser))
	for _, oldPath := range oldMatches {
		if filepath.Clean(oldPath) == filepath.Clean(poolPath) {
			continue
		}
		snaps = append(snaps, snapshot(oldPath))
		_ = os.Remove(oldPath)
		v := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(oldPath))))
		if phpVersionRe.MatchString(v) {
			staleVersions = append(staleVersions, v)
		}
	}

	if err := atomicWrite(poolPath, []byte(poolConf), 0o644); err != nil {
		rollback(snaps)
		return "", fmt.Errorf("gagal menulis konfigurasi pool PHP-FPM: %w", err)
	}

	// Uji sintaks PHP-FPM sebelum memuat ulang layanan agar tidak memutus seluruh situs PHP
	fpmBin := fmt.Sprintf("php-fpm%s", phpVer)
	if _, lookErr := exec.LookPath(fpmBin); lookErr != nil {
		altBin := "/usr/sbin/" + fpmBin
		if _, stErr := os.Stat(altBin); stErr == nil {
			fpmBin = altBin
		} else {
			fpmBin = ""
		}
	}
	if fpmBin != "" {
		if out, testErr := exec.CommandContext(ctx, fpmBin, "-t").CombinedOutput(); testErr != nil {
			rollback(snaps)
			return "", fmt.Errorf("uji konfigurasi %s gagal: %s", fpmBin, strings.TrimSpace(string(out)))
		}
	}

	unit := fmt.Sprintf("php%s-fpm", phpVer)
	if out, relErr := exec.CommandContext(ctx, "systemctl", "reload", unit).CombinedOutput(); relErr != nil {
		// Coba restart bila layanan baru aktif atau reload tidak didukung
		if out2, restErr := exec.CommandContext(ctx, "systemctl", "restart", unit).CombinedOutput(); restErr != nil {
			rollback(snaps)
			return "", fmt.Errorf("gagal memuat ulang %s: %s / %s", unit, strings.TrimSpace(string(out)), strings.TrimSpace(string(out2)))
		}
	}
	for _, sv := range staleVersions {
		_ = exec.CommandContext(ctx, "systemctl", "reload", fmt.Sprintf("php%s-fpm", sv)).Run()
	}

	return SitePHPSocketPath(site.Domain), nil
}

// CleanupSiteIsolation menghapus pool PHP-FPM, direktori home cache, dan pengguna Unix terisolasi milik situs
func CleanupSiteIsolation(ctx context.Context, domain string) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || strings.TrimSpace(domain) == "" {
		return
	}
	siteUser := SiteUnixUser(domain)
	matches, _ := filepath.Glob(fmt.Sprintf("/etc/php/*/fpm/pool.d/fikpanel-%s.conf", siteUser))
	reloaded := map[string]bool{}
	for _, p := range matches {
		_ = os.Remove(p)
		v := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(p))))
		if phpVersionRe.MatchString(v) && !reloaded[v] {
			reloaded[v] = true
			_ = exec.CommandContext(ctx, "systemctl", "reload", fmt.Sprintf("php%s-fpm", v)).Run()
		}
	}
	_ = os.RemoveAll(SiteHomeDir(domain))
	if _, err := user.Lookup(siteUser); err == nil {
		_ = exec.CommandContext(ctx, "userdel", siteUser).Run()
	}
}

// sitePoolConfExists memeriksa apakah berkas konfigurasi pool PHP-FPM terisolasi untuk situs telah terpasang
func sitePoolConfExists(phpVersion, domain string) bool {
	if runtime.GOOS != "linux" || strings.TrimSpace(domain) == "" {
		return false
	}
	if phpVersion != "" && phpVersionRe.MatchString(phpVersion) {
		if st, err := os.Stat(SitePHPPoolPath(phpVersion, domain)); err == nil && !st.IsDir() {
			return true
		}
	}
	matches, _ := filepath.Glob(fmt.Sprintf("/etc/php/*/fpm/pool.d/fikpanel-%s.conf", SiteUnixUser(domain)))
	return len(matches) > 0
}

// InspectSiteIsolation mengembalikan status isolasi pengguna Unix dan socket PHP-FPM aktif untuk metadata API situs
func InspectSiteIsolation(site *store.Site) (unixUser string, isolated bool, phpPoolSocket string) {
	if site == nil {
		return "", false, ""
	}
	candidate := SiteUnixUser(site.Domain)
	if runtime.GOOS != "linux" {
		return "www-data", false, ""
	}
	if _, err := user.Lookup(candidate); err != nil {
		return "www-data", false, ""
	}
	unixUser = candidate
	isolated = true
	if site.Kind == "php" && sitePoolConfExists(site.PHPVersion, site.Domain) {
		phpPoolSocket = SitePHPSocketPath(site.Domain)
	}
	return unixUser, isolated, phpPoolSocket
}

// phpSocketForSite memilih socket PHP-FPM khusus situs bila pool terisolasi sudah aktif, atau fallback ke socket bersama
func phpSocketForSite(site *store.Site, mock bool) string {
	if site == nil {
		return phpSocket("")
	}
	if !mock && site.Kind == "php" {
		if sitePoolConfExists(site.PHPVersion, site.Domain) {
			return SitePHPSocketPath(site.Domain)
		}
		if st, err := os.Stat(SitePHPSocketPath(site.Domain)); err == nil && !st.IsDir() {
			return SitePHPSocketPath(site.Domain)
		}
	}
	return phpSocket(site.PHPVersion)
}

