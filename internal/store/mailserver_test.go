package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// openMailServerTestStore membuka database SQLite sementara untuk pengujian skema mail server
func openMailServerTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "mailserver.db"))
	if err != nil {
		t.Fatalf("gagal membuka store uji: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// mustCreateDomain membuat domain contoh untuk dipakai ulang oleh beberapa pengujian
func mustCreateDomain(t *testing.T, st *Store, domain string) *MailDomain {
	t.Helper()
	d := &MailDomain{
		Domain:          domain,
		MailHostname:    "mail." + domain,
		WebmailHostname: "webmail." + domain,
		WebmailEnabled:  true,
		Active:          true,
	}
	if _, err := st.CreateMailDomain(context.Background(), d); err != nil {
		t.Fatalf("gagal membuat domain %s: %v", domain, err)
	}
	return d
}

// mustCreateMailbox membuat mailbox contoh untuk dipakai ulang oleh beberapa pengujian
func mustCreateMailbox(t *testing.T, st *Store, domainID int64, local, domain, hash string) *MailMailbox {
	t.Helper()
	m := &MailMailbox{
		DomainID:     domainID,
		LocalPart:    local,
		Email:        local + "@" + domain,
		DisplayName:  strings.ToUpper(local),
		PasswordHash: hash,
		QuotaMB:      1024,
		Active:       true,
	}
	if _, err := st.CreateMailMailbox(context.Background(), m); err != nil {
		t.Fatalf("gagal membuat mailbox %s: %v", m.Email, err)
	}
	return m
}

func TestMailServerMigrationApplied(t *testing.T) {
	st := openMailServerTestStore(t)
	ctx := context.Background()

	var applied int
	if err := st.DB().QueryRowContext(ctx,
		"SELECT COUNT(1) FROM schema_migrations WHERE version = '026_mail_server.sql'",
	).Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("migrasi 026 harus tercatat tepat sekali: applied=%d err=%v", applied, err)
	}

	tables := []string{
		"mail_domains", "mail_mailboxes", "mail_aliases",
		"mail_dmarc_reports", "webmail_sessions", "webmail_sso_tokens",
	}
	for _, tbl := range tables {
		var cnt int
		if err := st.DB().QueryRowContext(ctx,
			"SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name = ?", tbl,
		).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("tabel %s tidak ditemukan: cnt=%d err=%v", tbl, cnt, err)
		}
	}

	indexes := []string{
		"idx_mail_mailboxes_domain", "idx_mail_aliases_domain", "idx_mail_dmarc_reports_domain_end",
		"idx_webmail_sessions_mailbox", "idx_webmail_sessions_expires", "idx_webmail_sso_expires",
	}
	for _, idx := range indexes {
		var cnt int
		if err := st.DB().QueryRowContext(ctx,
			"SELECT COUNT(1) FROM sqlite_master WHERE type = 'index' AND name = ?", idx,
		).Scan(&cnt); err != nil || cnt != 1 {
			t.Fatalf("indeks %s tidak ditemukan: cnt=%d err=%v", idx, cnt, err)
		}
	}
}

