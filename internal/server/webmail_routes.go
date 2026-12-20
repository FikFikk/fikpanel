package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"fikpanel/internal/mail"
	"fikpanel/internal/mailserver"
	"fikpanel/internal/store"
)

const (
	webmailCookieName   = "fik_webmail_session"
	webmailCookiePath   = "/webmail"
	webmailLoginTTL     = 12 * time.Hour
	webmailSSOTTL       = 4 * time.Hour
	webmailCSRFHeader = "X-Webmail-Request"
	webmailContextKey = contextKey("webmail_principal")
)

// webmailPrincipal menyimpan konteks sesi portal webmail yang telah terautentikasi dan terisolasi dari admin panel
type webmailPrincipal struct {
	Session *store.WebmailSession
	Mailbox *store.MailMailbox
	Domain  *store.MailDomain
	Secret  string
}

// getWebmailPrincipal mengekstrak principal webmail dari konteks HTTP
func getWebmailPrincipal(ctx context.Context) *webmailPrincipal {
	if p, ok := ctx.Value(webmailContextKey).(*webmailPrincipal); ok {
		return p
	}
	return nil
}

// newWebmailToken membangkitkan token sesi acak kriptografis 32-byte dalam format base64url tanpa padding
func newWebmailToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("gagal membangkitkan token sesi webmail: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// setWebmailCookie menyematkan cookie sesi webmail yang terkunci ke path /webmail
func setWebmailCookie(w http.ResponseWriter, r *http.Request, rawToken string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     webmailCookieName,
		Value:    rawToken,
		Path:     webmailCookiePath,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
		Expires:  time.Now().Add(ttl),
		MaxAge:   int(ttl.Seconds()),
	})
}

// clearWebmailCookie menghapus cookie sesi webmail dari browser
func clearWebmailCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     webmailCookieName,
		Value:    "",
		Path:     webmailCookiePath,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
	})
}

// webmailMailboxDTO menyusun representasi aman profil mailbox tanpa hash password atau secret
func webmailMailboxDTO(mb *store.MailMailbox, dom *store.MailDomain, usedBytes int64, isSSO bool) map[string]any {
	return map[string]any{
		"id":                     mb.ID,
		"email":                  mb.Email,
		"display_name":           mb.DisplayName,
		"domain":                 dom.Domain,
		"quota_mb":               mb.QuotaMB,
		"used_bytes":             usedBytes,
		"signature_html":         mb.SignatureHTML,
		"external_images_policy": mb.ExternalImagesPolicy,
		"is_sso":                 isSSO,
	}
}

// webmailAccount membentuk mail.Account lokal ber-ID negatif (-mb.ID) agar terisolasi dari akun IMAP admin
func (s *Server) webmailAccount(p *webmailPrincipal) mail.Account {
	return s.mailSrv.BuildLocalMailAccount(p.Mailbox, p.Session.IMAPUsername, p.Secret)
}

