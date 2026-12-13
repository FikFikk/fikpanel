package store

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAtRestSecretEncryptionAndMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "fikpanel.db")
	ctx := context.Background()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("gagal membuka store: %v", err)
	}

	// 1. Pastikan berkas master key .panel.key terbentuk di luar SQLite
	keyPath := st.SecretKeyPath()
	if keyPath == "" {
		t.Fatal("SecretKeyPath tidak boleh kosong untuk database berbasis disk")
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("berkas master key %s tidak ditemukan: %v", keyPath, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("izin berkas master key = %o; ingin 0600", info.Mode().Perm())
	}

	// 2. Uji enkripsi databases.password
	dbPlain := "SangatRahasia!DB#2026"
	if _, err := st.CreateDatabase(ctx, DatabaseRecord{
		Engine: "mysql", Name: "app_prod", Username: "app_user", Password: dbPlain, Location: "localhost",
	}); err != nil {
		t.Fatalf("CreateDatabase gagal: %v", err)
	}
	var rawDBPass string
	if err := st.DB().QueryRowContext(ctx, `SELECT password FROM databases WHERE name = 'app_prod'`).Scan(&rawDBPass); err != nil {
		t.Fatalf("query mentah databases gagal: %v", err)
	}
	if !IsSecretEncrypted(rawDBPass) || strings.Contains(rawDBPass, dbPlain) {
		t.Errorf("databases.password tersimpan tanpa enkripsi: %q", rawDBPass)
	}
	gotDB, err := st.GetDatabaseByName(ctx, "mysql", "app_prod")
	if err != nil || gotDB.Password != dbPlain {
		t.Fatalf("GetDatabaseByName = %q, %v; ingin %q", gotDB.Password, err, dbPlain)
	}

	// 3. Uji enkripsi backup_configs.s3_secret_key
	s3Secret := "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	bID, err := st.CreateBackupConfig(ctx, &BackupConfig{
		Name: "S3 Harian", TargetType: "database", TargetName: "app_prod", StorageType: "s3",
		S3Bucket: "prod-bak", S3AccessKey: "AKIAEXAMPLE", S3SecretKey: s3Secret, KeepCopies: 7,
	})
	if err != nil {
		t.Fatalf("CreateBackupConfig gagal: %v", err)
	}
	var rawS3 string
	if err := st.DB().QueryRowContext(ctx, `SELECT s3_secret_key FROM backup_configs WHERE id = ?`, bID).Scan(&rawS3); err != nil {
		t.Fatalf("query mentah backup_configs gagal: %v", err)
	}
	if !IsSecretEncrypted(rawS3) || strings.Contains(rawS3, s3Secret) {
		t.Errorf("backup_configs.s3_secret_key tidak terenkripsi: %q", rawS3)
	}
	gotBak, err := st.GetBackupConfig(ctx, bID)
	if err != nil || gotBak.S3SecretKey != s3Secret {
		t.Fatalf("GetBackupConfig = %q, %v; ingin %q", gotBak.S3SecretKey, err, s3Secret)
	}

	// 4. Uji enkripsi ai_providers.api_key
	aiKey := "sk-live-secret-ai-token-998877"
	prov := &AIProvider{Name: "OpenAI Prod", Kind: "openai_compat", APIKey: aiKey, Model: "gpt-4o"}
	if err := st.CreateAIProvider(ctx, prov); err != nil {
		t.Fatalf("CreateAIProvider gagal: %v", err)
	}
	var rawAI string
	if err := st.DB().QueryRowContext(ctx, `SELECT api_key FROM ai_providers WHERE id = ?`, prov.ID).Scan(&rawAI); err != nil {
		t.Fatalf("query mentah ai_providers gagal: %v", err)
	}
	if !IsSecretEncrypted(rawAI) || strings.Contains(rawAI, aiKey) {
		t.Errorf("ai_providers.api_key tidak terenkripsi: %q", rawAI)
	}
	gotAI, err := st.GetAIProvider(ctx, prov.ID)
	if err != nil || gotAI.APIKey != aiKey {
		t.Fatalf("GetAIProvider = %q, %v; ingin %q", gotAI.APIKey, err, aiKey)
	}

	// 5. Uji enkripsi site_deploy_configs.webhook_secret
	site, err := st.CreateSite(ctx, &Site{
		Domain: "secret-test.example.com", Aliases: "[]", Kind: "php", RootPath: "/home/fikpanel/web/secret-test.example.com/public",
		SSLMode: "none", Enabled: 1,
	})
	if err != nil {
		t.Fatalf("CreateSite gagal: %v", err)
	}
	cfg, err := st.GetOrInitSiteDeployConfig(ctx, site.ID)
	if err != nil || cfg.WebhookSecret == "" {
		t.Fatalf("GetOrInitSiteDeployConfig gagal: %v", err)
	}
	var rawHook string
	if err := st.DB().QueryRowContext(ctx, `SELECT webhook_secret FROM site_deploy_configs WHERE site_id = ?`, site.ID).Scan(&rawHook); err != nil {
		t.Fatalf("query mentah site_deploy_configs gagal: %v", err)
	}
	if !IsSecretEncrypted(rawHook) || strings.Contains(rawHook, cfg.WebhookSecret) {
		t.Errorf("site_deploy_configs.webhook_secret tidak terenkripsi: %q", rawHook)
	}

	// 6. Uji enkripsi acme_dns_providers.credentials_json
	if err := st.SaveACMEDNSProvider(ctx, "cloudflare", map[string]string{"CLOUDFLARE_DNS_API_TOKEN": "cf-secret-dns-123"}); err != nil {
		t.Fatalf("SaveACMEDNSProvider gagal: %v", err)
	}
	var rawACME string
	if err := st.DB().QueryRowContext(ctx, `SELECT credentials_json FROM acme_dns_providers WHERE provider = 'cloudflare'`).Scan(&rawACME); err != nil {
		t.Fatalf("query mentah acme_dns_providers gagal: %v", err)
	}
	if !IsSecretEncrypted(rawACME) || strings.Contains(rawACME, "cf-secret-dns-123") {
		t.Errorf("acme_dns_providers.credentials_json tidak terenkripsi: %q", rawACME)
	}
	creds, _, err := st.GetACMEDNSProvider(ctx, "cloudflare")
	if err != nil || creds["CLOUDFLARE_DNS_API_TOKEN"] != "cf-secret-dns-123" {
		t.Fatalf("GetACMEDNSProvider = %v, %v", creds, err)
	}

	// 7. Uji enkripsi settings sensitif vs pengaturan non-sensitif
	ghToken := "ghp_ExampleSuperSecretToken123456"
	if err := st.SetSetting(ctx, "github_token", ghToken); err != nil {
		t.Fatalf("SetSetting github_token gagal: %v", err)
	}
	if err := st.SetSetting(ctx, "panel_theme", "dark"); err != nil {
		t.Fatalf("SetSetting panel_theme gagal: %v", err)
	}
	var rawGH, rawTheme string
	_ = st.DB().QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'github_token'`).Scan(&rawGH)
	_ = st.DB().QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'panel_theme'`).Scan(&rawTheme)
	if !IsSecretEncrypted(rawGH) || strings.Contains(rawGH, ghToken) {
		t.Errorf("settings.github_token tidak terenkripsi: %q", rawGH)
	}
	if IsSecretEncrypted(rawTheme) || rawTheme != "dark" {
		t.Errorf("settings non-sensitif panel_theme tidak boleh terenkripsi: %q", rawTheme)
	}
	gotGH, err := st.GetSetting(ctx, "github_token")
	if err != nil || gotGH != ghToken {
		t.Fatalf("GetSetting(github_token) = %q, %v; ingin %q", gotGH, err, ghToken)
	}

	// 7b. Uji enkripsi system_webhooks.webhook_url (token Telegram / webhook Discord)
	tgURL := "tg://998877:AAExampleTelegramBotSecretToken@123456789"
	hookID, err := st.CreateWebhook(ctx, &SystemWebhook{
		Name: "Alert Telegram", Channel: "telegram", WebhookURL: tgURL, NotifyOnHighCPU: true,
	})
	if err != nil {
		t.Fatalf("CreateWebhook gagal: %v", err)
	}
	var rawWebhookURL string
	if err := st.DB().QueryRowContext(ctx, `SELECT webhook_url FROM system_webhooks WHERE id = ?`, hookID).Scan(&rawWebhookURL); err != nil {
		t.Fatalf("query mentah system_webhooks gagal: %v", err)
	}
	if !IsSecretEncrypted(rawWebhookURL) || strings.Contains(rawWebhookURL, "AAExampleTelegramBotSecretToken") {
		t.Errorf("system_webhooks.webhook_url tidak terenkripsi di disk: %q", rawWebhookURL)
	}
	gotHook, err := st.GetWebhook(ctx, hookID)
	if err != nil || gotHook.WebhookURL != tgURL {
		t.Fatalf("GetWebhook = %q, %v; ingin %q", gotHook.WebhookURL, err, tgURL)
	}

	// 8. Uji migrasi otomatis plaintext lawas saat store dibuka kembali
	legacyPass := "LegacyPlaintextPass!99"
	legacyToken := "ghp_LegacyPlaintextToken999"
	legacyHook := "https://discord.com/api/webhooks/111/LegacyDiscordSecret999"
	_, _ = st.DB().ExecContext(ctx, `INSERT INTO databases (engine, name, username, password, location, created_at) VALUES ('mysql', 'legacy_db', 'legacy_u', ?, 'localhost', 1)`, legacyPass)
	_, _ = st.DB().ExecContext(ctx, `INSERT OR REPLACE INTO settings (key, value) VALUES ('telegram_bot_token', ?)`, legacyToken)
	_, _ = st.DB().ExecContext(ctx, `INSERT INTO system_webhooks (name, channel, webhook_url, created_at) VALUES ('Legacy Discord', 'discord', ?, 1)`, legacyHook)
	_ = st.Close()

	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("gagal membuka ulang store untuk uji migrasi: %v", err)
	}
	defer st2.Close()

	var migratedDBPass, migratedTG, migratedHook string
	_ = st2.DB().QueryRowContext(ctx, `SELECT password FROM databases WHERE name = 'legacy_db'`).Scan(&migratedDBPass)
	_ = st2.DB().QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'telegram_bot_token'`).Scan(&migratedTG)
	_ = st2.DB().QueryRowContext(ctx, `SELECT webhook_url FROM system_webhooks WHERE name = 'Legacy Discord'`).Scan(&migratedHook)
	if !IsSecretEncrypted(migratedDBPass) || strings.Contains(migratedDBPass, legacyPass) {
		t.Errorf("migrasi otomatis legacy databases.password gagal: %q", migratedDBPass)
	}
	if !IsSecretEncrypted(migratedTG) || strings.Contains(migratedTG, legacyToken) {
		t.Errorf("migrasi otomatis legacy telegram_bot_token gagal: %q", migratedTG)
	}
	if !IsSecretEncrypted(migratedHook) || strings.Contains(migratedHook, "LegacyDiscordSecret999") {
		t.Errorf("migrasi otomatis legacy system_webhooks.webhook_url gagal: %q", migratedHook)
	}
	gotLegacyDB, err := st2.GetDatabaseByName(ctx, "mysql", "legacy_db")
	if err != nil || gotLegacyDB.Password != legacyPass {
		t.Fatalf("dekripsi pasca-migrasi databases.password = %q, %v; ingin %q", gotLegacyDB.Password, err, legacyPass)
	}
	gotLegacyTG, err := st2.GetSetting(ctx, "telegram_bot_token")
	if err != nil || gotLegacyTG != legacyToken {
		t.Fatalf("dekripsi pasca-migrasi telegram_bot_token = %q, %v; ingin %q", gotLegacyTG, err, legacyToken)
	}
	hooksAfter, err := st2.ListWebhooks(ctx)
	if err != nil {
		t.Fatalf("ListWebhooks pasca-migrasi gagal: %v", err)
	}
	foundLegacyHook := false
	for _, h := range hooksAfter {
		if h.Name == "Legacy Discord" && h.WebhookURL == legacyHook {
			foundLegacyHook = true
			break
		}
	}
	if !foundLegacyHook {
		t.Fatalf("dekripsi pasca-migrasi system_webhooks.webhook_url gagal menemukan %q", legacyHook)
	}
}
