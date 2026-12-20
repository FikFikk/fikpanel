package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"fikpanel/internal/mail"
	"fikpanel/internal/mailserver"
	"fikpanel/internal/store"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

// newWebmailTestFixture menyiapkan domain email aktif, mailbox, dan MailServer manager terisolasi di TempDir
func newWebmailTestFixture(t *testing.T) (*Server, *http.Cookie, *store.MailDomain, *store.MailMailbox, func()) {
	t.Helper()
	srv, adminCookie, cleanup := setupTestServerWithCookie(t)
	tmp := t.TempDir()
	srv.mailSrv = mailserver.NewManager(mailserver.Config{
		Store:     srv.store,
		MailSvc:   srv.mail,
		Runner:    &fakeMailServerRunner{},
		Resolver:  fakeMailDNSResolver{},
		PanelPort: 1405,
		Paths: mailserver.OSPaths{
			MailConfigDir:  filepath.Join(tmp, "mailcfg"),
			VmailRoot:      filepath.Join(tmp, "vmail"),
			PostfixDir:     filepath.Join(tmp, "postfix"),
			DovecotConfDir: filepath.Join(tmp, "dovecot"),
			RspamdLocalDir: filepath.Join(tmp, "rspamd"),
			RspamdDKIMDir:  filepath.Join(tmp, "dkim"),
			Fail2banDir:    filepath.Join(tmp, "fail2ban"),
			NginxAvailDir:  filepath.Join(tmp, "sites-available"),
			NginxEnabDir:   filepath.Join(tmp, "sites-enabled"),
			LetsEncryptDir: filepath.Join(tmp, "letsencrypt"),
		},
	})

	ctx := context.Background()
	dom, _, err := srv.mailSrv.CreateDomain(ctx, "example.test", "mail.example.test", "webmail.example.test", true)
	if err != nil {
		cleanup()
		t.Fatalf("gagal membuat domain uji: %v", err)
	}
	mb, err := srv.mailSrv.CreateMailbox(ctx, dom.ID, "alice", "Secret123!", "Alice", 250)
	if err != nil {
		cleanup()
		t.Fatalf("gagal membuat mailbox uji: %v", err)
	}
	return srv, adminCookie, dom, mb, cleanup
}

// webmailReq membangun HTTP request ke portal webmail dengan header CSRF opsional dan cookie opsional
func webmailReq(method, target, body string, cookie *http.Cookie, withCSRF bool) *http.Request {
	req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if withCSRF {
		req.Header.Set("X-Webmail-Request", "1")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return req
}

// findCookie mencari cookie berdasarkan nama pada response recorder
func findCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// loginWebmailTest melakukan login mailbox dan memastikan cookie fik_webmail_session valid
func loginWebmailTest(t *testing.T, srv *Server, email, password string) *http.Cookie {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"email": email, "password": password})
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, webmailReq(http.MethodPost, "/webmail/api/auth/login", string(body), nil, false))
	if rec.Code != http.StatusOK {
		t.Fatalf("login webmail gagal: %d %s", rec.Code, rec.Body.String())
	}
	ck := findCookie(rec, webmailCookieName)
	if ck == nil || ck.Value == "" {
		t.Fatal("cookie fik_webmail_session tidak ditemukan")
	}
	return ck
}