// WebmailHostIsolationMiddleware mengisolasi permintaan yang datang melalui subdomain webmail.<domain>
// (termasuk lewat Cloudflare Tunnel langsung ke port panel) agar "/" langsung diarahkan ke "/webmail/"
// dan seluruh endpoint admin (/api/*, /pma/*, /mcp, dll.) diblokir ketat dengan 404.
func (s *Server) WebmailHostIsolationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.mailSrv != nil && s.mailSrv.IsWebmailHostname(r.Context(), r.Host) {
			p := r.URL.Path
			switch {
			case p == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
				http.Redirect(w, r, "/webmail/", http.StatusFound)
				return
			case p == "/webmail" || strings.HasPrefix(p, "/webmail/") ||
				strings.HasPrefix(p, "/assets/") || p == "/favicon.svg" || p == "/healthz":
				next.ServeHTTP(w, r)
				return
			default:
				writeJSON(w, http.StatusNotFound, map[string]string{
					"error": "halaman tidak ditemukan pada portal webmail",
				})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// webmailCSRFMiddleware mewajibkan header X-Webmail-Request pada operasi mutasi portal webmail
func (s *Server) webmailCSRFMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			if r.URL.Path != "/webmail/api/auth/login" && strings.HasPrefix(r.URL.Path, "/webmail/api/") {
				val := r.Header.Get(webmailCSRFHeader)
				if val != "1" && val != "true" {
					writeJSON(w, http.StatusForbidden, map[string]string{
						"error": "header CSRF X-Webmail-Request tidak valid",
					})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// webmailAuthMiddleware memvalidasi cookie fik_webmail_session serta status aktif mailbox, domain, dan portal webmail
func (s *Server) webmailAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(webmailCookieName)
		if err != nil || cookie.Value == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sesi webmail diperlukan"})
			return
		}

		sess, secret, err := s.store.GetWebmailSession(r.Context(), cookie.Value)
		if err != nil {
			clearWebmailCookie(w, r)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sesi webmail tidak valid atau telah kedaluwarsa"})
			return
		}

		mb, err := s.store.GetMailMailbox(r.Context(), sess.MailboxID)
		if err != nil {
			_ = s.store.DeleteWebmailSession(r.Context(), cookie.Value)
			clearWebmailCookie(w, r)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "mailbox tidak ditemukan atau sesi telah dicabut"})
			return
		}

		dom, err := s.store.GetMailDomain(r.Context(), mb.DomainID)
		if err != nil || !mb.Active || !dom.Active || !dom.WebmailEnabled {
			_ = s.store.DeleteWebmailSession(r.Context(), cookie.Value)
			if s.mail != nil {
				s.mail.Forget(-mb.ID)
			}
			clearWebmailCookie(w, r)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "mailbox atau portal webmail sedang dinonaktifkan"})
			return
		}

		p := &webmailPrincipal{
			Session: sess,
			Mailbox: mb,
			Domain:  dom,
			Secret:  secret,
		}
		ctx := context.WithValue(r.Context(), webmailContextKey, p)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// registerWebmailRoutes mendaftarkan seluruh rute API portal webmail standalone yang terisolasi dari admin panel
func (s *Server) registerWebmailRoutes() {
	// Endpoint publik portal webmail (autentikasi kredensial, penukaran SSO sekali pakai, dan proxy gambar HMAC)
	s.mux.HandleFunc("POST /webmail/api/auth/login", s.handleWebmailLogin)
	s.mux.HandleFunc("GET /webmail/api/sso", s.handleWebmailSSO)
	s.mux.HandleFunc("GET /webmail/api/img", s.handleMailImageProxy)

	// Endpoint terproteksi CSRF webmail + sesi fik_webmail_session
	auth := func(h http.HandlerFunc) http.Handler {
		return s.webmailCSRFMiddleware(s.webmailAuthMiddleware(h))
	}
	s.mux.Handle("POST /webmail/api/auth/logout", auth(s.handleWebmailLogout))
	s.mux.Handle("GET /webmail/api/auth/me", auth(s.handleWebmailMe))
	s.mux.Handle("PUT /webmail/api/auth/profile", auth(s.handleWebmailUpdateProfile))

	s.mux.Handle("GET /webmail/api/folders", auth(s.handleWebmailListFolders))
	s.mux.Handle("POST /webmail/api/folders", auth(s.handleWebmailCreateFolder))
	s.mux.Handle("DELETE /webmail/api/folders", auth(s.handleWebmailDeleteFolder))

	s.mux.Handle("GET /webmail/api/messages", auth(s.handleWebmailListMessages))
	s.mux.Handle("GET /webmail/api/messages/{uid}", auth(s.handleWebmailGetMessage))
	s.mux.Handle("GET /webmail/api/messages/{uid}/attachments/{part}", auth(s.handleWebmailAttachment))
	s.mux.Handle("POST /webmail/api/messages/send", auth(s.handleWebmailSend))
	s.mux.Handle("POST /webmail/api/messages/draft", auth(s.handleWebmailSaveDraft))
	s.mux.Handle("POST /webmail/api/messages/flags", auth(s.handleWebmailFlags))
	s.mux.Handle("POST /webmail/api/messages/move", auth(s.handleWebmailMove))
	s.mux.Handle("POST /webmail/api/messages/delete", auth(s.handleWebmailDelete))
	s.mux.Handle("GET /webmail/api/events", auth(s.handleWebmailEvents))
}

// webmailRequirePrincipal memastikan principal tersedia pada konteks handler
func (s *Server) webmailRequirePrincipal(w http.ResponseWriter, r *http.Request) (*webmailPrincipal, bool) {
	p := getWebmailPrincipal(r.Context())
	if p == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sesi webmail diperlukan"})
		return nil, false
	}
	return p, true
}

