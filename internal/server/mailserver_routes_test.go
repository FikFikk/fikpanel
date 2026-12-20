package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fikpanel/internal/mailserver"
	"fikpanel/internal/store"
)

// fakeMailServerRunner meniru perintah sistem Postfix/Dovecot/Rspamd/Nginx/APT untuk pengujian HTTP tanpa hak root.
type fakeMailServerRunner struct {
	mu          sync.Mutex
	calls       []string
	installGate chan struct{}
	queueJSON   string
	logLines    string
}

func (f *fakeMailServerRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	queueJSON := f.queueJSON
	logLines := f.logLines
	f.mu.Unlock()

	switch name {
	case "systemctl":
		if len(args) >= 2 && args[0] == "is-active" {
			return []byte("active\n"), nil
		}
		return nil, nil
	case "postqueue":
		if len(args) >= 1 && args[0] == "-j" {
			return []byte(queueJSON), nil
		}
		return nil, nil
	case "journalctl":
		return []byte(logLines), nil
	default:
		return nil, nil
	}
}

func (f *fakeMailServerRunner) RunStream(ctx context.Context, _ []string, onLine func(string), name string, args ...string) error {
	f.mu.Lock()
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	gate := f.installGate
	f.mu.Unlock()

	if name == "apt-get" && gate != nil {
		if onLine != nil {
			onLine("menjalankan " + name + " " + strings.Join(args, " "))
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
		return nil
	}
	if onLine != nil {
		onLine("ok: " + name)
	}
	return nil
}

// fakeMailDNSResolver mencegah panggilan DNS eksternal saat pengujian HTTP route.
type fakeMailDNSResolver struct{}

func (fakeMailDNSResolver) LookupA(_ context.Context, _ string) ([]net.IP, error) {
	return []net.IP{net.ParseIP("203.0.113.10")}, nil
}

func (fakeMailDNSResolver) LookupMX(_ context.Context, domain string) ([]mailserver.MXRecord, error) {
	return []mailserver.MXRecord{{Host: "mail." + domain, Priority: 10}}, nil
}

func (fakeMailDNSResolver) LookupTXT(_ context.Context, _ string) ([]string, error) {
	return []string{"v=spf1 mx a ~all"}, nil
}

func (fakeMailDNSResolver) LookupPTR(_ context.Context, _ string) ([]string, error) {
	return []string{"mail.example.test."}, nil
}

// newMailServerTestFixture menyiapkan Server uji dengan manager MailServer terisolasi dan cookie admin.
func newMailServerTestFixture(t *testing.T) (*Server, *http.Cookie, *fakeMailServerRunner, func()) {
	t.Helper()
	srv, adminCookie, cleanup := setupTestServerWithCookie(t)
	tmp := t.TempDir()
	runner := &fakeMailServerRunner{
		queueJSON: `{"queue_name":"deferred","queue_id":"ABCD123456","arrival_time":1700000000,"message_size":1024,"sender":"alice@example.test","recipients":[{"address":"bob@other.test","delay_reason":"connection timed out"}]}` + "\n",
		logLines:  "2026-12-20 postfix/qmgr: ABCD123456: queued\n2026-12-20 dovecot: imap-login: ok\n",
	}
	srv.mailSrv = mailserver.NewManager(mailserver.Config{
		Store:     srv.store,
		MailSvc:   srv.mail,
		Runner:    runner,
		Resolver:  fakeMailDNSResolver{},
		ServerIP:  "203.0.113.10",
		PanelPort: 1405,
		Port25Probe: func(_ context.Context) (bool, string) {
			return true, "ok"
		},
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
		MailLogPath: filepath.Join(tmp, "mail.log"),
	})
	return srv, adminCookie, runner, cleanup
}

// createViewerCookie membuat akun pengguna ber-role viewer dan mengembalikan cookie sesi panelnya.
func createViewerCookie(t *testing.T, srv *Server) *http.Cookie {
	t.Helper()
	ctx := context.Background()
	res, err := srv.store.DB().ExecContext(ctx,
		"INSERT INTO users (username, password_hash, role, created_at) VALUES (?, ?, 'viewer', ?)",
		"viewer_user", "unused-hash", time.Now().Unix(),
	)
	if err != nil {
		t.Fatalf("gagal menyisipkan pengguna viewer: %v", err)
	}
	viewerID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("gagal membaca ID viewer: %v", err)
	}
	tok, err := srv.store.CreateSession(ctx, viewerID, "127.0.0.1", "test-agent", time.Hour)
	if err != nil {
		t.Fatalf("gagal membuat sesi viewer: %v", err)
	}
	return &http.Cookie{Name: "panel_session", Value: tok}
}