func TestWebmailPortalLoginMeAndIsolation(t *testing.T) {
	srv, adminCookie, dom, mb, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	body, _ := json.Marshal(map[string]string{"email": mb.Email, "password": "Secret123!"})
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, webmailReq(http.MethodPost, "/webmail/api/auth/login", string(body), nil, false))
	if rec.Code != http.StatusOK {
		t.Fatalf("login gagal: %d %s", rec.Code, rec.Body.String())
	}
	ck := findCookie(rec, webmailCookieName)
	if ck == nil || ck.Value == "" {
		t.Fatal("cookie fik_webmail_session harus dikirim saat login")
	}
	// Pastikan audit webmail.login benar-benar tersimpan di audit_log dengan actor sah ('user').
	loginLogs, err := srv.store.ListAuditLogs(context.Background(), 20)
	if err != nil {
		t.Fatalf("gagal membaca audit_log pasca login webmail: %v", err)
	}
	foundLoginAudit := false
	for _, row := range loginLogs {
		if row.Action == "webmail.login" && row.Actor == "user" && row.Target == mb.Email && row.OK == 1 {
			foundLoginAudit = true
			break
		}
	}
	if !foundLoginAudit {
		t.Fatalf("baris audit webmail.login tidak ditemukan di audit_log: %+v", loginLogs)
	}
	if ck.Path != "/webmail" || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode {
		t.Fatalf("atribut cookie webmail tidak sesuai: path=%q httpOnly=%v sameSite=%v", ck.Path, ck.HttpOnly, ck.SameSite)
	}

	// Cek GET /webmail/api/auth/me
	meRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(meRec, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", ck, false))
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /webmail/api/auth/me harus 200, dapat %d %s", meRec.Code, meRec.Body.String())
	}
	var meResp struct {
		OK      bool           `json:"ok"`
		Mailbox map[string]any `json:"mailbox"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("gagal decode respons me: %v", err)
	}
	if !meResp.OK || meResp.Mailbox["email"] != mb.Email || meResp.Mailbox["domain"] != dom.Domain || meResp.Mailbox["quota_mb"] != float64(250) || meResp.Mailbox["is_sso"] != false {
		t.Fatalf("payload me tidak sesuai: %+v", meResp)
	}
	if _, ok := meResp.Mailbox["used_bytes"]; !ok {
		t.Fatalf("payload me wajib menyertakan used_bytes: %+v", meResp.Mailbox)
	}

	// Isolasi ketat: cookie fik_webmail_session wajib DITOLAK (401) pada endpoint admin panel
	for _, ep := range []string{"/api/sites", "/api/settings/preferences", "/api/mail/accounts"} {
		adminRec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, ep, nil)
		req.AddCookie(ck)
		srv.server.Handler.ServeHTTP(adminRec, req)
		if adminRec.Code != http.StatusUnauthorized {
			t.Fatalf("cookie webmail harus ditolak 401 di %s, dapat %d", ep, adminRec.Code)
		}
	}

	// Sebaliknya, cookie admin panel_session tidak boleh diterima di portal webmail
	revRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(revRec, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", adminCookie, false))
	if revRec.Code != http.StatusUnauthorized {
		t.Fatalf("cookie admin tidak boleh diterima di /webmail/api/auth/me, dapat %d", revRec.Code)
	}
}

func TestWebmailPortalCSRFAndLogout(t *testing.T) {
	srv, _, _, mb, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	ck := loginWebmailTest(t, srv, mb.Email, "Secret123!")

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/webmail/api/auth/logout", ""},
		{http.MethodPut, "/webmail/api/auth/profile", `{"display_name":"Alice Baru"}`},
		{http.MethodPost, "/webmail/api/folders", `{"name":"ArsipKu"}`},
		{http.MethodDelete, "/webmail/api/folders?name=ArsipKu", ""},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, webmailReq(tc.method, tc.path, tc.body, ck, false))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s tanpa X-Webmail-Request harus 403, dapat %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Logout dengan CSRF header sah harus mencabut sesi dan menghapus cookie
	outRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(outRec, webmailReq(http.MethodPost, "/webmail/api/auth/logout", "", ck, true))
	if outRec.Code != http.StatusOK {
		t.Fatalf("logout gagal: %d %s", outRec.Code, outRec.Body.String())
	}
	cleared := findCookie(outRec, webmailCookieName)
	if cleared == nil || cleared.MaxAge != -1 {
		t.Fatalf("logout harus menghapus cookie fik_webmail_session, dapat %+v", cleared)
	}

	meRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(meRec, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", ck, false))
	if meRec.Code != http.StatusUnauthorized {
		t.Fatalf("sesi pasca-logout harus 401, dapat %d", meRec.Code)
	}
}

func TestWebmailPortalLoginRateLimit(t *testing.T) {
	srv, _, _, mb, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	badBody, _ := json.Marshal(map[string]string{"email": mb.Email, "password": "wrong"})
	for i := range 10 {
		rec := httptest.NewRecorder()
		req := webmailReq(http.MethodPost, "/webmail/api/auth/login", string(badBody), nil, false)
		req.RemoteAddr = "203.0.113.10:12345"
		srv.server.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("percobaan gagal ke-%d harus 401, dapat %d %s", i+1, rec.Code, rec.Body.String())
		}
	}

	// Percobaan ke-11 dari IP sama wajib 429
	recIP := httptest.NewRecorder()
	reqIP := webmailReq(http.MethodPost, "/webmail/api/auth/login", string(badBody), nil, false)
	reqIP.RemoteAddr = "203.0.113.10:12345"
	srv.server.Handler.ServeHTTP(recIP, reqIP)
	if recIP.Code != http.StatusTooManyRequests {
		t.Fatalf("percobaan ke-11 dari IP sama harus 429, dapat %d %s", recIP.Code, recIP.Body.String())
	}

	// Percobaan dari IP berbeda namun email target yang sama juga wajib 429 (mitigasi brute-force terdistribusi)
	recMail := httptest.NewRecorder()
	reqMail := webmailReq(http.MethodPost, "/webmail/api/auth/login", string(badBody), nil, false)
	reqMail.RemoteAddr = "198.51.100.25:54321"
	srv.server.Handler.ServeHTTP(recMail, reqMail)
	if recMail.Code != http.StatusTooManyRequests {
		t.Fatalf("percobaan terdistribusi ke email yang sama harus 429, dapat %d %s", recMail.Code, recMail.Body.String())
	}
}

func TestWebmailPortalSSOFlowAndReplay(t *testing.T) {
	srv, adminCookie, _, mb, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	ctx := context.Background()
	adminUser, err := srv.store.GetSessionUser(ctx, adminCookie.Value)
	if err != nil {
		t.Fatalf("gagal membaca user admin: %v", err)
	}
	rawTok, _, enabled, err := srv.mailSrv.CreateMailboxSSOToken(ctx, mb.ID, adminUser.ID)
	if err != nil || !enabled {
		t.Fatalf("gagal membuat token SSO: enabled=%v err=%v", enabled, err)
	}

	// Penukaran pertama wajib 302 /webmail/ + cookie sesi is_sso=true
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, webmailReq(http.MethodGet, "/webmail/api/sso?token="+rawTok, "", nil, false))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/webmail/" {
		t.Fatalf("SSO valid harus 302 /webmail/, dapat %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("SSO wajib menyetel Referrer-Policy: no-referrer, dapat %q", got)
	}
	// Pastikan audit webmail.sso_login benar-benar tersimpan di audit_log dengan actor sah ('user').
	ssoLogs, err := srv.store.ListAuditLogs(ctx, 20)
	if err != nil {
		t.Fatalf("gagal membaca audit_log pasca SSO webmail: %v", err)
	}
	foundSSOAudit := false
	for _, row := range ssoLogs {
		if row.Action == "webmail.sso_login" && row.Actor == "user" && row.Target == mb.Email && row.OK == 1 {
			foundSSOAudit = true
			break
		}
	}
	if !foundSSOAudit {
		t.Fatalf("baris audit webmail.sso_login tidak ditemukan di audit_log: %+v", ssoLogs)
	}
	ck := findCookie(rec, webmailCookieName)
	if ck == nil || ck.Value == "" || ck.Path != "/webmail" || !ck.HttpOnly {
		t.Fatalf("SSO harus menyematkan cookie fik_webmail_session valid: %+v", ck)
	}

	meRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(meRec, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", ck, false))
	if meRec.Code != http.StatusOK || !strings.Contains(meRec.Body.String(), `"is_sso":true`) {
		t.Fatalf("sesi SSO harus aktif dengan is_sso=true, dapat %d %s", meRec.Code, meRec.Body.String())
	}

	// Replay kedua (browser redirect) wajib gagal ke /webmail/?error=sso_expired
	repBrowser := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(repBrowser, webmailReq(http.MethodGet, "/webmail/api/sso?token="+rawTok, "", nil, false))
	if repBrowser.Code != http.StatusFound || repBrowser.Header().Get("Location") != "/webmail/?error=sso_expired" {
		t.Fatalf("replay SSO harus 302 /webmail/?error=sso_expired, dapat %d loc=%q", repBrowser.Code, repBrowser.Header().Get("Location"))
	}

	// Replay dengan Accept: application/json wajib 401
	repJSON := httptest.NewRecorder()
	reqJSON := webmailReq(http.MethodGet, "/webmail/api/sso?token="+rawTok, "", nil, false)
	reqJSON.Header.Set("Accept", "application/json")
	srv.server.Handler.ServeHTTP(repJSON, reqJSON)
	if repJSON.Code != http.StatusUnauthorized {
		t.Fatalf("replay SSO JSON harus 401, dapat %d", repJSON.Code)
	}
}

func TestWebmailPortalDisabledMailboxOrDomainInvalidatesSession(t *testing.T) {
	srv, _, dom, mb, cleanup := newWebmailTestFixture(t)
	defer cleanup()
	ctx := context.Background()

	// 1. Nonaktifkan WebmailEnabled pada domain
	ck1 := loginWebmailTest(t, srv, mb.Email, "Secret123!")
	dom.WebmailEnabled = false
	if err := srv.store.UpdateMailDomainPolicy(ctx, dom); err != nil {
		t.Fatalf("gagal menonaktifkan webmail domain: %v", err)
	}
	rec1 := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec1, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", ck1, false))
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("webmail_enabled=false harus membatalkan sesi 401, dapat %d", rec1.Code)
	}

	// 2. Nonaktifkan Active pada domain
	dom.WebmailEnabled = true
	if err := srv.store.UpdateMailDomainPolicy(ctx, dom); err != nil {
		t.Fatalf("gagal mengaktifkan webmail domain: %v", err)
	}
	ck2 := loginWebmailTest(t, srv, mb.Email, "Secret123!")
	dom.Active = false
	if err := srv.store.UpdateMailDomainPolicy(ctx, dom); err != nil {
		t.Fatalf("gagal menonaktifkan domain: %v", err)
	}
	rec2 := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec2, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", ck2, false))
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("domain active=false harus membatalkan sesi 401, dapat %d", rec2.Code)
	}

	// 3. Nonaktifkan mailbox
	dom.Active = true
	if err := srv.store.UpdateMailDomainPolicy(ctx, dom); err != nil {
		t.Fatalf("gagal mengaktifkan kembali domain: %v", err)
	}
	ck3 := loginWebmailTest(t, srv, mb.Email, "Secret123!")
	if err := srv.store.UpdateMailMailbox(ctx, mb.ID, mb.DisplayName, mb.QuotaMB, false, ""); err != nil {
		t.Fatalf("gagal menonaktifkan mailbox: %v", err)
	}
	rec3 := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec3, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", ck3, false))
	if rec3.Code != http.StatusUnauthorized {
		t.Fatalf("mailbox active=false harus membatalkan sesi 401, dapat %d", rec3.Code)
	}
}

func TestWebmailPortalPasswordChangeReissuesCookie(t *testing.T) {
	srv, _, _, mb, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	c1 := loginWebmailTest(t, srv, mb.Email, "Secret123!")
	c2 := loginWebmailTest(t, srv, mb.Email, "Secret123!")

	// Password lama salah wajib ditolak 422
	badRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(badRec, webmailReq(http.MethodPut, "/webmail/api/auth/profile",
		`{"display_name":"Alice","current_password":"WrongPassword","new_password":"NewSecret456!"}`, c1, true))
	if badRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("current_password salah harus 422, dapat %d %s", badRec.Code, badRec.Body.String())
	}

	// Ganti password valid wajib mencabut sesi lama namun menerbitkan cookie baru untuk pemanggil
	okRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(okRec, webmailReq(http.MethodPut, "/webmail/api/auth/profile",
		`{"display_name":"Alice Updated","signature_html":"<b>Salam</b>","external_images_policy":"allow","current_password":"Secret123!","new_password":"NewSecret456!"}`, c1, true))
	if okRec.Code != http.StatusOK {
		t.Fatalf("ubah password gagal: %d %s", okRec.Code, okRec.Body.String())
	}
	c3 := findCookie(okRec, webmailCookieName)
	if c3 == nil || c3.Value == "" || c3.Value == c1.Value {
		t.Fatalf("ubah password harus menerbitkan cookie sesi baru: c1=%q c3=%+v", c1.Value, c3)
	}

	// Sesi lama c1 dan c2 wajib 401
	for i, old := range []*http.Cookie{c1, c2} {
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", old, false))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("sesi lama c%d harus dicabut (401), dapat %d", i+1, rec.Code)
		}
	}

	// Sesi baru c3 tetap valid dengan profil terbaru
	meRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(meRec, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", c3, false))
	if meRec.Code != http.StatusOK || !strings.Contains(meRec.Body.String(), "Alice Updated") {
		t.Fatalf("sesi baru c3 harus aktif dengan profil baru, dapat %d %s", meRec.Code, meRec.Body.String())
	}

	// Password baru berhasil login dan password lama gagal
	badLogin := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(badLogin, webmailReq(http.MethodPost, "/webmail/api/auth/login",
		fmt.Sprintf(`{"email":"%s","password":"Secret123!"}`, mb.Email), nil, false))
	if badLogin.Code != http.StatusUnauthorized {
		t.Fatalf("login password lama harus 401, dapat %d", badLogin.Code)
	}
	_ = loginWebmailTest(t, srv, mb.Email, "NewSecret456!")
}

func TestWebmailPortalImageProxyCORPExemption(t *testing.T) {
	srv, _, _, _, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/webmail/api/img?u=aHR0cHM6Ly9ldmlsLnRlc3Q&e=9999999999&s=00", nil)
	srv.server.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tanda tangan palsu di /webmail/api/img harus 403, dapat %d", rec.Code)
	}
	if rec.Header().Get("Cross-Origin-Resource-Policy") == "same-origin" {
		t.Fatal("endpoint /webmail/api/img tidak boleh memakai CORP same-origin")
	}
}

func TestWebmailPortalStaticRoutingAndCSP(t *testing.T) {
	srv, _, _, _, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	// 1. /webmail redirect 302 ke /webmail/
	recRedir := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recRedir, httptest.NewRequest(http.MethodGet, "/webmail?error=sso_expired", nil))
	if recRedir.Code != http.StatusFound || recRedir.Header().Get("Location") != "/webmail/?error=sso_expired" {
		t.Fatalf("redirect /webmail salah: %d loc=%q", recRedir.Code, recRedir.Header().Get("Location"))
	}

	// 2. Handler /webmail/ wajib menyertakan CSP ketat portal webmail
	recCSP := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recCSP, httptest.NewRequest(http.MethodGet, "/webmail/", nil))
	if got := recCSP.Header().Get("Content-Security-Policy"); got != webmailCSP {
		t.Fatalf("CSP webmail tidak sesuai:\ngot:  %s\nwant: %s", got, webmailCSP)
	}

	// 3. serveStaticWithCompression saat webmail/index.html belum dibangun wajib 404 (tidak bocor ke index admin)
	fsNoWebmail := fstest.MapFS{
		"index.html": {Data: []byte("ADMIN_PANEL")},
	}
	recMissing := httptest.NewRecorder()
	serveStaticWithCompression(recMissing, httptest.NewRequest(http.MethodGet, "/webmail/", nil), fsNoWebmail)
	if recMissing.Code != http.StatusNotFound || strings.Contains(recMissing.Body.String(), "ADMIN_PANEL") {
		t.Fatalf("tanpa webmail/index.html harus 404 tanpa fallback ke admin, dapat %d %s", recMissing.Code, recMissing.Body.String())
	}

	// 4. Saat webmail/index.html & manifest.webmanifest tersedia, sajikan dengan tepat
	fsWithWebmail := fstest.MapFS{
		"index.html":                   {Data: []byte("ADMIN_PANEL")},
		"webmail/index.html":           {Data: []byte("WEBMAIL_SPA")},
		"webmail/manifest.webmanifest": {Data: []byte(`{"name":"FikWebmail"}`)},
	}
	recSPA := httptest.NewRecorder()
	serveStaticWithCompression(recSPA, httptest.NewRequest(http.MethodGet, "/webmail/folder/inbox", nil), fsWithWebmail)
	if recSPA.Code != http.StatusOK || recSPA.Body.String() != "WEBMAIL_SPA" {
		t.Fatalf("fallback SPA webmail salah: %d %s", recSPA.Code, recSPA.Body.String())
	}
	recManifest := httptest.NewRecorder()
	serveStaticWithCompression(recManifest, httptest.NewRequest(http.MethodGet, "/webmail/manifest.webmanifest", nil), fsWithWebmail)
	if recManifest.Code != http.StatusOK || !strings.Contains(recManifest.Header().Get("Content-Type"), "application/manifest+json") {
		t.Fatalf("manifest webmail salah: %d ct=%q", recManifest.Code, recManifest.Header().Get("Content-Type"))
	}
}

func TestWebmailPortalEndToEndIMAP(t *testing.T) {
	srv, _, _, mb, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	// Jalankan IMAP in-memory (imapmemserver) di loopback
	mem := imapmemserver.New()
	user := imapmemserver.NewUser(mb.Email, "Secret123!")
	_ = user.Create("INBOX", nil)
	for _, name := range []string{"Sent", "Drafts", "Trash", "Archive"} {
		if err := user.Create(name, nil); err != nil {
			t.Fatalf("gagal membuat folder IMAP %s: %v", name, err)
		}
	}
	mem.AddUser(user)
	imapSrv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIMAP4rev2: {}},
		InsecureAuth: true,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("gagal membuka listener IMAP uji: %v", err)
	}
	go func() { _ = imapSrv.Serve(ln) }()
	defer imapSrv.Close()

	// Sambungkan mailSrv uji ke endpoint loopback imapmemserver
	tmp := t.TempDir()
	srv.mailSrv = mailserver.NewManager(mailserver.Config{
		Store:         srv.store,
		MailSvc:       srv.mail,
		Runner:        &fakeMailServerRunner{},
		Resolver:      fakeMailDNSResolver{},
		LocalIMAPHost: "127.0.0.1",
		LocalIMAPPort: ln.Addr().(*net.TCPAddr).Port,
		LocalIMAPSec:  mail.SecurityNone,
		LocalSMTPHost: "127.0.0.1",
		LocalSMTPPort: 2525,
		LocalSMTPSec:  mail.SecurityNone,
		Paths: mailserver.OSPaths{
			MailConfigDir:  filepath.Join(tmp, "mailcfg"),
			VmailRoot:      filepath.Join(tmp, "vmail"),
			PostfixDir:     filepath.Join(tmp, "postfix"),
			DovecotConfDir: filepath.Join(tmp, "dovecot"),
			RspamdLocalDir: filepath.Join(tmp, "rspamd"),
			RspamdDKIMDir:  filepath.Join(tmp, "dkim"),
			Fail2banDir:    filepath.Join(tmp, "fail2ban"),
			NginxAvailDir:  filepath.Join(tmp, "sites-available"),
			NginxEnabDir:   filepath.Join(tmp, "sites-enabled"),
			LetsEncryptDir: filepath.Join(tmp, "letsencrypt"),
		},
	})

	// Seed 2 email HTML (salah satu berbintang dan berisi gambar remote)
	rawHTML := strings.ReplaceAll(
		"From: Bob <bob@example.test>\nTo: "+mb.Email+"\nSubject: Promo Remote Image\n"+
			"Date: Mon, 01 Jan 2024 10:00:00 +0000\nMessage-ID: <img-1@example.test>\nMIME-Version: 1.0\n"+
			"Content-Type: text/html; charset=utf-8\n\n<p>Halo</p><img src=\"https://example.com/pixel.png\" alt=\"pic\">\n",
		"\n", "\r\n",
	)
	if _, err := user.Append("INBOX", strings.NewReader(rawHTML), &imap.AppendOptions{
		Flags: []imap.Flag{imap.FlagFlagged},
		Time:  time.Now(),
	}); err != nil {
		t.Fatalf("gagal seed email berbintang: %v", err)
	}
	rawPlain := strings.ReplaceAll(
		"From: Carol <carol@example.test>\nTo: "+mb.Email+"\nSubject: Pesan Biasa\n"+
			"Date: Mon, 01 Jan 2024 09:00:00 +0000\nMessage-ID: <plain-2@example.test>\nMIME-Version: 1.0\n"+
			"Content-Type: text/plain; charset=utf-8\n\nHalo polos\n",
		"\n", "\r\n",
	)
	if _, err := user.Append("INBOX", strings.NewReader(rawPlain), &imap.AppendOptions{Time: time.Now()}); err != nil {
		t.Fatalf("gagal seed email biasa: %v", err)
	}

	ck := loginWebmailTest(t, srv, mb.Email, "Secret123!")

	// 1. GET /webmail/api/folders
	fRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(fRec, webmailReq(http.MethodGet, "/webmail/api/folders", "", ck, false))
	if fRec.Code != http.StatusOK || !strings.Contains(fRec.Body.String(), `"INBOX"`) {
		t.Fatalf("GET /webmail/api/folders gagal: %d %s", fRec.Code, fRec.Body.String())
	}

	// 2. POST & DELETE /webmail/api/folders
	cRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(cRec, webmailReq(http.MethodPost, "/webmail/api/folders", `{"name":"Proyek"}`, ck, true))
	if cRec.Code != http.StatusCreated {
		t.Fatalf("POST /webmail/api/folders gagal: %d %s", cRec.Code, cRec.Body.String())
	}
	dRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(dRec, webmailReq(http.MethodDelete, "/webmail/api/folders?name=Proyek", "", ck, true))
	if dRec.Code != http.StatusOK {
		t.Fatalf("DELETE /webmail/api/folders gagal: %d %s", dRec.Code, dRec.Body.String())
	}

	// 3. GET /webmail/api/messages?folder=INBOX&starred=1
	listRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(listRec, webmailReq(http.MethodGet, "/webmail/api/messages?folder=INBOX&starred=1", "", ck, false))
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /webmail/api/messages gagal: %d %s", listRec.Code, listRec.Body.String())
	}
	var page mail.ListPage
	if err := json.Unmarshal(listRec.Body.Bytes(), &page); err != nil {
		t.Fatalf("gagal decode ListPage: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Subject != "Promo Remote Image" {
		t.Fatalf("filter starred=1 harus mengembalikan 1 pesan berbintang, dapat %+v", page.Items)
	}

	// 4. GET /webmail/api/messages/{uid}?folder=INBOX&images=1 wajib menulis ulang URL proxy gambar ke /webmail/api/img
	uid := page.Items[0].UID
	detailRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(detailRec, webmailReq(http.MethodGet, fmt.Sprintf("/webmail/api/messages/%d?folder=INBOX&images=1", uid), "", ck, false))
	if detailRec.Code != http.StatusOK {
		t.Fatalf("GET detail pesan gagal: %d %s", detailRec.Code, detailRec.Body.String())
	}
	var detail mail.Message
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("gagal decode detail pesan: %v", err)
	}
	if !strings.Contains(detail.HTML, `src="/webmail/api/img?`) {
		t.Fatalf("HTML pesan harus memuat proxy /webmail/api/img, dapat: %s", detail.HTML)
	}
	if strings.Contains(detail.HTML, `src="/api/mail/img?`) {
		t.Fatalf("HTML pesan tidak boleh lagi memuat /api/mail/img, dapat: %s", detail.HTML)
	}

	// 5. POST /webmail/api/messages/flags menandai terbaca
	flagRec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(flagRec, webmailReq(http.MethodPost, "/webmail/api/messages/flags",
		fmt.Sprintf(`{"folder":"INBOX","uids":[%d],"add":["seen"]}`, uid), ck, true))
	if flagRec.Code != http.StatusOK {
		t.Fatalf("POST /webmail/api/messages/flags gagal: %d %s", flagRec.Code, flagRec.Body.String())
	}
}