func TestMailServerDomainCRUDAndCascadeDelete(t *testing.T) {
	st := openMailServerTestStore(t)
	ctx := context.Background()

	d := &MailDomain{
		Domain:          "  Example.TEST ",
		MailHostname:    "MAIL.Example.TEST",
		WebmailHostname: "WEBMAIL.Example.TEST",
		WebmailEnabled:  true,
		Active:          true,
	}
	id, err := st.CreateMailDomain(ctx, d)
	if err != nil {
		t.Fatalf("gagal membuat domain: %v", err)
	}
	if d.Domain != "example.test" || d.SPFPolicy != "~all" || d.DMARCPolicy != "none" || d.DMARCPct != 100 {
		t.Fatalf("normalisasi/default domain tidak sesuai: %+v", d)
	}

	// Duplikat domain wajib ditolak
	if _, err := st.CreateMailDomain(ctx, &MailDomain{Domain: "EXAMPLE.test", MailHostname: "m.example.test"}); !errors.Is(err, ErrMailDomainExists) {
		t.Fatalf("duplikat domain harus ErrMailDomainExists, dapat %v", err)
	}

	mb := mustCreateMailbox(t, st, id, "alice", "example.test", "{SHA512-CRYPT}hash1")
	if _, err := st.CreateMailAlias(ctx, &MailAlias{
		DomainID: id, SourceEmail: "info@example.test", DestinationEmail: mb.Email, Active: true,
	}); err != nil {
		t.Fatalf("gagal membuat alias: %v", err)
	}
	if _, err := st.UpsertDMARCReport(ctx, &DMARCReport{
		DomainID: id, ReportID: "r1", OrgName: "google.com", BeginTS: 100, EndTS: 200, PolicyP: "none", TotalCount: 5, PassCount: 5,
	}); err != nil {
		t.Fatalf("gagal membuat laporan DMARC: %v", err)
	}
	if err := st.CreateWebmailSession(ctx, "tok-cascade", &WebmailSession{
		MailboxID: mb.ID, Email: mb.Email, IMAPUsername: mb.Email, ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}, "secret-cascade"); err != nil {
		t.Fatalf("gagal membuat sesi webmail: %v", err)
	}
	if err := st.CreateWebmailSSOToken(ctx, "sso-cascade", mb.ID, 1, time.Minute); err != nil {
		t.Fatalf("gagal membuat token SSO: %v", err)
	}

	// Perbarui kebijakan, DKIM, dan TLS
	d.SPFPolicy = "-all"
	d.SPFIncludes = "include:_spf.google.com"
	d.DMARCPolicy = "reject"
	d.DMARCPct = 50
	d.DMARCADKIM = "s"
	d.DMARCASPF = "s"
	d.DMARCRUA = "mailto:dmarc@example.test"
	d.CatchAllTarget = "catch@example.test"
	if err := st.UpdateMailDomainPolicy(ctx, d); err != nil {
		t.Fatalf("gagal memperbarui kebijakan domain: %v", err)
	}
	if err := st.UpdateMailDomainDKIM(ctx, id, "s2026", "v=DKIM1; k=rsa; p=ABC", "/etc/rspamd/dkim/example.test.key"); err != nil {
		t.Fatalf("gagal memperbarui DKIM: %v", err)
	}
	if err := st.UpdateMailDomainTLS(ctx, id, true); err != nil {
		t.Fatalf("gagal memperbarui TLS: %v", err)
	}

	got, err := st.GetMailDomainByName(ctx, "EXAMPLE.TEST")
	if err != nil {
		t.Fatalf("gagal membaca domain berdasarkan nama: %v", err)
	}
	if got.MailboxCount != 1 || got.AliasCount != 1 || !got.TLSEnabled || got.DKIMSelector != "s2026" || got.DMARCPolicy != "reject" || got.DMARCPct != 50 {
		t.Fatalf("metadata domain tidak sesuai: %+v", got)
	}

	list, err := st.ListMailDomains(ctx)
	if err != nil || len(list) != 1 || list[0].MailboxCount != 1 || list[0].AliasCount != 1 {
		t.Fatalf("list domain harus memuat 1 domain dengan hitungan akurat: %+v err=%v", list, err)
	}

	// Hapus domain wajib menghapus seluruh tabel anak secara cascade
	if err := st.DeleteMailDomain(ctx, id); err != nil {
		t.Fatalf("gagal menghapus domain: %v", err)
	}
	if _, err := st.GetMailDomain(ctx, id); !errors.Is(err, ErrMailDomainNotFound) {
		t.Fatalf("domain terhapus harus ErrMailDomainNotFound, dapat %v", err)
	}
	for _, tbl := range []string{"mail_mailboxes", "mail_aliases", "mail_dmarc_reports", "webmail_sessions", "webmail_sso_tokens"} {
		var cnt int
		if err := st.DB().QueryRowContext(ctx, "SELECT COUNT(1) FROM "+tbl).Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("cascade delete gagal untuk tabel %s: sisa=%d err=%v", tbl, cnt, err)
		}
	}
}