// createAndSetWebmailSession membuat baris webmail_sessions baru lalu menyematkan cookie fik_webmail_session
func (s *Server) createAndSetWebmailSession(w http.ResponseWriter, r *http.Request, mb *store.MailMailbox, imapUser, plainSecret string, isSSO bool, ttl time.Duration) error {
	rawToken, err := newWebmailToken()
	if err != nil {
		return err
	}
	sess := &store.WebmailSession{
		MailboxID:    mb.ID,
		Email:        mb.Email,
		IMAPUsername: imapUser,
		IsSSO:        isSSO,
		ExpiresAt:    time.Now().Add(ttl).Unix(),
	}
	if err := s.store.CreateWebmailSession(r.Context(), rawToken, sess, plainSecret); err != nil {
		return err
	}
	setWebmailCookie(w, r, rawToken, ttl)
	return nil
}

// handleWebmailLogin memverifikasi email/password mailbox dengan rate limiting per IP dan per email
func (s *Server) handleWebmailLogin(w http.ResponseWriter, r *http.Request) {
	if s.mailSrv == nil || s.mail == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "layanan webmail belum siap"})
		return
	}

	ip := trustedClientIP(r)
	if !s.webmailLimiter.Allow(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{
			"error": "terlalu banyak percobaan login gagal, coba lagi nanti",
		})
		return
	}

	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := readMailJSON(w, r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "payload JSON tidak valid"})
		return
	}

	email := strings.ToLower(strings.TrimSpace(in.Email))
	emailKey := "mail:" + email
	if email != "" && !s.webmailLimiter.Allow(emailKey) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{
			"error": "terlalu banyak percobaan login gagal untuk alamat email ini, coba lagi nanti",
		})
		return
	}

	mb, dom, err := s.mailSrv.AuthenticateMailbox(r.Context(), email, in.Password)
	if err != nil {
		if errors.Is(err, mailserver.ErrInvalidCredentials) ||
			errors.Is(err, mailserver.ErrMailboxDisabled) ||
			errors.Is(err, mailserver.ErrValidation) {
			s.webmailLimiter.RecordFailure(ip)
			if email != "" {
				s.webmailLimiter.RecordFailure(emailKey)
			}
			_ = s.store.RecordAudit(r.Context(), "user", "webmail.login_fail", email, false, "Login webmail gagal (IP: "+ip+")", nil)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
			return
		}
		// Jangan membakar kuota rate limit atau membocorkan detail error internal database/sistem
		log.Printf("webmail login: gangguan internal: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "terjadi gangguan internal saat autentikasi webmail"})
		return
	}

	s.webmailLimiter.Reset(ip)
	s.webmailLimiter.Reset(emailKey)

	if err := s.createAndSetWebmailSession(w, r, mb, mb.Email, in.Password, false, webmailLoginTTL); err != nil {
		log.Printf("webmail login: gagal menyimpan sesi: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal membuat sesi webmail"})
		return
	}

	_ = s.store.RecordAudit(r.Context(), "user", "webmail.login", mb.Email, true, "Login webmail berhasil (IP: "+ip+")", nil)
	used := s.mailSrv.MeasureMailboxUsage(dom.Domain, mb.LocalPart)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"mailbox": webmailMailboxDTO(mb, dom, used, false),
	})
}

// handleWebmailSSO menukar token SSO sekali pakai dari panel admin menjadi sesi webmail master-user loopback
func (s *Server) handleWebmailSSO(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	wantsJSON := strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json")
	failSSO := func(msg string) {
		if wantsJSON {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": msg})
			return
		}
		http.Redirect(w, r, "/webmail/?error=sso_expired", http.StatusFound)
	}

	if s.mailSrv == nil || s.mail == nil {
		failSSO("layanan webmail belum siap")
		return
	}

	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		failSSO("token SSO webmail tidak valid atau telah kedaluwarsa")
		return
	}

	mb, _, masterSecret, err := s.mailSrv.ConsumeMailboxSSOToken(r.Context(), token)
	if err != nil {
		_ = s.store.RecordAudit(r.Context(), "user", "webmail.sso_fail", "", false, "Penukaran token SSO gagal (IP: "+trustedClientIP(r)+")", nil)
		failSSO("token SSO webmail tidak valid atau telah kedaluwarsa")
		return
	}

	imapUser := mb.Email + "*" + mailserver.MasterUserName
	if err := s.createAndSetWebmailSession(w, r, mb, imapUser, masterSecret, true, webmailSSOTTL); err != nil {
		log.Printf("webmail sso: gagal menyimpan sesi: %v", err)
		failSSO("gagal membuat sesi webmail SSO")
		return
	}

	_ = s.store.RecordAudit(r.Context(), "user", "webmail.sso_login", mb.Email, true, "Login SSO webmail berhasil", nil)
	http.Redirect(w, r, "/webmail/", http.StatusFound)
}