func TestWebmailPortalTrustedClientIPRateLimit(t *testing.T) {
	srv, _, _, _, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	// 1. Dari proxy loopback 127.0.0.1, X-Real-IP berbeda harus memiliki bucket rate limit terpisah
	for i := range 10 {
		body := fmt.Sprintf(`{"email":"u%d@example.test","password":"wrong"}`, i)
		req := webmailReq(http.MethodPost, "/webmail/api/auth/login", body, nil, false)
		req.RemoteAddr = "127.0.0.1:4444"
		req.Header.Set("X-Real-IP", "203.0.113.1")
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("percobaan loopback ke-%d harus 401, dapat %d", i+1, rec.Code)
		}
	}

	reqBlocked := webmailReq(http.MethodPost, "/webmail/api/auth/login", `{"email":"blocked@example.test","password":"wrong"}`, nil, false)
	reqBlocked.RemoteAddr = "127.0.0.1:4444"
	reqBlocked.Header.Set("X-Real-IP", "203.0.113.1")
	recBlocked := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recBlocked, reqBlocked)
	if recBlocked.Code != http.StatusTooManyRequests {
		t.Fatalf("X-Real-IP 203.0.113.1 ke-11 harus 429, dapat %d", recBlocked.Code)
	}

	reqOther := webmailReq(http.MethodPost, "/webmail/api/auth/login", `{"email":"other@example.test","password":"wrong"}`, nil, false)
	reqOther.RemoteAddr = "127.0.0.1:4444"
	reqOther.Header.Set("X-Real-IP", "203.0.113.2")
	recOther := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recOther, reqOther)
	if recOther.Code != http.StatusUnauthorized {
		t.Fatalf("X-Real-IP berbeda dari loopback tidak boleh ikut terkunci (harus 401), dapat %d", recOther.Code)
	}

	// Fallback X-Forwarded-For valid pertama saat X-Real-IP kosong
	reqXFF := webmailReq(http.MethodGet, "/", "", nil, false)
	reqXFF.RemoteAddr = "127.0.0.1:4444"
	reqXFF.Header.Set("X-Forwarded-For", "bukan-ip, 198.51.100.7, 10.0.0.1")
	if got := trustedClientIP(reqXFF); got != "198.51.100.7" {
		t.Fatalf("fallback X-Forwarded-For salah: dapat %q", got)
	}

	// 2. Dari remote non-loopback, header X-Real-IP palsu wajib DIABAIKAN
	for i := range 10 {
		body := fmt.Sprintf(`{"email":"spoof%d@example.test","password":"wrong"}`, i)
		req := webmailReq(http.MethodPost, "/webmail/api/auth/login", body, nil, false)
		req.RemoteAddr = "192.0.2.9:9999"
		req.Header.Set("X-Real-IP", fmt.Sprintf("198.51.100.%d", i+10))
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("percobaan non-loopback ke-%d harus 401, dapat %d", i+1, rec.Code)
		}
	}
	reqSpoof := webmailReq(http.MethodPost, "/webmail/api/auth/login", `{"email":"spoof-last@example.test","password":"wrong"}`, nil, false)
	reqSpoof.RemoteAddr = "192.0.2.9:9999"
	reqSpoof.Header.Set("X-Real-IP", "203.0.113.99")
	recSpoof := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recSpoof, reqSpoof)
	if recSpoof.Code != http.StatusTooManyRequests {
		t.Fatalf("X-Real-IP dari non-loopback wajib diabaikan sehingga IP asli tetap 429, dapat %d", recSpoof.Code)
	}
}