func TestMailServerMailboxCRUDAndSessionRevocation(t *testing.T) {
	st := openMailServerTestStore(t)
	ctx := context.Background()

	d1 := mustCreateDomain(t, st, "one.test")
	d2 := mustCreateDomain(t, st, "two.test")
	m1 := mustCreateMailbox(t, st, d1.ID, "alice", "one.test", "{SHA512-CRYPT}old1")
	_ = mustCreateMailbox(t, st, d2.ID, "bob", "two.test", "{SHA512-CRYPT}old2")

	// Duplikat email wajib ditolak
	if _, err := st.CreateMailMailbox(ctx, &MailMailbox{
		DomainID: d1.ID, LocalPart: "alice", Email: "ALICE@one.test", PasswordHash: "x", Active: true,
	}); !errors.Is(err, ErrMailMailboxExists) {
		t.Fatalf("duplikat mailbox harus ErrMailMailboxExists, dapat %v", err)
	}

	// List lintas domain (domainID == 0) dan per domain
	all, err := st.ListMailMailboxes(ctx, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("list lintas domain harus 2 mailbox: len=%d err=%v", len(all), err)
	}
	perDomain, err := st.ListMailMailboxes(ctx, d1.ID)
	if err != nil || len(perDomain) != 1 || perDomain[0].Email != m1.Email {
		t.Fatalf("list per domain tidak sesuai: %+v err=%v", perDomain, err)
	}

	// Update tanpa ubah password dan tetap aktif tidak mencabut sesi
	if err := st.CreateWebmailSession(ctx, "sess-1", &WebmailSession{
		MailboxID: m1.ID, Email: m1.Email, IMAPUsername: m1.Email, ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}, "pw-1"); err != nil {
		t.Fatalf("gagal membuat sesi: %v", err)
	}
	if err := st.UpdateMailMailbox(ctx, m1.ID, "Alice Baru", 2048, true, ""); err != nil {
		t.Fatalf("gagal update mailbox: %v", err)
	}
	if _, _, err := st.GetWebmailSession(ctx, "sess-1"); err != nil {
		t.Fatalf("sesi tidak boleh dicabut jika password/status aktif tidak berubah: %v", err)
	}

	// Perubahan password wajib mencabut sesi aktif dan token SSO
	if err := st.CreateWebmailSSOToken(ctx, "sso-rev-pw", m1.ID, 1, time.Minute); err != nil {
		t.Fatalf("gagal membuat token SSO: %v", err)
	}
	if err := st.UpdateMailMailbox(ctx, m1.ID, "Alice Baru", 2048, true, "{SHA512-CRYPT}new1"); err != nil {
		t.Fatalf("gagal ganti password mailbox: %v", err)
	}
	if _, _, err := st.GetWebmailSession(ctx, "sess-1"); !errors.Is(err, ErrWebmailSessionNotFound) {
		t.Fatalf("sesi wajib dicabut saat password berubah, dapat %v", err)
	}
	if _, err := st.ConsumeWebmailSSOToken(ctx, "sso-rev-pw"); !errors.Is(err, ErrWebmailSSOTokenInvalid) {
		t.Fatalf("token SSO wajib dicabut saat password berubah, dapat %v", err)
	}

	// Menonaktifkan mailbox wajib mencabut sesi aktif
	if err := st.CreateWebmailSession(ctx, "sess-2", &WebmailSession{
		MailboxID: m1.ID, Email: m1.Email, IMAPUsername: m1.Email, ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}, "pw-2"); err != nil {
		t.Fatalf("gagal membuat sesi ke-2: %v", err)
	}
	if err := st.UpdateMailMailbox(ctx, m1.ID, "Alice Baru", 2048, false, ""); err != nil {
		t.Fatalf("gagal menonaktifkan mailbox: %v", err)
	}
	if _, _, err := st.GetWebmailSession(ctx, "sess-2"); !errors.Is(err, ErrWebmailSessionNotFound) {
		t.Fatalf("sesi wajib dicabut saat mailbox dinonaktifkan, dapat %v", err)
	}

	// Update profil webmail beserta pergantian password
	if err := st.CreateWebmailSession(ctx, "sess-3", &WebmailSession{
		MailboxID: m1.ID, Email: m1.Email, IMAPUsername: m1.Email, ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}, "pw-3"); err != nil {
		t.Fatalf("gagal membuat sesi ke-3: %v", err)
	}
	if err := st.UpdateMailMailboxProfile(ctx, m1.ID, "Alice Profil", "<b>Salam</b>", "always", "{SHA512-CRYPT}new2"); err != nil {
		t.Fatalf("gagal update profil mailbox: %v", err)
	}
	updated, err := st.GetMailMailboxByEmail(ctx, "ALICE@one.test")
	if err != nil {
		t.Fatalf("gagal memuat mailbox: %v", err)
	}
	if updated.SignatureHTML != "<b>Salam</b>" || updated.ExternalImagesPolicy != "always" || updated.PasswordHash != "{SHA512-CRYPT}new2" {
		t.Fatalf("profil mailbox tidak tersimpan benar: %+v", updated)
	}
	if _, _, err := st.GetWebmailSession(ctx, "sess-3"); !errors.Is(err, ErrWebmailSessionNotFound) {
		t.Fatalf("sesi wajib dicabut saat ganti password lewat profil, dapat %v", err)
	}

	if err := st.DeleteMailMailbox(ctx, m1.ID); err != nil {
		t.Fatalf("gagal menghapus mailbox: %v", err)
	}
	if _, err := st.GetMailMailbox(ctx, m1.ID); !errors.Is(err, ErrMailMailboxNotFound) {
		t.Fatalf("mailbox terhapus harus ErrMailMailboxNotFound, dapat %v", err)
	}
}