// handleWebmailLogout mencabut sesi aktif, menghapus cookie, dan membuang pool koneksi IMAP mailbox
func (s *Server) handleWebmailLogout(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	if cookie, err := r.Cookie(webmailCookieName); err == nil && cookie.Value != "" {
		_ = s.store.DeleteWebmailSession(r.Context(), cookie.Value)
	}
	clearWebmailCookie(w, r)
	if s.mail != nil {
		s.mail.Forget(-p.Mailbox.ID)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleWebmailMe mengembalikan profil mailbox aktif beserta pemakaian kuota Maildir saat ini
func (s *Server) handleWebmailMe(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	used := s.mailSrv.MeasureMailboxUsage(p.Domain.Domain, p.Mailbox.LocalPart)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"mailbox": webmailMailboxDTO(p.Mailbox, p.Domain, used, p.Session.IsSSO),
	})
}

// handleWebmailUpdateProfile memperbarui profil mailbox sendiri dan menerbitkan ulang sesi bila password berubah
func (s *Server) handleWebmailUpdateProfile(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}

	var in struct {
		DisplayName          string `json:"display_name"`
		SignatureHTML        string `json:"signature_html"`
		ExternalImagesPolicy string `json:"external_images_policy"`
		CurrentPassword      string `json:"current_password"`
		NewPassword          string `json:"new_password"`
	}
	if err := readMailJSON(w, r, &in); err != nil {
		writeMailError(w, err)
		return
	}

	ip := trustedClientIP(r)
	pwKey := "pw:" + strconv.FormatInt(p.Mailbox.ID, 10)
	pwIPKey := "pwip:" + ip
	if in.NewPassword != "" {
		if !s.webmailLimiter.AllowMax(pwKey, 10) || !s.webmailLimiter.AllowMax(pwIPKey, 10) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{
				"error": "terlalu banyak percobaan penggantian password gagal, coba lagi nanti",
			})
			return
		}
	}

	updated, err := s.mailSrv.UpdateOwnMailboxProfile(
		r.Context(),
		p.Mailbox.ID,
		in.DisplayName,
		in.SignatureHTML,
		in.ExternalImagesPolicy,
		in.CurrentPassword,
		in.NewPassword,
	)
	var warning string
	if err != nil {
		switch {
		case errors.Is(err, mailserver.ErrMapSyncFailed) && updated != nil:
			// Password sudah ter-commit dan sesi lama sudah dicabut; tetap lanjutkan penerbitan cookie baru
			log.Printf("webmail profile: sinkronisasi peta gagal pasca ganti password %s: %v", updated.Email, err)
			warning = "password berhasil diubah, namun sinkronisasi peta server email gagal — hubungi administrator bila koneksi IMAP bermasalah"
		case errors.Is(err, store.ErrMailMailboxNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": store.ErrMailMailboxNotFound.Error()})
			return
		case errors.Is(err, mailserver.ErrInvalidCredentials):
			if in.NewPassword != "" {
				s.webmailLimiter.RecordFailure(pwKey)
				s.webmailLimiter.RecordFailure(pwIPKey)
			}
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "password saat ini tidak cocok"})
			return
		case errors.Is(err, mailserver.ErrValidation):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		default:
			log.Printf("webmail profile: gangguan internal saat memperbarui profil mailbox %d: %v", p.Mailbox.ID, err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal memperbarui profil mailbox"})
			return
		}
	}

	isSSO := p.Session.IsSSO
	// UpdateMailMailboxProfile mencabut seluruh sesi lama saat password berubah, sehingga pemanggil wajib diberi cookie baru
	if in.NewPassword != "" {
		s.webmailLimiter.Reset(pwKey)
		s.webmailLimiter.Reset(pwIPKey)
		if err := s.createAndSetWebmailSession(w, r, updated, updated.Email, in.NewPassword, false, webmailLoginTTL); err != nil {
			log.Printf("webmail profile: gagal menerbitkan ulang sesi setelah ganti password: %v", err)
			clearWebmailCookie(w, r)
			writeJSON(w, http.StatusInternalServerError, map[string]string{
				"error": "password berhasil diubah, namun sesi baru gagal dibuat — silakan login kembali",
			})
			return
		}
		isSSO = false
		_ = s.store.RecordAudit(r.Context(), "user", "webmail.password_change", updated.Email, true, "Password mailbox diubah dari portal webmail (IP: "+ip+")", nil)
	}

	used := s.mailSrv.MeasureMailboxUsage(p.Domain.Domain, updated.LocalPart)
	w.Header().Set("Cache-Control", "no-store")
	resp := map[string]any{
		"ok":      true,
		"mailbox": webmailMailboxDTO(updated, p.Domain, used, isSSO),
	}
	if warning != "" {
		resp["warning"] = warning
	}
	writeJSON(w, http.StatusOK, resp)
}