func TestWebmailPortalRateLimiterPrune(t *testing.T) {
	rl := NewRateLimiterWithLimit(10)
	expired := time.Now().Add(-20 * time.Minute)
	fresh := time.Now()

	rl.mu.Lock()
	for i := range rateLimitSweepSize + 50 {
		rl.attempts[fmt.Sprintf("expired-%d", i)] = []time.Time{expired}
	}
	rl.attempts["keep-me"] = []time.Time{fresh}
	rl.mu.Unlock()

	if !rl.Allow("trigger") {
		t.Fatal("kunci baru harus diizinkan saat memicu pruning")
	}

	rl.mu.Lock()
	sizeAfterPrune := len(rl.attempts)
	_, hasFresh := rl.attempts["keep-me"]
	_, hasExpired := rl.attempts["expired-0"]
	rl.mu.Unlock()
	if hasExpired || !hasFresh || sizeAfterPrune != 1 {
		t.Fatalf("pruning kedaluwarsa gagal: size=%d hasFresh=%v hasExpired=%v", sizeAfterPrune, hasFresh, hasExpired)
	}

	// Uji hard-cap eviction ketika lebih dari 10000 kunci aktif masih dalam jendela 15 menit
	base := time.Now().Add(-10 * time.Minute)
	rl.mu.Lock()
	rl.attempts = make(map[string][]time.Time, rateLimitHardCap+50)
	for i := range rateLimitHardCap + 50 {
		rl.attempts[fmt.Sprintf("active-%d", i)] = []time.Time{base.Add(time.Duration(i) * time.Millisecond)}
	}
	rl.mu.Unlock()

	rl.RecordFailure("newest-key")

	rl.mu.Lock()
	sizeAfterCap := len(rl.attempts)
	_, hasOldest := rl.attempts["active-0"]
	_, hasNewest := rl.attempts["newest-key"]
	rl.mu.Unlock()
	if sizeAfterCap > rateLimitHardCap || hasOldest || !hasNewest {
		t.Fatalf("eviction hard cap gagal: size=%d hasOldest=%v hasNewest=%v", sizeAfterCap, hasOldest, hasNewest)
	}
}