func TestMailServerAliasCRUDAndDuplicateRejection(t *testing.T) {
	st := openMailServerTestStore(t)
	ctx := context.Background()

	d1 := mustCreateDomain(t, st, "alias1.test")
	d2 := mustCreateDomain(t, st, "alias2.test")

	a1 := &MailAlias{DomainID: d1.ID, SourceEmail: "SALES@alias1.test", DestinationEmail: "Team@alias1.test", Active: true}
	id1, err := st.CreateMailAlias(ctx, a1)
	if err != nil {
		t.Fatalf("gagal membuat alias pertama: %v", err)
	}
	if _, err := st.CreateMailAlias(ctx, &MailAlias{
		DomainID: d1.ID, SourceEmail: "sales@alias1.test", DestinationEmail: "team@alias1.test", Active: true,
	}); !errors.Is(err, ErrMailAliasExists) {
		t.Fatalf("duplikat alias harus ErrMailAliasExists, dapat %v", err)
	}
	if _, err := st.CreateMailAlias(ctx, &MailAlias{
		DomainID: d2.ID, SourceEmail: "hi@alias2.test", DestinationEmail: "boss@alias2.test", Active: true,
	}); err != nil {
		t.Fatalf("gagal membuat alias kedua: %v", err)
	}

	all, err := st.ListMailAliases(ctx, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("list lintas domain harus 2 alias: len=%d err=%v", len(all), err)
	}
	onlyD1, err := st.ListMailAliases(ctx, d1.ID)
	if err != nil || len(onlyD1) != 1 || onlyD1[0].SourceEmail != "sales@alias1.test" {
		t.Fatalf("list alias per domain tidak sesuai: %+v err=%v", onlyD1, err)
	}

	if err := st.DeleteMailAlias(ctx, id1); err != nil {
		t.Fatalf("gagal menghapus alias: %v", err)
	}
	if err := st.DeleteMailAlias(ctx, id1); !errors.Is(err, ErrMailAliasNotFound) {
		t.Fatalf("hapus alias kedua kali harus ErrMailAliasNotFound, dapat %v", err)
	}
}

func TestMailServerDMARCReportDedupAndOrdering(t *testing.T) {
	st := openMailServerTestStore(t)
	ctx := context.Background()
	d := mustCreateDomain(t, st, "dmarc.test")

	rOld := &DMARCReport{
		DomainID: d.ID, ReportID: "rep-1", OrgName: "google.com",
		BeginTS: 1000, EndTS: 2000, PolicyP: "none", TotalCount: 10, PassCount: 9, FailCount: 1,
	}
	inserted, err := st.UpsertDMARCReport(ctx, rOld)
	if err != nil || !inserted {
		t.Fatalf("insert laporan pertama harus true: inserted=%v err=%v", inserted, err)
	}

	// Duplikat (domain_id, org_name, report_id) tidak boleh error dan harus inserted=false
	inserted, err = st.UpsertDMARCReport(ctx, &DMARCReport{
		DomainID: d.ID, ReportID: "rep-1", OrgName: "google.com",
		BeginTS: 1000, EndTS: 2000, PolicyP: "reject", TotalCount: 99,
	})
	if err != nil || inserted {
		t.Fatalf("insert duplikat harus false tanpa error: inserted=%v err=%v", inserted, err)
	}

	rNew := &DMARCReport{
		DomainID: d.ID, ReportID: "rep-2", OrgName: "microsoft.com",
		BeginTS: 3000, EndTS: 4000, PolicyP: "quarantine", TotalCount: 4, PassCount: 4, FailCount: 0, RecordsJSON: `[{"ip":"1.2.3.4"}]`,
	}
	if inserted, err := st.UpsertDMARCReport(ctx, rNew); err != nil || !inserted {
		t.Fatalf("insert laporan kedua harus true: inserted=%v err=%v", inserted, err)
	}

	list, err := st.ListDMARCReports(ctx, d.ID, 0, 10)
	if err != nil || len(list) != 2 {
		t.Fatalf("harus ada 2 laporan DMARC: len=%d err=%v", len(list), err)
	}
	if list[0].ReportID != "rep-2" || list[1].ReportID != "rep-1" {
		t.Fatalf("urutan laporan harus end_ts DESC: %+v", list)
	}

	filtered, err := st.ListDMARCReports(ctx, d.ID, 3000, 1)
	if err != nil || len(filtered) != 1 || filtered[0].ReportID != "rep-2" {
		t.Fatalf("filter sinceTS/limit tidak sesuai: %+v err=%v", filtered, err)
	}
}