// adminMailReq membangun request HTTP untuk endpoint admin /api/mailserver/*.
func adminMailReq(method, target, body string, cookie *http.Cookie, withCSRF bool) *http.Request {
	req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if withCSRF {
		req.Header.Set("X-Panel-Request", "1")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return req
}

// buildSampleDMARCGzip membentuk berkas XML laporan agregat DMARC yang dikompresi GZIP.
func buildSampleDMARCGzip(t *testing.T, reportID string) []byte {
	t.Helper()
	now := time.Now().UTC()
	beginTS := now.Add(-24 * time.Hour).Unix()
	endTS := now.Unix()
	xmlDoc := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<feedback>
  <report_metadata>
    <org_name>google.com</org_name>
    <email>noreply-dmarc-support@google.com</email>
    <report_id>%s</report_id>
    <date_range>
      <begin>%d</begin>
      <end>%d</end>
    </date_range>
  </report_metadata>
  <policy_published>
    <domain>example.test</domain>
    <adkim>r</adkim>
    <aspf>r</aspf>
    <p>none</p>
    <sp>none</sp>
    <pct>100</pct>
  </policy_published>
  <record>
    <row>
      <source_ip>203.0.113.10</source_ip>
      <count>5</count>
      <policy_evaluated>
        <disposition>none</disposition>
        <dkim>pass</dkim>
        <spf>pass</spf>
      </policy_evaluated>
    </row>
    <identifiers>
      <header_from>example.test</header_from>
    </identifiers>
    <auth_results>
      <dkim>
        <domain>example.test</domain>
        <result>pass</result>
      </dkim>
      <spf>
        <domain>example.test</domain>
        <result>pass</result>
      </spf>
    </auth_results>
  </record>
</feedback>`, reportID, beginTS, endTS)

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write([]byte(xmlDoc)); err != nil {
		t.Fatalf("gagal mengompresi XML DMARC: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gagal menutup writer GZIP: %v", err)
	}
	return buf.Bytes()
}

// buildMultipartDMARC membuat HTTP request multipart unggahan laporan DMARC.
func buildMultipartDMARC(t *testing.T, target, filename string, payload []byte, cookie *http.Cookie) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("gagal membuat field multipart file: %v", err)
	}
	if _, err := fw.Write(payload); err != nil {
		t.Fatalf("gagal menulis payload multipart: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("gagal menutup multipart writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, target, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Panel-Request", "1")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return req
}

func TestMailServerAuthAndAdminRoleGuards(t *testing.T) {
	srv, adminCookie, _, cleanup := newMailServerTestFixture(t)
	defer cleanup()

	viewerCookie := createViewerCookie(t, srv)

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/mailserver/status", ""},
		{http.MethodGet, "/api/mailserver/domains", ""},
		{http.MethodPost, "/api/mailserver/domains", `{"domain":"forbidden.test"}`},
		{http.MethodPost, "/api/mailserver/install", `{}`},
		{http.MethodPut, "/api/mailserver/relay", `{"host":"smtp.relay.test","port":587}`},
		{http.MethodPost, "/api/mailserver/queue/flush", `{}`},
	}

	for _, ep := range endpoints {
		// Tanpa autentikasi wajib 401.
		recUnauth := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(recUnauth, adminMailReq(ep.method, ep.path, ep.body, nil, true))
		if recUnauth.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s tanpa login harus 401, dapat %d %s", ep.method, ep.path, recUnauth.Code, recUnauth.Body.String())
		}

		// Pengguna viewer (non-admin) wajib 403 bahkan dengan header CSRF valid.
		recViewer := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(recViewer, adminMailReq(ep.method, ep.path, ep.body, viewerCookie, true))
		if recViewer.Code != http.StatusForbidden {
			t.Fatalf("%s %s untuk role viewer harus 403, dapat %d %s", ep.method, ep.path, recViewer.Code, recViewer.Body.String())
		}
	}

	// Mutasi admin tanpa header CSRF wajib 403.
	recNoCSRF := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recNoCSRF, adminMailReq(http.MethodPost, "/api/mailserver/domains", `{"domain":"nocsrf.test"}`, adminCookie, false))
	if recNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("POST tanpa X-Panel-Request harus 403, dapat %d %s", recNoCSRF.Code, recNoCSRF.Body.String())
	}
}

func TestMailServerAdminFullCRUDSSOAndSecurity(t *testing.T) {
	srv, adminCookie, _, cleanup := newMailServerTestFixture(t)
	defer cleanup()

	const (
		relaySecret   = "SuperRelayPass!999"
		mailboxPass   = "InitMailbox!123"
		mailboxNewPwd = "NewMailbox!456"
	)
	var allResponses []string
	recordResp := func(label string, rec *httptest.ResponseRecorder) {
		body := rec.Body.String()
		allResponses = append(allResponses, label+": "+body)
	}

	// 1. GET /api/mailserver/status?check_port25=1
	recStatus := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recStatus, adminMailReq(http.MethodGet, "/api/mailserver/status?check_port25=1", "", adminCookie, false))
	recordResp("status", recStatus)
	if recStatus.Code != http.StatusOK || !strings.Contains(recStatus.Body.String(), `"port25_open":true`) {
		t.Fatalf("GET status gagal: %d %s", recStatus.Code, recStatus.Body.String())
	}

	// 2. PUT /api/mailserver/relay (password tersimpan terenkripsi dan tidak pernah kembali di JSON)
	recRelay := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recRelay, adminMailReq(http.MethodPut, "/api/mailserver/relay",
		fmt.Sprintf(`{"host":"smtp.relay.test","port":587,"username":"relayuser","password":"%s"}`, relaySecret), adminCookie, true))
	recordResp("relay", recRelay)
	if recRelay.Code != http.StatusOK || !strings.Contains(recRelay.Body.String(), `"has_password":true`) {
		t.Fatalf("PUT relay gagal: %d %s", recRelay.Code, recRelay.Body.String())
	}

	// 3. POST /api/mailserver/domains + validasi duplikat 409 & invalid 400
	recBadDom := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recBadDom, adminMailReq(http.MethodPost, "/api/mailserver/domains", `{"domain":"127.0.0.1"}`, adminCookie, true))
	if recBadDom.Code != http.StatusBadRequest {
		t.Fatalf("domain IP harus 400, dapat %d %s", recBadDom.Code, recBadDom.Body.String())
	}

	recDom := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recDom, adminMailReq(http.MethodPost, "/api/mailserver/domains",
		`{"domain":"example.test","webmail_enabled":true}`, adminCookie, true))
	recordResp("create_domain", recDom)
	if recDom.Code != http.StatusCreated {
		t.Fatalf("POST domain gagal: %d %s", recDom.Code, recDom.Body.String())
	}
	var domCreateResp struct {
		OK     bool `json:"ok"`
		Domain struct {
			ID           int64  `json:"id"`
			Domain       string `json:"domain"`
			DKIMSelector string `json:"dkim_selector"`
			WebmailURL   string `json:"webmail_url"`
		} `json:"domain"`
		Records  []mailserver.DNSRecordSpec `json:"records"`
		Warnings []string                   `json:"warnings"`
	}
	if err := json.Unmarshal(recDom.Body.Bytes(), &domCreateResp); err != nil {
		t.Fatalf("decode respons create domain gagal: %v", err)
	}
	if !domCreateResp.OK || domCreateResp.Domain.ID == 0 || domCreateResp.Domain.WebmailURL != "https://webmail.example.test/webmail/" || len(domCreateResp.Records) == 0 {
		t.Fatalf("respons create domain tidak sesuai: %+v", domCreateResp)
	}
	domID := domCreateResp.Domain.ID
	oldSelector := domCreateResp.Domain.DKIMSelector

	recDupDom := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recDupDom, adminMailReq(http.MethodPost, "/api/mailserver/domains", `{"domain":"example.test"}`, adminCookie, true))
	if recDupDom.Code != http.StatusConflict {
		t.Fatalf("domain duplikat harus 409, dapat %d %s", recDupDom.Code, recDupDom.Body.String())
	}

	// 4. GET /api/mailserver/domains & DNS health
	recListDom := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recListDom, adminMailReq(http.MethodGet, "/api/mailserver/domains", "", adminCookie, false))
	recordResp("list_domains", recListDom)
	if recListDom.Code != http.StatusOK || !strings.Contains(recListDom.Body.String(), `"webmail_url":"https://webmail.example.test/webmail/"`) {
		t.Fatalf("GET domains gagal: %d %s", recListDom.Code, recListDom.Body.String())
	}

	recDNS := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recDNS, adminMailReq(http.MethodGet, fmt.Sprintf("/api/mailserver/domains/%d/dns?check_port25=1", domID), "", adminCookie, false))
	recordResp("dns", recDNS)
	if recDNS.Code != http.StatusOK || !strings.Contains(recDNS.Body.String(), `"health"`) {
		t.Fatalf("GET DNS gagal: %d %s", recDNS.Code, recDNS.Body.String())
	}

	// Domain tidak ada wajib 404
	recMissingDom := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recMissingDom, adminMailReq(http.MethodGet, "/api/mailserver/domains/99999/dns", "", adminCookie, false))
	if recMissingDom.Code != http.StatusNotFound {
		t.Fatalf("domain tidak ada harus 404, dapat %d %s", recMissingDom.Code, recMissingDom.Body.String())
	}

	// 5. PUT /api/mailserver/domains/{id}/policy
	recPolicy := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recPolicy, adminMailReq(http.MethodPut, fmt.Sprintf("/api/mailserver/domains/%d/policy", domID),
		`{"spf_policy":"-all","spf_includes":["_spf.google.com"],"dmarc_policy":"quarantine","dmarc_pct":50,"dmarc_adkim":"s","dmarc_aspf":"r","dmarc_rua":"dmarc@example.test","webmail_enabled":true}`,
		adminCookie, true))
	recordResp("policy", recPolicy)
	if recPolicy.Code != http.StatusOK || !strings.Contains(recPolicy.Body.String(), `"dmarc_policy":"quarantine"`) {
		t.Fatalf("PUT policy gagal: %d %s", recPolicy.Code, recPolicy.Body.String())
	}

	// 6. POST /api/mailserver/domains/{id}/dkim/rotate
	recRotate := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recRotate, adminMailReq(http.MethodPost, fmt.Sprintf("/api/mailserver/domains/%d/dkim/rotate", domID), `{}`, adminCookie, true))
	recordResp("rotate_dkim", recRotate)
	if recRotate.Code != http.StatusOK {
		t.Fatalf("POST dkim rotate gagal: %d %s", recRotate.Code, recRotate.Body.String())
	}
	var rotateResp struct {
		OK     bool `json:"ok"`
		Domain struct {
			DKIMSelector string `json:"dkim_selector"`
		} `json:"domain"`
		Record mailserver.DNSRecordSpec `json:"record"`
	}
	if err := json.Unmarshal(recRotate.Body.Bytes(), &rotateResp); err != nil {
		t.Fatalf("decode rotate gagal: %v", err)
	}
	if !rotateResp.OK || rotateResp.Domain.DKIMSelector == oldSelector || !strings.Contains(rotateResp.Record.Value, "v=DKIM1") {
		t.Fatalf("hasil rotasi DKIM tidak sesuai: old=%s new=%+v", oldSelector, rotateResp)
	}

	// 7. POST /api/mailserver/domains/{id}/webmail-vhost
	recVhost := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recVhost, adminMailReq(http.MethodPost, fmt.Sprintf("/api/mailserver/domains/%d/webmail-vhost", domID), `{}`, adminCookie, true))
	recordResp("vhost", recVhost)
	if recVhost.Code != http.StatusOK || !strings.Contains(recVhost.Body.String(), `"webmail_url":"https://webmail.example.test/webmail/"`) {
		t.Fatalf("POST webmail-vhost gagal: %d %s", recVhost.Code, recVhost.Body.String())
	}

	// 8. POST, GET (id domain & id=0), PUT mailbox
	recMB := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recMB, adminMailReq(http.MethodPost, fmt.Sprintf("/api/mailserver/domains/%d/mailboxes", domID),
		fmt.Sprintf(`{"local_part":"alice","password":"%s","display_name":"Alice","quota_mb":512}`, mailboxPass), adminCookie, true))
	recordResp("create_mailbox", recMB)
	if recMB.Code != http.StatusCreated {
		t.Fatalf("POST mailbox gagal: %d %s", recMB.Code, recMB.Body.String())
	}
	var mbResp struct {
		OK      bool `json:"ok"`
		Mailbox struct {
			ID    int64  `json:"id"`
			Email string `json:"email"`
		} `json:"mailbox"`
	}
	if err := json.Unmarshal(recMB.Body.Bytes(), &mbResp); err != nil {
		t.Fatalf("decode mailbox gagal: %v", err)
	}
	mbID := mbResp.Mailbox.ID

	recListMB := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recListMB, adminMailReq(http.MethodGet, fmt.Sprintf("/api/mailserver/domains/%d/mailboxes", domID), "", adminCookie, false))
	recordResp("list_mailboxes", recListMB)
	if recListMB.Code != http.StatusOK || !strings.Contains(recListMB.Body.String(), `"alice@example.test"`) {
		t.Fatalf("GET mailboxes domain gagal: %d %s", recListMB.Code, recListMB.Body.String())
	}

	recAllMB := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recAllMB, adminMailReq(http.MethodGet, "/api/mailserver/domains/0/mailboxes", "", adminCookie, false))
	recordResp("list_all_mailboxes", recAllMB)
	if recAllMB.Code != http.StatusOK || !strings.Contains(recAllMB.Body.String(), `"alice@example.test"`) {
		t.Fatalf("GET mailboxes lintas domain (id=0) gagal: %d %s", recAllMB.Code, recAllMB.Body.String())
	}

	recUpdMB := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recUpdMB, adminMailReq(http.MethodPut, fmt.Sprintf("/api/mailserver/mailboxes/%d", mbID),
		fmt.Sprintf(`{"display_name":"Alice Admin","quota_mb":1024,"active":true,"password":"%s"}`, mailboxNewPwd), adminCookie, true))
	recordResp("update_mailbox", recUpdMB)
	if recUpdMB.Code != http.StatusOK || !strings.Contains(recUpdMB.Body.String(), `"Alice Admin"`) {
		t.Fatalf("PUT mailbox gagal: %d %s", recUpdMB.Code, recUpdMB.Body.String())
	}

	// 9. End-to-end Admin SSO -> Standalone Webmail login
	recSSO := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recSSO, adminMailReq(http.MethodPost, fmt.Sprintf("/api/mailserver/mailboxes/%d/sso", mbID), `{}`, adminCookie, true))
	if recSSO.Code != http.StatusOK {
		t.Fatalf("POST sso gagal: %d %s", recSSO.Code, recSSO.Body.String())
	}
	var ssoResp struct {
		OK          bool   `json:"ok"`
		SSOURL      string `json:"sso_url"`
		FallbackURL string `json:"fallback_url"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(recSSO.Body.Bytes(), &ssoResp); err != nil {
		t.Fatalf("decode sso gagal: %v", err)
	}
	if !ssoResp.OK || ssoResp.ExpiresIn != 30 || !strings.HasPrefix(ssoResp.FallbackURL, "/webmail/api/sso?token=") || !strings.HasPrefix(ssoResp.SSOURL, "https://webmail.example.test/webmail/api/sso?token=") {
		t.Fatalf("payload SSO tidak sesuai: %+v", ssoResp)
	}
	ssoToken := strings.TrimPrefix(ssoResp.FallbackURL, "/webmail/api/sso?token=")

	recExchange := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recExchange, httptest.NewRequest(http.MethodGet, ssoResp.FallbackURL, nil))
	if recExchange.Code != http.StatusFound || recExchange.Header().Get("Location") != "/webmail/" {
		t.Fatalf("penukaran SSO di webmail gagal: %d loc=%q", recExchange.Code, recExchange.Header().Get("Location"))
	}
	wmCookie := findCookie(recExchange, webmailCookieName)
	if wmCookie == nil || wmCookie.Value == "" {
		t.Fatal("cookie fik_webmail_session tidak diberikan saat penukaran SSO")
	}
	recWMMe := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recWMMe, webmailReq(http.MethodGet, "/webmail/api/auth/me", "", wmCookie, false))
	if recWMMe.Code != http.StatusOK || !strings.Contains(recWMMe.Body.String(), `"is_sso":true`) || !strings.Contains(recWMMe.Body.String(), `"alice@example.test"`) {
		t.Fatalf("sesi webmail hasil SSO tidak valid: %d %s", recWMMe.Code, recWMMe.Body.String())
	}

	// 10. Alias CRUD
	recAlias := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recAlias, adminMailReq(http.MethodPost, fmt.Sprintf("/api/mailserver/domains/%d/aliases", domID),
		`{"source_local":"info","destination_email":"alice@example.test"}`, adminCookie, true))
	recordResp("create_alias", recAlias)
	if recAlias.Code != http.StatusCreated {
		t.Fatalf("POST alias gagal: %d %s", recAlias.Code, recAlias.Body.String())
	}
	var aliasResp struct {
		OK    bool            `json:"ok"`
		Alias store.MailAlias `json:"alias"`
	}
	if err := json.Unmarshal(recAlias.Body.Bytes(), &aliasResp); err != nil {
		t.Fatalf("decode alias gagal: %v", err)
	}
	recDelAlias := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recDelAlias, adminMailReq(http.MethodDelete, fmt.Sprintf("/api/mailserver/aliases/%d", aliasResp.Alias.ID), "", adminCookie, true))
	recordResp("delete_alias", recDelAlias)
	if recDelAlias.Code != http.StatusOK {
		t.Fatalf("DELETE alias gagal: %d %s", recDelAlias.Code, recDelAlias.Body.String())
	}

	// 11. Impor laporan DMARC .xml.gz (pertama imported=1, ulang skipped=1, dan >5MB ditolak 413)
	gzPayload := buildSampleDMARCGzip(t, "rep-001")
	importPath := fmt.Sprintf("/api/mailserver/domains/%d/dmarc/import", domID)
	recImp1 := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recImp1, buildMultipartDMARC(t, importPath, "report.xml.gz", gzPayload, adminCookie))
	recordResp("dmarc_import_1", recImp1)
	if recImp1.Code != http.StatusOK || !strings.Contains(recImp1.Body.String(), `"imported":1`) || !strings.Contains(recImp1.Body.String(), `"skipped":0`) {
		t.Fatalf("impor DMARC pertama gagal: %d %s", recImp1.Code, recImp1.Body.String())
	}

	recImp2 := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recImp2, buildMultipartDMARC(t, importPath, "report.xml.gz", gzPayload, adminCookie))
	recordResp("dmarc_import_2", recImp2)
	if recImp2.Code != http.StatusOK || !strings.Contains(recImp2.Body.String(), `"imported":0`) || !strings.Contains(recImp2.Body.String(), `"skipped":1`) {
		t.Fatalf("impor DMARC duplikat gagal: %d %s", recImp2.Code, recImp2.Body.String())
	}

	recReports := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recReports, adminMailReq(http.MethodGet, fmt.Sprintf("/api/mailserver/domains/%d/dmarc/reports?days=30", domID), "", adminCookie, false))
	recordResp("dmarc_reports", recReports)
	if recReports.Code != http.StatusOK || !strings.Contains(recReports.Body.String(), `"total_messages":5`) {
		t.Fatalf("GET dmarc reports gagal: %d %s", recReports.Code, recReports.Body.String())
	}

	oversize := bytes.Repeat([]byte("A"), mailserver.MaxDMARCCompressedBytes+1024)
	recTooBig := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recTooBig, buildMultipartDMARC(t, importPath, "big.xml.gz", oversize, adminCookie))
	if recTooBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("unggahan DMARC >5MB wajib 413, dapat %d %s", recTooBig.Code, recTooBig.Body.String())
	}

	// 12. Antrean Postfix & penolakan injeksi queue_id
	recQList := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recQList, adminMailReq(http.MethodGet, "/api/mailserver/queue?lines=50", "", adminCookie, false))
	recordResp("queue_list", recQList)
	if recQList.Code != http.StatusOK || !strings.Contains(recQList.Body.String(), `"ABCD123456"`) || !strings.Contains(recQList.Body.String(), `dovecot: imap-login: ok`) {
		t.Fatalf("GET queue gagal: %d %s", recQList.Code, recQList.Body.String())
	}

	recQInject := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recQInject, adminMailReq(http.MethodPost, "/api/mailserver/queue/delete", `{"queue_id":"ABC123;id"}`, adminCookie, true))
	if recQInject.Code != http.StatusBadRequest {
		t.Fatalf("injeksi queue_id harus 400, dapat %d %s", recQInject.Code, recQInject.Body.String())
	}

	for _, tc := range []struct {
		action string
		body   string
	}{
		{"flush", `{}`},
		{"delete", `{"queue_id":"ABCD123456"}`},
		{"delete_all", `{}`},
	} {
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, adminMailReq(http.MethodPost, "/api/mailserver/queue/"+tc.action, tc.body, adminCookie, true))
		recordResp("queue_"+tc.action, rec)
		if rec.Code != http.StatusOK {
			t.Fatalf("aksi antrean %s gagal: %d %s", tc.action, rec.Code, rec.Body.String())
		}
	}

	// 13. DELETE mailbox & DELETE domain
	recDelMB := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recDelMB, adminMailReq(http.MethodDelete, fmt.Sprintf("/api/mailserver/mailboxes/%d?purge_files=1", mbID), "", adminCookie, true))
	recordResp("delete_mailbox", recDelMB)
	if recDelMB.Code != http.StatusOK {
		t.Fatalf("DELETE mailbox gagal: %d %s", recDelMB.Code, recDelMB.Body.String())
	}

	recDelDom := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recDelDom, adminMailReq(http.MethodDelete, fmt.Sprintf("/api/mailserver/domains/%d?purge_maildir=1", domID), "", adminCookie, true))
	recordResp("delete_domain", recDelDom)
	if recDelDom.Code != http.StatusOK {
		t.Fatalf("DELETE domain gagal: %d %s", recDelDom.Code, recDelDom.Body.String())
	}

	// 14. Pastikan tidak ada kebocoran password, password_hash, kunci privat DKIM, maupun token SSO di respons & audit log.
	forbidden := []string{"password_hash", "PRIVATE KEY", relaySecret, mailboxPass, mailboxNewPwd, ssoToken}
	for _, resp := range allResponses {
		for _, secret := range forbidden {
			if strings.Contains(resp, secret) {
				t.Fatalf("terdeteksi kebocoran rahasia %q pada respons HTTP: %s", secret, resp)
			}
		}
	}
	logs, err := srv.store.ListAuditLogs(context.Background(), 100)
	if err != nil {
		t.Fatalf("gagal membaca audit log: %v", err)
	}
	foundSSOAudit := false
	for _, entry := range logs {
		if entry.Action == "mailserver.mailbox.sso" {
			foundSSOAudit = true
		}
		joined := entry.Actor + " " + entry.Action + " " + entry.Target + " " + entry.Detail
		for _, secret := range []string{relaySecret, mailboxPass, mailboxNewPwd, ssoToken, "PRIVATE KEY"} {
			if strings.Contains(joined, secret) {
				t.Fatalf("terdeteksi kebocoran rahasia %q pada audit log: %+v", secret, entry)
			}
		}
	}
	if !foundSSOAudit {
		t.Fatal("jejak audit mailserver.mailbox.sso tidak ditemukan")
	}
}