func TestWebmailPortalUnknownAPIRoutesReturn404JSON(t *testing.T) {
	srv, _, _, _, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, webmailReq(method, "/webmail/api/nonexistent", `{}`, nil, true))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s /webmail/api/nonexistent harus 404, dapat %d %s", method, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Fatalf("%s /webmail/api/nonexistent harus JSON, dapat %q body=%s", method, ct, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "endpoint webmail tidak ditemukan") {
			t.Fatalf("pesan 404 JSON tidak sesuai: %s", rec.Body.String())
		}
	}
}

func TestWebmailPortalProfilePasswordChangeRateLimit(t *testing.T) {
	srv, _, _, mb, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	ck := loginWebmailTest(t, srv, mb.Email, "Secret123!")

	for i := range 10 {
		rec := httptest.NewRecorder()
		req := webmailReq(http.MethodPut, "/webmail/api/auth/profile",
			`{"display_name":"Alice","current_password":"WrongPassword","new_password":"NewSecret456!"}`, ck, true)
		req.RemoteAddr = "198.51.100.44:1234"
		srv.server.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("tebakan password lama ke-%d harus 422, dapat %d %s", i+1, rec.Code, rec.Body.String())
		}
	}

	// Percobaan ke-11 wajib 429 bahkan bila current_password kali ini benar
	rec429 := httptest.NewRecorder()
	req429 := webmailReq(http.MethodPut, "/webmail/api/auth/profile",
		`{"display_name":"Alice","current_password":"Secret123!","new_password":"NewSecret456!"}`, ck, true)
	req429.RemoteAddr = "198.51.100.44:1234"
	srv.server.Handler.ServeHTTP(rec429, req429)
	if rec429.Code != http.StatusTooManyRequests {
		t.Fatalf("percobaan ganti password ke-11 harus 429, dapat %d %s", rec429.Code, rec429.Body.String())
	}

	// Pembaruan profil tanpa ganti password tidak boleh ikut terblokir limiter pw:
	recMeta := httptest.NewRecorder()
	reqMeta := webmailReq(http.MethodPut, "/webmail/api/auth/profile",
		`{"display_name":"Alice Rename","external_images_policy":"block"}`, ck, true)
	reqMeta.RemoteAddr = "198.51.100.44:1234"
	srv.server.Handler.ServeHTTP(recMeta, reqMeta)
	if recMeta.Code != http.StatusOK {
		t.Fatalf("pembaruan profil tanpa password harus tetap 200, dapat %d %s", recMeta.Code, recMeta.Body.String())
	}
}