func TestMailServerWebmailSessionEncryptionAndExpiry(t *testing.T) {
	st := openMailServerTestStore(t)
	ctx := context.Background()
	d := mustCreateDomain(t, st, "webmail.test")
	mb := mustCreateMailbox(t, st, d.ID, "user", "webmail.test", "hash")

	rawToken := "raw-session-token-xyz"
	plainSecret := "super-secret-imap-password"
	oldTime := time.Now().Add(-5 * time.Minute).Unix()
	sess := &WebmailSession{
		MailboxID:    mb.ID,
		Email:        mb.Email,
		IMAPUsername: mb.Email,
		IsSSO:        false,
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
		CreatedAt:    oldTime,
		LastUsedAt:   oldTime,
	}
	if err := st.CreateWebmailSession(ctx, rawToken, sess, plainSecret); err != nil {
		t.Fatalf("gagal membuat sesi webmail: %v", err)
	}

	// Verifikasi token di-hash dan kredensial terenkripsi AES-256-GCM di disk
	var storedHash, storedEnc string
	if err := st.DB().QueryRowContext(ctx,
		"SELECT token_hash, secret_enc FROM webmail_sessions",
	).Scan(&storedHash, &storedEnc); err != nil {
		t.Fatalf("gagal membaca baris mentah sesi webmail: %v", err)
	}
	if storedHash == rawToken {
		t.Fatal("token sesi mentah tidak boleh disimpan langsung di database")
	}
	if !strings.HasPrefix(storedEnc, "enc:v1:") || strings.Contains(storedEnc, plainSecret) {
		t.Fatalf("secret_enc harus terenkripsi enc:v1: tanpa plaintext, dapat %q", storedEnc)
	}

	got, secret, err := st.GetWebmailSession(ctx, rawToken)
	if err != nil {
		t.Fatalf("gagal membaca sesi webmail: %v", err)
	}
	if secret != plainSecret || got.Email != mb.Email || got.LastUsedAt <= oldTime {
		t.Fatalf("hasil GetWebmailSession tidak sesuai: sess=%+v secretMatch=%v", got, secret == plainSecret)
	}

	// Fail-closed jika secret_enc dirusak menjadi plaintext
	if _, err := st.DB().ExecContext(ctx, "UPDATE webmail_sessions SET secret_enc = 'plaintext' WHERE token_hash = ?", storedHash); err != nil {
		t.Fatalf("gagal memodifikasi baris uji: %v", err)
	}
	if _, _, err := st.GetWebmailSession(ctx, rawToken); err == nil {
		t.Fatal("GetWebmailSession harus fail-closed untuk secret_enc tidak terenkripsi")
	}

	// Sesi kedaluwarsa harus ditolak dan ikut dibersihkan oleh PurgeExpiredWebmailSessions
	if err := st.CreateWebmailSession(ctx, "expired-tok", &WebmailSession{
		MailboxID: mb.ID, Email: mb.Email, IMAPUsername: mb.Email,
		ExpiresAt: time.Now().Add(-time.Second).Unix(),
	}, "expired-secret"); err != nil {
		t.Fatalf("gagal membuat sesi kedaluwarsa: %v", err)
	}
	if _, _, err := st.GetWebmailSession(ctx, "expired-tok"); !errors.Is(err, ErrWebmailSessionNotFound) {
		t.Fatalf("sesi kedaluwarsa harus ErrWebmailSessionNotFound, dapat %v", err)
	}
	purged, err := st.PurgeExpiredWebmailSessions(ctx)
	if err != nil || purged != 1 {
		t.Fatalf("purge harus menghapus 1 sesi kedaluwarsa: purged=%d err=%v", purged, err)
	}

	if err := st.DeleteWebmailSession(ctx, rawToken); err != nil {
		t.Fatalf("gagal menghapus sesi: %v", err)
	}
	if _, _, err := st.GetWebmailSession(ctx, rawToken); !errors.Is(err, ErrWebmailSessionNotFound) {
		t.Fatalf("sesi terhapus harus ErrWebmailSessionNotFound, dapat %v", err)
	}
}