func TestMailServerInstallSSEAndConflict(t *testing.T) {
	srv, adminCookie, runner, cleanup := newMailServerTestFixture(t)
	defer cleanup()

	runner.installGate = make(chan struct{})

	// Mulai instalasi pertama wajib 202.
	recStart := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recStart, adminMailReq(http.MethodPost, "/api/mailserver/install", `{}`, adminCookie, true))
	if recStart.Code != http.StatusAccepted {
		close(runner.installGate)
		t.Fatalf("POST install harus 202, dapat %d %s", recStart.Code, recStart.Body.String())
	}
	var startResp struct {
		OK     bool   `json:"ok"`
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal(recStart.Body.Bytes(), &startResp); err != nil || !startResp.OK || startResp.TaskID == "" {
		close(runner.installGate)
		t.Fatalf("respons install tidak valid: %s err=%v", recStart.Body.String(), err)
	}

	// Instalasi kedua saat masih berjalan wajib 409 Conflict.
	recConflict := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recConflict, adminMailReq(http.MethodPost, "/api/mailserver/install", `{}`, adminCookie, true))
	if recConflict.Code != http.StatusConflict {
		close(runner.installGate)
		t.Fatalf("instalasi bersamaan harus 409, dapat %d %s", recConflict.Code, recConflict.Body.String())
	}

	// ID tugas tidak dikenal wajib 404.
	recMissing := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recMissing, adminMailReq(http.MethodGet, "/api/mailserver/install/tidak-ada/stream", "", adminCookie, false))
	if recMissing.Code != http.StatusNotFound {
		close(runner.installGate)
		t.Fatalf("stream tugas tidak ada harus 404, dapat %d %s", recMissing.Code, recMissing.Body.String())
	}

	// Lepaskan gate dan konsumsi SSE stream hingga event done.
	streamRec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.server.Handler.ServeHTTP(streamRec, adminMailReq(http.MethodGet, "/api/mailserver/install/"+startResp.TaskID+"/stream", "", adminCookie, false))
	}()
	time.Sleep(50 * time.Millisecond)
	close(runner.installGate)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("SSE install stream tidak selesai dalam batas waktu")
	}

	if ct := streamRec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type SSE salah: %q", ct)
	}
	if streamRec.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("header X-Accel-Buffering harus 'no', dapat %q", streamRec.Header().Get("X-Accel-Buffering"))
	}
	sseBody := streamRec.Body.String()
	if !strings.Contains(sseBody, "id: 1\ndata: ") || !strings.Contains(sseBody, "event: done") || !strings.Contains(sseBody, `"status":"success"`) {
		t.Fatalf("isi stream SSE tidak sesuai: %s", sseBody)
	}

	// Endpoint polling JSON status tugas & latest wajib mengembalikan status selesai dan mendukung ?offset=.
	recStatus := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recStatus, adminMailReq(http.MethodGet, "/api/mailserver/install/"+startResp.TaskID, "", adminCookie, false))
	if recStatus.Code != http.StatusOK {
		t.Fatalf("GET install status harus 200, dapat %d %s", recStatus.Code, recStatus.Body.String())
	}
	var statusResp struct {
		Task mailserver.InstallTask `json:"task"`
	}
	if err := json.Unmarshal(recStatus.Body.Bytes(), &statusResp); err != nil || statusResp.Task.Status != "success" || statusResp.Task.NextOffset == 0 {
		t.Fatalf("respons status tugas instalasi tidak valid: %+v err=%v", statusResp, err)
	}

	// Polling dengan offset penuh tidak boleh mengulang baris log lama.
	recDelta := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recDelta, adminMailReq(http.MethodGet,
		fmt.Sprintf("/api/mailserver/install/latest?offset=%d", statusResp.Task.NextOffset), "", adminCookie, false))
	if recDelta.Code != http.StatusOK {
		t.Fatalf("GET install latest harus 200, dapat %d %s", recDelta.Code, recDelta.Body.String())
	}
	var deltaResp struct {
		Task mailserver.InstallTask `json:"task"`
	}
	if err := json.Unmarshal(recDelta.Body.Bytes(), &deltaResp); err != nil || deltaResp.Task.ID != startResp.TaskID || len(deltaResp.Task.Logs) != 0 {
		t.Fatalf("polling latest pada offset akhir seharusnya 0 baris baru: %+v err=%v", deltaResp, err)
	}
}