// writeWebmailError memetakan error IMAP/SMTP portal webmail ke respons JSON yang tidak ditimpa reverse proxy/Cloudflare.
// Status 503 dipakai alih-alih 502 untuk ErrUnavailable agar pesan diagnostik JSON selalu diterima oleh browser klien.
func (s *Server) writeWebmailError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, mail.ErrUnavailable):
		log.Printf("webmail portal [%s %s]: %v", r.Method, r.URL.Path, err)
		code, msg := "imap_unavailable", "Server IMAP lokal tidak dapat dihubungi."
		if s.mailSrv != nil {
			code, msg = s.mailSrv.DiagnoseLocalIMAP(r.Context())
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": msg,
			"code":  code,
		})
	case errors.Is(err, mail.ErrAuthFailed):
		if p := getWebmailPrincipal(r.Context()); p != nil {
			log.Printf("webmail portal [%s %s]: autentikasi IMAP ditolak (email=%s sso=%t): %v", r.Method, r.URL.Path, p.Mailbox.Email, p.Session.IsSSO, err)
		} else {
			log.Printf("webmail portal [%s %s]: autentikasi IMAP ditolak: %v", r.Method, r.URL.Path, err)
		}
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{
			"error": "Autentikasi IMAP ditolak oleh Dovecot — jalankan Install Ulang Stack di FikPanel -> Mail Server atau periksa izin /etc/fikpanel & AppArmor.",
			"code":  "imap_auth_failed",
		})
	default:
		writeMailError(w, err)
	}
}

// handleWebmailListFolders mengambil daftar folder IMAP mailbox beserta jumlah pesan dan belum dibaca
func (s *Server) handleWebmailListFolders(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	folders, err := s.mail.Folders(r.Context(), s.webmailAccount(p))
	if err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}

// handleWebmailCreateFolder membuat folder IMAP baru pada mailbox aktif
func (s *Server) handleWebmailCreateFolder(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := readMailJSON(w, r, &in); err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	name, err := s.mail.CreateFolder(r.Context(), s.webmailAccount(p), in.Name)
	if err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "name": name})
}

// handleWebmailDeleteFolder menghapus folder IMAP selain INBOX dari query param ?name= atau body JSON
func (s *Server) handleWebmailDeleteFolder(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" && r.Body != nil {
		var in struct {
			Name string `json:"name"`
		}
		if err := readMailJSON(w, r, &in); err != nil {
			s.writeWebmailError(w, r, err)
			return
		}
		name = strings.TrimSpace(in.Name)
	}
	if err := s.mail.DeleteFolder(r.Context(), s.webmailAccount(p), name); err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleWebmailListMessages menampilkan satu halaman envelope pesan dengan dukungan pencarian dan filter