func TestWebmailPortalMapSyncFailureStillReissuesCookie(t *testing.T) {
	srv, _, _, mb, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	cOld := loginWebmailTest(t, srv, mb.Email, "Secret123!")

	// Arahkan MailConfigDir ke berkas biasa sehingga SyncMaps pasti gagal setelah password ter-commit ke SQLite
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("block"), 0600); err != nil {
		t.Fatalf("gagal membuat berkas penghalang uji: %v", err)
	}
	tmp := t.TempDir()
	srv.mailSrv = mailserver.NewManager(mailserver.Config{
		Store:    srv.store,
		MailSvc:  srv.mail,
		Runner:   &fakeMailServerRunner{},
		Resolver: fakeMailDNSResolver{},
		Paths: mailserver.OSPaths{
			MailConfigDir:  blockingFile,
			VmailRoot:      filepath.Join(tmp, "vmail"),
			PostfixDir:     filepath.Join(tmp, "postfix"),
			DovecotConfDir: filepath.Join(tmp, "dovecot"),
			RspamdLocalDir: filepath.Join(tmp, "rspamd"),
			RspamdDKIMDir:  filepath.Join(tmp, "dkim"),
			Fail2banDir:    filepath.Join(tmp, "fail2ban"),
			NginxAvailDir:  filepath.Join(tmp, "sites-available"),
			NginxEnabDir:   filepath.Join(tmp, "sites-enabled"),
			LetsEncryptDir: filepath.Join(tmp, "letsencrypt"),
		},
	})

	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, webmailReq(http.MethodPut, "/webmail/api/auth/profile",
		`{"display_name":"Alice SyncWarn","current_password":"Secret123!","new_password":"NewSecret789!"}`, cOld, true))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"warning"`) {
		t.Fatalf("gagal sync peta pasca-commit harus tetap 200 dengan warning, dapat %d %s", rec.Code, rec.Body.String())
	}
	cNew := findCookie(rec, webmailCookieName)
	if cNew == nil || cNew.Value == "" || cNew.Value == cOld.Value {
		t.Fatalf("cookie baru wajib diterbitkan meski SyncMaps gagal: old=%q new=%+v", cOld.Value, cNew)
	}

	meOld := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(meOld, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", cOld, false))
	if meOld.Code != http.StatusUnauthorized {
		t.Fatalf("cookie lama harus sudah dicabut (401), dapat %d", meOld.Code)
	}
	meNew := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(meNew, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", cNew, false))
	if meNew.Code != http.StatusOK {
		t.Fatalf("cookie baru harus tetap aktif (200), dapat %d %s", meNew.Code, meNew.Body.String())
	}
}

func TestWebmailHostIsolationMiddleware(t *testing.T) {
	srv, adminCookie, dom, _, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	// 1. Akses GET / melalui Host: webmail.example.test langsung redirect 302 ke /webmail/
	reqRoot := httptest.NewRequest(http.MethodGet, "https://"+dom.WebmailHostname+"/", nil)
	reqRoot.Host = dom.WebmailHostname
	recRoot := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recRoot, reqRoot)
	if recRoot.Code != http.StatusFound || recRoot.Header().Get("Location") != "/webmail/" {
		t.Fatalf("GET / pada host webmail harus 302 -> /webmail/, dapat %d loc=%q", recRoot.Code, recRoot.Header().Get("Location"))
	}

	// 2. Endpoint admin /api/* melalui Host: webmail.example.test wajib ditolak 404 bahkan dengan cookie admin!
	for _, adminPath := range []string{"/api/sites", "/api/mailserver/status", "/api/settings"} {
		reqAdmin := httptest.NewRequest(http.MethodGet, "https://"+dom.WebmailHostname+adminPath, nil)
		reqAdmin.Host = dom.WebmailHostname
		reqAdmin.AddCookie(adminCookie)
		recAdmin := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(recAdmin, reqAdmin)
		if recAdmin.Code != http.StatusNotFound {
			t.Fatalf("endpoint admin %s via host webmail wajib 404, dapat %d", adminPath, recAdmin.Code)
		}
	}

	// 3. Endpoint /webmail/api/auth/me pada host webmail tetap diizinkan melewati middleware isolasi host (401 tanpa cookie webmail)
	reqWM := httptest.NewRequest(http.MethodGet, "https://"+dom.WebmailHostname+"/webmail/api/auth/me", nil)
	reqWM.Host = dom.WebmailHostname
	recWM := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recWM, reqWM)
	if recWM.Code != http.StatusUnauthorized {
		t.Fatalf("/webmail/api/auth/me via host webmail harus lolos ke webmail auth (401), dapat %d", recWM.Code)
	}
}

func TestWebmailPortalIMAPUnavailableReturns503DiagnosticJSON(t *testing.T) {
	srv, _, _, mb, cleanup := newWebmailTestFixture(t)
	defer cleanup()

	// Ambil port loopback tertutup yang pasti mengembalikan connection refused -> mail.ErrUnavailable.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("gagal mengalokasikan port uji tertutup: %v", err)
	}
	closedPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	tmp := t.TempDir()
	srv.mailSrv = mailserver.NewManager(mailserver.Config{
		Store:         srv.store,
		MailSvc:       srv.mail,
		Runner:        &fakeMailServerRunner{},
		Resolver:      fakeMailDNSResolver{},
		LocalIMAPHost: "127.0.0.1",
		LocalIMAPPort: closedPort,
		LocalIMAPSec:  mail.SecurityNone,
		Paths: mailserver.OSPaths{
			MailConfigDir:  filepath.Join(tmp, "mailcfg"),
			VmailRoot:      filepath.Join(tmp, "vmail"),
			PostfixDir:     filepath.Join(tmp, "postfix"),
			DovecotConfDir: filepath.Join(tmp, "dovecot"),
			RspamdLocalDir: filepath.Join(tmp, "rspamd"),
			RspamdDKIMDir:  filepath.Join(tmp, "dkim"),
			Fail2banDir:    filepath.Join(tmp, "fail2ban"),
			NginxAvailDir:  filepath.Join(tmp, "sites-available"),
			NginxEnabDir:   filepath.Join(tmp, "sites-enabled"),
			LetsEncryptDir: filepath.Join(tmp, "letsencrypt"),
		},
	})

	ck := loginWebmailTest(t, srv, mb.Email, "Secret123!")

	for _, path := range []string{"/webmail/api/folders", "/webmail/api/messages?folder=INBOX&limit=50"} {
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, webmailReq(http.MethodGet, path, "", ck, false))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s saat IMAP tidak tersedia harus 503 (bukan 502), dapat %d %s", path, rec.Code, rec.Body.String())
		}
		var body struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s respons 503 harus JSON valid: %v body=%s", path, err, rec.Body.String())
		}
		if body.Code == "" || body.Error == "" {
			t.Fatalf("%s respons 503 wajib berisi code & error diagnostik, dapat %+v", path, body)
		}
	}
}
