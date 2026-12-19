package server

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fikpanel/internal/ai"
	"fikpanel/internal/metrics"
	"fikpanel/internal/services"
	"fikpanel/internal/store"
)

func newTestHardenedServer(t *testing.T) (*Server, *http.Cookie, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "fikpanel_sec_test_*")
	if err != nil {
		t.Fatalf("gagal membuat tempDir: %v", err)
	}
	st, err := store.Open(filepath.Join(tempDir, "sec.db"))
	if err != nil {
		_ = os.RemoveAll(tempDir)
		t.Fatalf("gagal membuka store: %v", err)
	}
	if _, err := st.EnsureDevUser("root", "Rahasia123!"); err != nil {
		_ = st.Close()
		_ = os.RemoveAll(tempDir)
		t.Fatalf("gagal membuat user: %v", err)
	}
	srv, err := NewServer(st, metrics.NewHub(), services.NewManager(st.DB()), 0)
	if err != nil {
		_ = st.Close()
		_ = os.RemoveAll(tempDir)
		t.Fatalf("gagal membuat server: %v", err)
	}

	reqLogin := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"root","password":"Rahasia123!"}`))
	reqLogin.Header.Set("Content-Type", "application/json")
	wLogin := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wLogin, reqLogin)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("login uji gagal: %d %s", wLogin.Code, wLogin.Body.String())
	}
	var cookie *http.Cookie
	for _, c := range wLogin.Result().Cookies() {
		if c.Name == "panel_session" {
			cookie = c
			break
		}
	}
	if cookie == nil {
		t.Fatalf("cookie panel_session tidak ditemukan")
	}

	cleanup := func() {
		srv.bgCancel()
		_ = st.Close()
		_ = os.RemoveAll(tempDir)
	}
	return srv, cookie, cleanup
}

func TestPMARoutesRequireAuth(t *testing.T) {
	srv, _, cleanup := newTestHardenedServer(t)
	defer cleanup()

	for _, path := range []string{"/pma/", "/pma/index.php", "/phpmyadmin/", "/phpMyAdmin/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("path %s seharusnya menolak 401 tanpa sesi, dapat %d", path, w.Code)
		}
	}
}

func TestVaultStepUpGuardsDBBackupAndWebGuiSSO(t *testing.T) {
	srv, cookie, cleanup := newTestHardenedServer(t)
	defer cleanup()

	// 1. Unduh DB backup tanpa unlock Vault wajib HTTP 423 Locked
	reqDB := httptest.NewRequest(http.MethodGet, "/api/settings/backup/db", nil)
	reqDB.AddCookie(cookie)
	wDB := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wDB, reqDB)
	if wDB.Code != http.StatusLocked {
		t.Fatalf("GET /api/settings/backup/db harus mengembalikan 423 saat Vault terkunci, dapat %d", wDB.Code)
	}

	// 2. Buat sesi SSO phpMyAdmin tanpa unlock Vault wajib HTTP 423 Locked
	reqSSO := httptest.NewRequest(http.MethodPost, "/api/databases/webgui/sso", bytes.NewBufferString(`{"database":"app"}`))
	reqSSO.AddCookie(cookie)
	reqSSO.Header.Set("Content-Type", "application/json")
	reqSSO.Header.Set("X-Panel-Request", "1")
	wSSO := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wSSO, reqSSO)
	if wSSO.Code != http.StatusLocked {
		t.Fatalf("POST /api/databases/webgui/sso harus mengembalikan 423 saat Vault terkunci, dapat %d", wSSO.Code)
	}
}

func TestWebAuthnRejectsUntrustedOriginAndProxyHeader(t *testing.T) {
	srv, _, cleanup := newTestHardenedServer(t)
	defer cleanup()

	// Origin subdomain berbeda wajib ditolak
	reqEvilOrigin := httptest.NewRequest(http.MethodPost, "https://panel.example.com/api/auth/passkey/login/begin", nil)
	reqEvilOrigin.Host = "panel.example.com"
	reqEvilOrigin.RemoteAddr = "203.0.113.10:54321"
	reqEvilOrigin.Header.Set("Origin", "https://evil.panel.example.com")
	if _, err := srv.buildWebAuthnForRequest(reqEvilOrigin); err == nil {
		t.Fatalf("buildWebAuthnForRequest seharusnya menolak Origin tidak cocok")
	}

	// X-Forwarded-Host dari remote non-loopback wajib diabaikan
	reqSpoofXF := httptest.NewRequest(http.MethodPost, "https://panel.example.com/api/auth/passkey/login/begin", nil)
	reqSpoofXF.Host = "panel.example.com"
	reqSpoofXF.RemoteAddr = "203.0.113.10:54321"
	reqSpoofXF.Header.Set("X-Forwarded-Host", "attacker.example.com")
	reqSpoofXF.Header.Set("Origin", "https://attacker.example.com")
	if _, err := srv.buildWebAuthnForRequest(reqSpoofXF); err == nil {
		t.Fatalf("buildWebAuthnForRequest seharusnya mengabaikan X-Forwarded-Host dari klien non-loopback")
	}

	// Origin cocok dengan host panel wajib diterima
	reqOK := httptest.NewRequest(http.MethodPost, "https://panel.example.com/api/auth/passkey/login/begin", nil)
	reqOK.Host = "panel.example.com"
	reqOK.RemoteAddr = "127.0.0.1:44321"
	reqOK.Header.Set("Origin", "https://panel.example.com")
	if _, err := srv.buildWebAuthnForRequest(reqOK); err != nil {
		t.Fatalf("buildWebAuthnForRequest seharusnya menerima Origin sah, error: %v", err)
	}
}

func TestIsSameOriginWSStrict(t *testing.T) {
	cases := []struct {
		name   string
		scheme string
		host   string
		origin string
		want   bool
	}{
		{"empty_origin_rejected", "https", "panel.example.com", "", false},
		{"different_host_rejected", "https", "panel.example.com", "https://evil.com", false},
		{"userinfo_trick_rejected", "https", "panel.example.com", "https://panel.example.com@evil.com", false},
		{"non_http_scheme_rejected", "https", "panel.example.com", "javascript://panel.example.com", false},
		{"scheme_mismatch_rejected", "https", "panel.example.com", "http://panel.example.com", false},
		{"matching_https_allowed", "https", "panel.example.com", "https://panel.example.com", true},
		{"matching_localhost_port", "http", "localhost:1405", "http://localhost:1405", true},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.scheme+"://"+tc.host+"/api/terminal/ws", nil)
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if got := isSameOriginWS(req); got != tc.want {
			t.Fatalf("kasus %s: isSameOriginWS=%v, harapan %v", tc.name, got, tc.want)
		}
	}
}

func TestSSRFMetadataBlockingAndGitHelpers(t *testing.T) {
	if !isMetadataOrLinkLocalIP(net.ParseIP("169.254.169.254")) {
		t.Fatalf("169.254.169.254 harus diblokir sebagai IP metadata")
	}
	if !isMetadataOrLinkLocalIP(net.ParseIP("100.64.0.1")) || !isMetadataOrLinkLocalIP(net.ParseIP("100.127.255.254")) {
		t.Fatalf("rentang 100.64.0.0/10 harus diblokir sebagai CGNAT/metadata")
	}
	if isMetadataOrLinkLocalIP(net.ParseIP("100.63.255.254")) || isMetadataOrLinkLocalIP(net.ParseIP("100.128.0.1")) {
		t.Fatalf("IP di luar rentang 100.64.0.0/10 tidak boleh diblokir")
	}
	if !isMetadataOrLinkLocalIP(net.ParseIP("fe80::1")) {
		t.Fatalf("fe80::1 harus diblokir sebagai IPv6 link-local")
	}
	if isMetadataOrLinkLocalIP(net.ParseIP("8.8.8.8")) {
		t.Fatalf("8.8.8.8 tidak boleh dianggap metadata/link-local")
	}

	// Validasi nama branch Git aman
	for _, bad := range []string{"", "-u", "--upload-pack=id", "main;id", "../evil", "a..b"} {
		if isSafeGitBranch(bad) {
			t.Fatalf("branch berbahaya %q seharusnya ditolak", bad)
		}
	}
	for _, good := range []string{"main", "develop", "release/v1.0.2", "feat_auth-1"} {
		if !isSafeGitBranch(good) {
			t.Fatalf("branch valid %q seharusnya diterima", good)
		}
	}
}

func TestAIRedactSecretsComprehensive(t *testing.T) {
	sample := strings.Join([]string{
		"redis-server --appendonly yes --requirepass SuperSecretRedis99!",
		"DATABASE_URL=mysql://admin:DbPass123!@127.0.0.1:3306/prod",
		"APP_KEY=base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		"token=ghp_1234567890abcdef1234567890abcdef1234",
		"mcp=fkp_1234567890abcdef1234567890abcdef1234",
	}, "\n")

	redacted := ai.RedactSecrets(sample)
	for _, leak := range []string{"SuperSecretRedis99!", "DbPass123!", "AAAAAAAAAAA", "ghp_123456", "fkp_123456"} {
		if strings.Contains(redacted, leak) {
			t.Fatalf("rahasia %q masih bocor pada ai.RedactSecrets: %s", leak, redacted)
		}
	}
}

func TestBackupListRedactsS3SecretKey(t *testing.T) {
	srv, cookie, cleanup := newTestHardenedServer(t)
	defer cleanup()

	body := `{"name":"s3-test","target_type":"site","target_name":"example.com","schedule":"daily","retention_days":7,"storage_type":"s3","s3_endpoint":"https://s3.example.com","s3_bucket":"bkt","s3_access_key":"AKIA1234","s3_secret_key":"SuperSecretS3Key!","enabled":true}`
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/backups", bytes.NewBufferString(body))
	reqCreate.AddCookie(cookie)
	reqCreate.Header.Set("Content-Type", "application/json")
	reqCreate.Header.Set("X-Panel-Request", "1")
	wCreate := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wCreate, reqCreate)
	if wCreate.Code != http.StatusOK && wCreate.Code != http.StatusCreated {
		t.Fatalf("gagal membuat backup config: %d %s", wCreate.Code, wCreate.Body.String())
	}
	if strings.Contains(wCreate.Body.String(), "SuperSecretS3Key!") {
		t.Fatalf("respons create backup tidak boleh membocorkan s3_secret_key")
	}

	reqList := httptest.NewRequest(http.MethodGet, "/api/backups", nil)
	reqList.AddCookie(cookie)
	wList := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wList, reqList)
	if wList.Code != http.StatusOK {
		t.Fatalf("gagal membaca daftar backup: %d", wList.Code)
	}
	if strings.Contains(wList.Body.String(), "SuperSecretS3Key!") {
		t.Fatalf("respons GET /api/backups tidak boleh membocorkan s3_secret_key")
	}
	var parsed struct {
		Configs []struct {
			S3SecretKey string `json:"s3_secret_key"`
		} `json:"configs"`
	}
	if err := json.Unmarshal(wList.Body.Bytes(), &parsed); err != nil || len(parsed.Configs) == 0 {
		t.Fatalf("gagal decode daftar backup: %v", err)
	}
	if parsed.Configs[0].S3SecretKey != "••••••••" {
		t.Fatalf("s3_secret_key seharusnya termasker '••••••••', dapat %q", parsed.Configs[0].S3SecretKey)
	}
}

func TestLogoutRecordsAuditLog(t *testing.T) {
	srv, cookie, cleanup := newTestHardenedServer(t)
	defer cleanup()

	reqOut := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	reqOut.AddCookie(cookie)
	reqOut.Header.Set("X-Panel-Request", "1")
	wOut := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wOut, reqOut)
	if wOut.Code != http.StatusOK {
		t.Fatalf("logout gagal: %d", wOut.Code)
	}

	logs, err := srv.store.ListAuditLogs(reqOut.Context(), 10)
	if err != nil {
		t.Fatalf("gagal membaca audit logs: %v", err)
	}
	found := false
	for _, entry := range logs {
		if entry.Action == "auth.logout" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("event audit auth.logout tidak ditemukan setelah logout")
	}
}

func TestSanitizeSiteExecEnvStripsDaemonSecrets(t *testing.T) {
	dirty := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/var/www",
		"LC_ALL=C.UTF-8",
		"COMPOSER_MEMORY_LIMIT=-1",
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.https://github.com/.extraheader",
		"GIT_CONFIG_VALUE_0=AUTHORIZATION: basic xxx",
		"FIK_ADMIN_EMAIL=admin@example.com",
		"GITHUB_TOKEN=ghp_daemon_super_secret",
		"GH_TOKEN=ghp_secondary_secret",
		"CLOUDFLARE_API_TOKEN=cf_secret_token",
		"AWS_SECRET_ACCESS_KEY=aws_secret_999",
		"FIKPANEL_MASTER_KEY=deadbeef",
		"OPENAI_API_KEY=sk-secret-openai",
		"DATABASE_URL=mysql://root:pass@127.0.0.1/panel",
	}

	clean := sanitizeSiteExecEnv(dirty)
	joined := strings.Join(clean, "\n")

	for _, forbidden := range []string{
		"GITHUB_TOKEN=", "GH_TOKEN=", "CLOUDFLARE_API_TOKEN=",
		"AWS_SECRET_ACCESS_KEY=", "FIKPANEL_MASTER_KEY=", "OPENAI_API_KEY=", "DATABASE_URL=",
	} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("rahasia daemon %s seharusnya disaring oleh sanitizeSiteExecEnv", forbidden)
		}
	}
	for _, allowed := range []string{
		"PATH=/usr/bin:/bin", "HOME=/var/www", "LC_ALL=C.UTF-8",
		"COMPOSER_MEMORY_LIMIT=-1", "GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=", "GIT_CONFIG_VALUE_0=", "FIK_ADMIN_EMAIL=admin@example.com",
	} {
		if !strings.Contains(joined, allowed) {
			t.Errorf("variabel build sah %s seharusnya dipertahankan oleh sanitizeSiteExecEnv", allowed)
		}
	}
}

func TestExportPanelConfigRedactsWebhooksWhenVaultLocked(t *testing.T) {
	srv, cookie, cleanup := newTestHardenedServer(t)
	defer cleanup()

	secretHookURL := "tg://123456:SuperSecretTelegramBotToken@987654321"
	if _, err := srv.store.CreateWebhook(t.Context(), &store.SystemWebhook{
		Name:            "Notif Telegram",
		Channel:         "telegram",
		WebhookURL:      secretHookURL,
		NotifyOnHighCPU: true,
	}); err != nil {
		t.Fatalf("gagal membuat webhook uji: %v", err)
	}

	// 1. Saat Vault terkunci, export konfigurasi wajib menyembunyikan webhook_url sensitif
	reqLocked := httptest.NewRequest(http.MethodGet, "/api/settings/config/export", nil)
	reqLocked.AddCookie(cookie)
	wLocked := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wLocked, reqLocked)
	if wLocked.Code != http.StatusOK {
		t.Fatalf("export saat Vault terkunci gagal: %d", wLocked.Code)
	}
	if strings.Contains(wLocked.Body.String(), "SuperSecretTelegramBotToken") {
		t.Fatalf("export konfigurasi tidak boleh membocorkan token webhook saat Vault terkunci")
	}
	var lockedBundle panelConfigExportBundle
	if err := json.Unmarshal(wLocked.Body.Bytes(), &lockedBundle); err != nil {
		t.Fatalf("gagal decode bundle terkunci: %v", err)
	}
	if !lockedBundle.WebhooksRedacted || len(lockedBundle.Webhooks) != 1 || lockedBundle.Webhooks[0].WebhookURL != "" {
		t.Fatalf("bundle terkunci seharusnya menandai webhooks_redacted=true dengan webhook_url kosong: %+v", lockedBundle)
	}

	// 2. Setelah Vault dibuka, export konfigurasi mengembalikan URL webhook utuh untuk keperluan backup/migrasi
	reqUnlock := httptest.NewRequest(http.MethodPost, "/api/auth/vault/unlock/password", bytes.NewBufferString(`{"password":"Rahasia123!"}`))
	reqUnlock.Header.Set("Content-Type", "application/json")
	reqUnlock.Header.Set("X-Panel-Request", "1")
	reqUnlock.AddCookie(cookie)
	wUnlock := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wUnlock, reqUnlock)
	if wUnlock.Code != http.StatusOK {
		t.Fatalf("unlock Vault gagal: %d %s", wUnlock.Code, wUnlock.Body.String())
	}

	reqOpen := httptest.NewRequest(http.MethodGet, "/api/settings/config/export", nil)
	reqOpen.AddCookie(cookie)
	wOpen := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wOpen, reqOpen)
	if wOpen.Code != http.StatusOK {
		t.Fatalf("export saat Vault terbuka gagal: %d", wOpen.Code)
	}
	var openBundle panelConfigExportBundle
	if err := json.Unmarshal(wOpen.Body.Bytes(), &openBundle); err != nil {
		t.Fatalf("gagal decode bundle terbuka: %v", err)
	}
	if openBundle.WebhooksRedacted || len(openBundle.Webhooks) != 1 || openBundle.Webhooks[0].WebhookURL != secretHookURL {
		t.Fatalf("bundle pasca-unlock seharusnya menyertakan URL webhook penuh: %+v", openBundle)
	}
}

func TestGitHubSlugAvatarAndEndpointSSRFHardening(t *testing.T) {
	// 1. Validasi slug repositori owner/name menolak path traversal, query, dan fragment
	for _, good := range []string{"FikFikk/fikpanel", "org-1/repo_2.js", "a/b"} {
		if _, _, ok := parseGitHubRepoSlug(good); !ok {
			t.Fatalf("slug GitHub sah %q seharusnya diterima", good)
		}
	}
	for _, bad := range []string{"", "onlyowner", "a/b/c", "../user/emails", "owner/../other", "owner/repo?x=1", "owner/repo#frag", "-bad/repo", "./repo"} {
		if _, _, ok := parseGitHubRepoSlug(bad); ok {
			t.Fatalf("slug GitHub berbahaya %q seharusnya ditolak", bad)
		}
	}

	// 2. Validasi URL avatar hanya mengizinkan HTTPS ke host resmi GitHub
	for _, good := range []string{"https://avatars.githubusercontent.com/u/123?v=4", "https://github.com/octocat.png?size=96"} {
		if _, ok := validateGitHubAvatarURL(good); !ok {
			t.Fatalf("URL avatar GitHub sah %q seharusnya diterima", good)
		}
	}
	for _, bad := range []string{
		"http://github.com/octocat.png",
		"https://evil.com/a.png",
		"https://github.com@evil.com/a.png",
		"https://169.254.169.254/latest/meta-data/",
		"https://notgithubusercontent.com/x.png",
		"https://github.com:8443/octocat.png",
	} {
		if _, ok := validateGitHubAvatarURL(bad); ok {
			t.Fatalf("URL avatar berbahaya %q seharusnya ditolak", bad)
		}
	}

	// 3. Sanitasi MIME avatar menolak SVG dan HTML agar tidak memicu XSS di origin panel
	if got := sanitizeAvatarContentType("image/jpeg; charset=utf-8"); got != "image/jpeg" {
		t.Fatalf("MIME image/jpeg seharusnya dipertahankan, dapat %q", got)
	}
	for _, unsafeCT := range []string{"image/svg+xml", "text/html", "application/javascript", ""} {
		if got := sanitizeAvatarContentType(unsafeCT); got != "image/png" {
			t.Fatalf("MIME berbahaya %q seharusnya dipaksa ke image/png, dapat %q", unsafeCT, got)
		}
	}

	// 4. Uji HTTP endpoint menolak slug/username traversal & koordinat tile di luar batas
	srv, cookie, cleanup := newTestHardenedServer(t)
	defer cleanup()

	reqBranch := httptest.NewRequest(http.MethodGet, "/api/sites/git/branches?repo=../../user/emails", nil)
	reqBranch.AddCookie(cookie)
	wBranch := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wBranch, reqBranch)
	if wBranch.Code != http.StatusBadRequest {
		t.Fatalf("slug traversal pada /api/sites/git/branches seharusnya 400, dapat %d", wBranch.Code)
	}

	reqAvatar := httptest.NewRequest(http.MethodGet, "/api/sites/git/avatar?u=../../evil", nil)
	reqAvatar.AddCookie(cookie)
	wAvatar := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wAvatar, reqAvatar)
	if wAvatar.Code != http.StatusNotFound {
		t.Fatalf("username traversal pada /api/sites/git/avatar seharusnya 404, dapat %d", wAvatar.Code)
	}

	reqTile := httptest.NewRequest(http.MethodGet, "/api/waf/tiles/2/4/1.png", nil)
	reqTile.AddCookie(cookie)
	wTile := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(wTile, reqTile)
	if wTile.Code != http.StatusBadRequest {
		t.Fatalf("koordinat tile di luar rentang zoom seharusnya 400, dapat %d", wTile.Code)
	}
}

func TestPHPVersionTokenAndMetadataTCPBlocking(t *testing.T) {
	// 1. Token versi PHP untuk path socket Unix /run/php wajib numerik ketat
	for _, good := range []string{"8.3", "7.4", "8", "8.12"} {
		if !isValidPHPVersionToken(good) {
			t.Fatalf("token versi PHP sah %q seharusnya diterima", good)
		}
	}
	for _, bad := range []string{"", "../etc", "8.3/../../x", ".8", "8.", "8.3.1", "8.3;id"} {
		if isValidPHPVersionToken(bad) {
			t.Fatalf("token versi PHP berbahaya %q seharusnya ditolak", bad)
		}
	}

	// 2. dialUpstreamTCP dan TCP uptime probe wajib memblokir IP cloud metadata 169.254.169.254
	if dialUpstreamTCP("169.254.169.254", "80", 100*time.Millisecond) {
		t.Fatalf("dialUpstreamTCP seharusnya menolak alamat cloud metadata 169.254.169.254")
	}
	out := runUptimeProbe(t.Context(), &store.UptimeMonitor{
		MonitorType: "tcp",
		Target:      "169.254.169.254:80",
		TimeoutSec:  2,
	})
	if out.Status != "down" || !strings.Contains(strings.ToLower(out.ErrMsg), "diblokir") {
		t.Fatalf("probe TCP uptime ke 169.254.169.254 seharusnya diblokir, dapat: %+v", out)
	}
}