func TestMailServerWebmailSSOTokenAtomicSingleUseAndExpiry(t *testing.T) {
	st := openMailServerTestStore(t)
	ctx := context.Background()
	d := mustCreateDomain(t, st, "sso.test")
	mb := mustCreateMailbox(t, st, d.ID, "admin", "sso.test", "hash")

	// Uji atomisitas konsumsi konkuren: tepat satu goroutine boleh berhasil
	rawToken := "sso-concurrent-token"
	if err := st.CreateWebmailSSOToken(ctx, rawToken, mb.ID, 42, time.Minute); err != nil {
		t.Fatalf("gagal membuat token SSO: %v", err)
	}

	var okCount atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			id, err := st.ConsumeWebmailSSOToken(ctx, rawToken)
			if err == nil && id == mb.ID {
				okCount.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if okCount.Load() != 1 {
		t.Fatalf("token SSO hanya boleh berhasil dikonsumsi tepat 1 kali, dapat %d", okCount.Load())
	}
	if _, err := st.ConsumeWebmailSSOToken(ctx, rawToken); !errors.Is(err, ErrWebmailSSOTokenInvalid) {
		t.Fatalf("konsumsi kedua harus ErrWebmailSSOTokenInvalid, dapat %v", err)
	}

	// Token kedaluwarsa harus ditolak dan dihapus
	if err := st.CreateWebmailSSOToken(ctx, "sso-expired", mb.ID, 42, -5*time.Second); err != nil {
		t.Fatalf("gagal membuat token SSO kedaluwarsa: %v", err)
	}
	if _, err := st.ConsumeWebmailSSOToken(ctx, "sso-expired"); !errors.Is(err, ErrWebmailSSOTokenInvalid) {
		t.Fatalf("token SSO kedaluwarsa harus ErrWebmailSSOTokenInvalid, dapat %v", err)
	}
	var leftover int
	if err := st.DB().QueryRowContext(ctx, "SELECT COUNT(1) FROM webmail_sso_tokens").Scan(&leftover); err != nil || leftover != 0 {
		t.Fatalf("token SSO kedaluwarsa harus ikut terhapus setelah dicoba: sisa=%d err=%v", leftover, err)
	}
}

func TestMailServerRelayConfigAndMasterSecretEncryption(t *testing.T) {
	st := openMailServerTestStore(t)
	ctx := context.Background()

	// Simpan relay beserta password rahasia
	in := &MailRelayConfig{Host: "smtp.relay.test", Port: 587, Username: "relayuser", UseTLS: true}
	if err := st.SaveMailRelayConfig(ctx, in, "relay-pass-secret"); err != nil {
		t.Fatalf("gagal menyimpan konfigurasi relay: %v", err)
	}

	var rawVal string
	if err := st.DB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", SettingMailRelayPassword).Scan(&rawVal); err != nil {
		t.Fatalf("gagal membaca baris mentah password relay: %v", err)
	}
	if !strings.HasPrefix(rawVal, "enc:v1:") || strings.Contains(rawVal, "relay-pass-secret") {
		t.Fatalf("password relay wajib terenkripsi enc:v1:, dapat %q", rawVal)
	}

	masked, err := st.GetMailRelayConfig(ctx)
	if err != nil {
		t.Fatalf("gagal membaca konfigurasi relay masked: %v", err)
	}
	if !masked.HasPassword || masked.Password != "" || !masked.UseTLS || masked.Port != 587 {
		t.Fatalf("konfigurasi relay masked tidak sesuai: %+v", masked)
	}
	// JSON tidak boleh memuat password mentah
	b, _ := json.Marshal(masked)
	if strings.Contains(string(b), "relay-pass-secret") {
		t.Fatalf("serialisasi JSON MailRelayConfig membocorkan password: %s", string(b))
	}

	// Update tanpa password mempertahankan rahasia lama
	in.Port = 465
	if err := st.SaveMailRelayConfig(ctx, in, ""); err != nil {
		t.Fatalf("gagal memperbarui konfigurasi relay: %v", err)
	}
	got, secret, err := st.GetMailRelayConfigWithSecret(ctx)
	if err != nil || got.Port != 465 || secret != "relay-pass-secret" || !got.HasPassword {
		t.Fatalf("password relay lama harus bertahan: cfg=%+v secret=%q err=%v", got, secret, err)
	}

	// ClearPassword menghapus password tersimpan
	in.ClearPassword = true
	if err := st.SaveMailRelayConfig(ctx, in, ""); err != nil {
		t.Fatalf("gagal menghapus password relay: %v", err)
	}
	got, secret, err = st.GetMailRelayConfigWithSecret(ctx)
	if err != nil || got.HasPassword || secret != "" {
		t.Fatalf("password relay harus kosong setelah ClearPassword: cfg=%+v secret=%q err=%v", got, secret, err)
	}

	// Mengosongkan host ikut membersihkan password relay
	in.ClearPassword = false
	if err := st.SaveMailRelayConfig(ctx, in, "new-secret"); err != nil {
		t.Fatalf("gagal menyimpan ulang password relay: %v", err)
	}
	if err := st.SaveMailRelayConfig(ctx, &MailRelayConfig{Host: ""}, ""); err != nil {
		t.Fatalf("gagal mengosongkan host relay: %v", err)
	}
	if _, secret, err := st.GetMailRelayConfigWithSecret(ctx); err != nil || secret != "" {
		t.Fatalf("password relay harus kosong ketika host dikosongkan: secret=%q err=%v", secret, err)
	}

	// Master secret wajib idempoten, 32-byte hex (64 karakter), dan terenkripsi di DB
	s1, err := st.GetOrCreateMailMasterSecret(ctx)
	if err != nil || len(s1) != 64 {
		t.Fatalf("master secret tidak valid: len=%d err=%v", len(s1), err)
	}
	s2, err := st.GetOrCreateMailMasterSecret(ctx)
	if err != nil || s1 != s2 {
		t.Fatalf("master secret harus idempoten: s1=%q s2=%q err=%v", s1, s2, err)
	}
	var rawMaster string
	if err := st.DB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", SettingMailMasterSecret).Scan(&rawMaster); err != nil {
		t.Fatalf("gagal membaca baris mentah master secret: %v", err)
	}
	if !strings.HasPrefix(rawMaster, "enc:v1:") || strings.Contains(rawMaster, s1) {
		t.Fatalf("master secret wajib terenkripsi enc:v1:, dapat %q", rawMaster)
	}

	// Fail-closed: nilai plaintext maupun ciphertext enc:v1: rusak/dimodifikasi wajib ditolak
	tampered := rawMaster[:len(rawMaster)-2] + "AA"
	if tampered == rawMaster {
		tampered = rawMaster[:len(rawMaster)-2] + "BB"
	}
	cases := []struct {
		name string
		val  string
	}{
		{name: "plaintext", val: "rahasia-polos"},
		{name: "base64 tidak valid", val: "enc:v1:!!!bukan-base64-valid!!!"},
		{name: "ciphertext dimodifikasi", val: tampered},
	}
	for _, tc := range cases {
		if _, err := st.DB().ExecContext(ctx,
			"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
			SettingMailRelayPassword, tc.val,
		); err != nil {
			t.Fatalf("gagal menyuntikkan relay password %s: %v", tc.name, err)
		}
		if _, _, err := st.GetMailRelayConfigWithSecret(ctx); err == nil {
			t.Fatalf("GetMailRelayConfigWithSecret harus fail-closed untuk %s", tc.name)
		}
		if _, err := st.GetMailRelayConfig(ctx); err == nil {
			t.Fatalf("GetMailRelayConfig harus fail-closed untuk %s", tc.name)
		}

		if _, err := st.DB().ExecContext(ctx,
			"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
			SettingMailMasterSecret, tc.val,
		); err != nil {
			t.Fatalf("gagal menyuntikkan master secret %s: %v", tc.name, err)
		}
		if _, err := st.GetOrCreateMailMasterSecret(ctx); err == nil {
			t.Fatalf("GetOrCreateMailMasterSecret harus fail-closed untuk %s", tc.name)
		}
	}
}