func TestMailServerPolicyPartialUpdateAndClear(t *testing.T) {
	srv, adminCookie, _, cleanup := newMailServerTestFixture(t)
	defer cleanup()

	recDom := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recDom, adminMailReq(http.MethodPost, "/api/mailserver/domains",
		`{"domain":"example.test","webmail_enabled":true}`, adminCookie, true))
	if recDom.Code != http.StatusCreated {
		t.Fatalf("POST domain gagal: %d %s", recDom.Code, recDom.Body.String())
	}
	var domCreate struct {
		Domain struct {
			ID int64 `json:"id"`
		} `json:"domain"`
	}
	if err := json.Unmarshal(recDom.Body.Bytes(), &domCreate); err != nil {
		t.Fatalf("decode domain gagal: %v", err)
	}
	policyPath := fmt.Sprintf("/api/mailserver/domains/%d/policy", domCreate.Domain.ID)

	decodeDomain := func(rec *httptest.ResponseRecorder) store.MailDomain {
		t.Helper()
		var resp struct {
			OK     bool             `json:"ok"`
			Domain store.MailDomain `json:"domain"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode policy gagal: %v", err)
		}
		return resp.Domain
	}

	// Tetapkan kebijakan awal lengkap.
	recFull := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recFull, adminMailReq(http.MethodPut, policyPath,
		`{"spf_policy":"-all","spf_includes":["_spf.google.com"],"dmarc_policy":"quarantine","dmarc_pct":50,"dmarc_adkim":"s","dmarc_aspf":"r","dmarc_rua":"dmarc@example.test","catch_all_target":"catch@example.test","webmail_enabled":true}`,
		adminCookie, true))
	if recFull.Code != http.StatusOK {
		t.Fatalf("PUT policy awal gagal: %d %s", recFull.Code, recFull.Body.String())
	}

	// 1. Pembaruan parsial webmail_enabled=false harus mempertahankan spf_includes, dmarc_rua, dan catch_all_target.
	recWebmail := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recWebmail, adminMailReq(http.MethodPut, policyPath, `{"webmail_enabled":false}`, adminCookie, true))
	if recWebmail.Code != http.StatusOK {
		t.Fatalf("PUT partial webmail_enabled gagal: %d %s", recWebmail.Code, recWebmail.Body.String())
	}
	d1 := decodeDomain(recWebmail)
	if d1.WebmailEnabled || d1.SPFIncludes != "_spf.google.com" || d1.DMARCRUA != "mailto:dmarc@example.test" || d1.CatchAllTarget != "catch@example.test" {
		t.Fatalf("pembaruan parsial webmail_enabled menghapus field lain: %+v", d1)
	}

	// 2. Pembaruan parsial dmarc_policy=reject tetap mempertahankan field kebijakan sebelumnya.
	recDMARC := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recDMARC, adminMailReq(http.MethodPut, policyPath, `{"dmarc_policy":"reject"}`, adminCookie, true))
	if recDMARC.Code != http.StatusOK {
		t.Fatalf("PUT partial dmarc_policy gagal: %d %s", recDMARC.Code, recDMARC.Body.String())
	}
	d2 := decodeDomain(recDMARC)
	if d2.DMARCPolicy != "reject" || d2.SPFIncludes != "_spf.google.com" || d2.DMARCRUA != "mailto:dmarc@example.test" || d2.CatchAllTarget != "catch@example.test" {
		t.Fatalf("pembaruan parsial dmarc_policy tidak mempertahankan field lama: %+v", d2)
	}

	// 3. String kosong eksplisit pada catch_all_target harus mengosongkannya tanpa memengaruhi field lain.
	recClearCatch := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recClearCatch, adminMailReq(http.MethodPut, policyPath, `{"catch_all_target":""}`, adminCookie, true))
	if recClearCatch.Code != http.StatusOK {
		t.Fatalf("PUT clear catch_all_target gagal: %d %s", recClearCatch.Code, recClearCatch.Body.String())
	}
	d3 := decodeDomain(recClearCatch)
	if d3.CatchAllTarget != "" || d3.SPFIncludes != "_spf.google.com" || d3.DMARCRUA != "mailto:dmarc@example.test" {
		t.Fatalf("penghapusan eksplisit catch_all_target tidak sesuai: %+v", d3)
	}

	// 4. Array kosong eksplisit pada spf_includes harus mengosongkannya tanpa memengaruhi dmarc_rua.
	recClearInc := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(recClearInc, adminMailReq(http.MethodPut, policyPath, `{"spf_includes":[]}`, adminCookie, true))
	if recClearInc.Code != http.StatusOK {
		t.Fatalf("PUT clear spf_includes gagal: %d %s", recClearInc.Code, recClearInc.Body.String())
	}
	d4 := decodeDomain(recClearInc)
	if d4.SPFIncludes != "" || d4.DMARCRUA != "mailto:dmarc@example.test" {
		t.Fatalf("penghapusan eksplisit spf_includes tidak sesuai: %+v", d4)
	}
}

func TestMailServerJSONPayloadLimitMessageInKB(t *testing.T) {
	srv, adminCookie, _, cleanup := newMailServerTestFixture(t)
	defer cleanup()

	oversizeJSON := `{"domain":"` + strings.Repeat("a", mailJSONLimit+1024) + `.test"}`
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, adminMailReq(http.MethodPost, "/api/mailserver/domains", oversizeJSON, adminCookie, true))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("payload JSON >64 KB harus 413, dapat %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "64 KB") || strings.Contains(body, "0 MB") {
		t.Fatalf("pesan batas payload JSON harus menyebut '64 KB' bukan '0 MB', dapat: %s", body)
	}
}