func (s *Server) handleWebmailListMessages(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	cursorRaw := q.Get("cursor")
	if cursorRaw == "" {
		cursorRaw = q.Get("before")
	}
	search := q.Get("search")
	if search == "" {
		search = q.Get("q")
	}
	before, _ := strconv.ParseUint(cursorRaw, 10, 32)
	limit, _ := strconv.Atoi(q.Get("limit"))
	page, err := s.mail.ListMessages(r.Context(), s.webmailAccount(p), mail.ListQuery{
		Folder:      q.Get("folder"),
		Search:      search,
		Deep:        q.Get("deep") == "1",
		UnreadOnly:  q.Get("unread") == "1",
		StarredOnly: q.Get("starred") == "1",
		Before:      uint32(before),
		Limit:       limit,
	})
	if err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// handleWebmailGetMessage memuat detail satu pesan dan menulis ulang tautan proxy gambar ke /webmail/api/img
func (s *Server) handleWebmailGetMessage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	uid, err := parseMailUID(r.PathValue("uid"))
	if err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	q := r.URL.Query()
	mode := mail.ImagesBlock
	policy := p.Mailbox.ExternalImagesPolicy
	if policy == "allow" || policy == "always" || (policy != "block" && policy != "never" && q.Get("images") == "1") {
		mode = mail.ImagesProxy
	}
	msg, err := s.mail.GetMessage(r.Context(), s.webmailAccount(p), mail.GetOptions{
		Folder:   q.Get("folder"),
		UID:      uid,
		MarkSeen: q.Get("seen") == "1",
		Images:   mode,
	})
	if err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	// Arahkan proxy gambar remote ke rute portal webmail terisolasi agar kompatibel dengan vhost webmail.<domain>
	msg.HTML = strings.ReplaceAll(msg.HTML, `src="/api/mail/img?`, `src="/webmail/api/img?`)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, msg)
}

// handleWebmailAttachment mengalirkan lampiran pesan dengan header sandbox aman
func (s *Server) handleWebmailAttachment(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	s.streamMailAttachment(w, r, s.webmailAccount(p))
}

// handleWebmailSend mengirim email melalui submission lokal dan menyimpan salinan ke Sent
func (s *Server) handleWebmailSend(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	req, err := parseComposeRequest(w, r)
	if err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	req.SaveSent = true
	res, err := s.mail.Send(r.Context(), s.webmailAccount(p), req)
	if err != nil {
		_ = s.store.RecordAudit(r.Context(), "user", "webmail.send", p.Mailbox.Email, false, "Pengiriman email webmail gagal", nil)
		s.writeWebmailError(w, r, err)
		return
	}
	n := len(req.Out.To) + len(req.Out.Cc) + len(req.Out.Bcc)
	auditCtx, cancelAudit := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	_ = s.store.RecordAudit(auditCtx, "user", "webmail.send", p.Mailbox.Email, true,
		fmt.Sprintf("Email terkirim ke %d penerima (Message-ID %s)", n, res.MessageID), nil)
	cancelAudit()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message_id": res.MessageID, "warnings": res.Warnings})
}

// handleWebmailSaveDraft menyimpan draf pesan ke folder Drafts mailbox
func (s *Server) handleWebmailSaveDraft(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	req, err := parseComposeRequest(w, r)
	if err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	uid, err := s.mail.SaveDraft(r.Context(), s.webmailAccount(p), req)
	if err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "uid": uid})
}

// handleWebmailFlags mengubah flag seen/flagged/answered pada sekumpulan pesan
func (s *Server) handleWebmailFlags(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	var in mailBatchInput
	if err := readMailJSON(w, r, &in); err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	add, err := mail.ParseFlags(in.Add)
	if err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	remove, err := mail.ParseFlags(in.Remove)
	if err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	if err := s.mail.SetFlags(r.Context(), s.webmailAccount(p), in.Folder, in.UIDs, add, remove); err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleWebmailMove memindahkan sekumpulan pesan ke folder tujuan
func (s *Server) handleWebmailMove(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	var in mailBatchInput
	if err := readMailJSON(w, r, &in); err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	if err := s.mail.Move(r.Context(), s.webmailAccount(p), in.Folder, in.UIDs, in.Target); err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleWebmailDelete memindahkan pesan ke Trash atau menghapusnya secara permanen
func (s *Server) handleWebmailDelete(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	var in mailBatchInput
	if err := readMailJSON(w, r, &in); err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	if err := s.mail.Delete(r.Context(), s.webmailAccount(p), in.Folder, in.UIDs, in.Permanent); err != nil {
		s.writeWebmailError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleWebmailEvents mengalirkan notifikasi INBOX real-time melalui SSE
func (s *Server) handleWebmailEvents(w http.ResponseWriter, r *http.Request) {
	p, ok := s.webmailRequirePrincipal(w, r)
	if !ok {
		return
	}
	s.streamMailEvents(w, r, s.webmailAccount(p))
}
