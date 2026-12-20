package mailserver

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"fikpanel/internal/cloudflare"
	"fikpanel/internal/mail"
	"fikpanel/internal/store"
)

type threadSafeMockRunner struct {
	mu    sync.Mutex
	calls []recordedCmd
	fn    func(name string, args ...string) ([]byte, error)
}

func (m *threadSafeMockRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	m.mu.Lock()
	m.calls = append(m.calls, recordedCmd{name: name, args: append([]string(nil), args...)})
	fn := m.fn
	m.mu.Unlock()
	if fn != nil {
		return fn(name, args...)
	}
	return nil, nil
}

func (m *threadSafeMockRunner) RunStream(_ context.Context, env []string, onLine func(string), name string, args ...string) error {
	m.mu.Lock()
	m.calls = append(m.calls, recordedCmd{name: name, args: append([]string(nil), args...)})
	fn := m.fn
	m.mu.Unlock()
	if name == "apt-get" {
		hasNonInteractive := false
		for _, e := range env {
			if e == "DEBIAN_FRONTEND=noninteractive" {
				hasNonInteractive = true
			}
		}
		if !hasNonInteractive {
			return errors.New("variabel DEBIAN_FRONTEND=noninteractive tidak ditemukan")
		}
	}
	if onLine != nil {
		onLine("run: " + name + " " + strings.Join(args, " "))
	}
	if fn != nil {
		out, err := fn(name, args...)
		emitOutputLines(out, onLine)
		return err
	}
	return nil
}

func (m *threadSafeMockRunner) getCalls() []recordedCmd {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]recordedCmd, len(m.calls))
	copy(out, m.calls)
	return out
}

type fakeCFClient struct {
	zones   []cloudflare.Zone
	records map[string][]cloudflare.DNSRecord
	saved   []cloudflare.DNSRecordInput
	nextID  int
}

func (f *fakeCFClient) ListZones(_ context.Context, _ string) ([]cloudflare.Zone, error) {
	return append([]cloudflare.Zone(nil), f.zones...), nil
}

func (f *fakeCFClient) ListDNSRecords(_ context.Context, zoneID, _ string) ([]cloudflare.DNSRecord, error) {
	return append([]cloudflare.DNSRecord(nil), f.records[zoneID]...), nil
}

func (f *fakeCFClient) SaveDNSRecord(_ context.Context, zoneID string, input cloudflare.DNSRecordInput) (*cloudflare.DNSRecord, error) {
	f.saved = append(f.saved, input)
	list := f.records[zoneID]
	if input.ID != "" {
		for i := range list {
			if list[i].ID == input.ID {
				list[i].Type = input.Type
				list[i].Name = input.Name
				list[i].Content = input.Content
				list[i].Proxied = input.Proxied
				list[i].Priority = input.Priority
				list[i].TTL = input.TTL
				f.records[zoneID] = list
				rec := list[i]
				return &rec, nil
			}
		}
	}
	f.nextID++
	rec := cloudflare.DNSRecord{
		ID:       "cf-rec-" + string(rune('a'+f.nextID)),
		Type:     input.Type,
		Name:     input.Name,
		Content:  input.Content,
		Proxied:  input.Proxied,
		Priority: input.Priority,
		TTL:      input.TTL,
	}
	f.records[zoneID] = append(list, rec)
	return &rec, nil
}

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "fikpanel.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("gagal membuka store pengujian: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	return st
}

func writeSelfSignedCert(t *testing.T, letsEncryptDir, host string, notAfter time.Time) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gagal membuat kunci sertifikat uji: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
		DNSNames:     []string{host},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("gagal membuat sertifikat X509 uji: %v", err)
	}
	dir := filepath.Join(letsEncryptDir, host)
	if err := os.MkdirAll(dir, 0750); err != nil {
		t.Fatalf("gagal membuat direktori sertifikat uji: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(filepath.Join(dir, "fullchain.pem"), certPEM, 0644); err != nil {
		t.Fatalf("gagal menulis fullchain.pem uji: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("gagal mengenkode kunci EC uji: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(filepath.Join(dir, "privkey.pem"), keyPEM, 0600); err != nil {
		t.Fatalf("gagal menulis privkey.pem uji: %v", err)
	}
}

func TestManagerFullLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	paths := newTempOSPaths(t)
	runner := &threadSafeMockRunner{}
	fixedNow := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	mgr := NewManager(Config{
		Store:     st,
		Paths:     paths,
		Runner:    runner,
		PanelPort: 1405,
		ServerIP:  "203.0.113.10",
		Now:       func() time.Time { return fixedNow },
	})

	// 1. Buat domain baru dan pastikan kunci DKIM + 6 record DNS + vhost dibuat.
	dom, recs, err := mgr.CreateDomain(ctx, "Example.COM", "", "", true)
	if err != nil {
		t.Fatalf("CreateDomain gagal: %v", err)
	}
	if dom.Domain != "example.com" || dom.MailHostname != "mail.example.com" || dom.WebmailHostname != "webmail.example.com" {
		t.Fatalf("normalisasi domain tidak sesuai: %+v", dom)
	}
	if dom.DKIMSelector != "fp202612" {
		t.Fatalf("selector DKIM seharusnya fp202612, didapat: %s", dom.DKIMSelector)
	}
	if dom.DMARCRUA != "mailto:dmarc@example.com" {
		t.Fatalf("default dmarc_rua tidak sesuai: %s", dom.DMARCRUA)
	}
	if len(recs) != 6 {
		t.Fatalf("jumlah record DNS seharusnya 6, didapat: %d", len(recs))
	}

	fi, err := os.Stat(filepath.FromSlash(dom.DKIMKeyPath))
	if err != nil {
		t.Fatalf("berkas kunci DKIM tidak ditemukan: %v", err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0640 {
		t.Fatalf("izin kunci DKIM harus 0640, didapat: %04o", fi.Mode().Perm())
	}

	// 2. Buat mailbox dan verifikasi struktur Maildir + perhitungan pemakaian disk.
	mb, err := mgr.CreateMailbox(ctx, dom.ID, "Alice", "StrongPass!123", "Alice Admin", 1024)
	if err != nil {
		t.Fatalf("CreateMailbox gagal: %v", err)
	}
	if mb.Email != "alice@example.com" {
		t.Fatalf("alamat email tidak dinormalisasi: %s", mb.Email)
	}
	msgDir := filepath.Join(paths.VmailRoot, "example.com", "alice", "new")
	msgPayload := []byte("Subject: Halo\r\n\r\nIsi pesan pengujian.")
	if err := os.WriteFile(filepath.Join(msgDir, "1.msg"), msgPayload, 0640); err != nil {
		t.Fatalf("gagal menulis berkas Maildir uji: %v", err)
	}

	alias, err := mgr.CreateAlias(ctx, dom.ID, "info@example.com", "alice@example.com")
	if err != nil {
		t.Fatalf("CreateAlias gagal: %v", err)
	}

	mbs, aliases, err := mgr.ListMailboxes(ctx, dom.ID)
	if err != nil {
		t.Fatalf("ListMailboxes gagal: %v", err)
	}
	if len(mbs) != 1 || mbs[0].UsedBytes != int64(len(msgPayload)) {
		t.Fatalf("used_bytes tidak cocok: %+v want=%d", mbs, len(msgPayload))
	}
	if len(aliases) != 1 || aliases[0].ID != alias.ID {
		t.Fatalf("daftar alias tidak cocok: %+v", aliases)
	}

	// Verifikasi isolasi ID akun negatif untuk internal/mail.Service.
	acct := mgr.BuildLocalMailAccount(mb, mb.Email+"*"+MasterUserName, "dummy-secret")
	if acct.ID != -mb.ID || acct.IMAP.Port != 993 || acct.IMAP.Security != mail.SecurityTLS || acct.SMTP.Port != 587 || acct.SMTP.Security != mail.SecurityStartTLS {
		t.Fatalf("konfigurasi BuildLocalMailAccount tidak sesuai: %+v", acct)
	}

	// 3. Autentikasi mailbox: valid, password salah, mailbox nonaktif, domain nonaktif.
	if _, _, err := mgr.AuthenticateMailbox(ctx, "ALICE@example.com", "StrongPass!123"); err != nil {
		t.Fatalf("AuthenticateMailbox valid gagal: %v", err)
	}
	if _, _, err := mgr.AuthenticateMailbox(ctx, "alice@example.com", "WrongPass!123"); err == nil {
		t.Fatal("AuthenticateMailbox seharusnya menolak password salah")
	}

	// 4. Token SSO: valid + replay ditolak.
	rawSSO, webHost, webEnabled, err := mgr.CreateMailboxSSOToken(ctx, mb.ID, 1)
	if err != nil {
		t.Fatalf("CreateMailboxSSOToken gagal: %v", err)
	}
	if webHost != "webmail.example.com" || !webEnabled || rawSSO == "" {
		t.Fatalf("output CreateMailboxSSOToken tidak sesuai: token=%q host=%q enabled=%v", rawSSO, webHost, webEnabled)
	}
	gotMB, gotDom, masterSecret, err := mgr.ConsumeMailboxSSOToken(ctx, rawSSO)
	if err != nil {
		t.Fatalf("ConsumeMailboxSSOToken gagal: %v", err)
	}
	if gotMB.ID != mb.ID || gotDom.ID != dom.ID || masterSecret == "" {
		t.Fatalf("hasil ConsumeMailboxSSOToken tidak valid")
	}
	if _, _, _, err := mgr.ConsumeMailboxSSOToken(ctx, rawSSO); !errors.Is(err, store.ErrWebmailSSOTokenInvalid) {
		t.Fatalf("replay token SSO seharusnya ditolak, didapat: %v", err)
	}

	// 5. Simpan sesi webmail lalu uji pencabutan saat ganti password via UpdateMailbox.
	sessToken := "wm-session-token-1"
	if err := st.CreateWebmailSession(ctx, sessToken, &store.WebmailSession{
		MailboxID:    mb.ID,
		Email:        mb.Email,
		IMAPUsername: mb.Email,
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
	}, "StrongPass!123"); err != nil {
		t.Fatalf("gagal membuat sesi webmail uji: %v", err)
	}
	if _, err := mgr.UpdateMailbox(ctx, mb.ID, "Alice Updated", 2048, true, "NewPass!4567"); err != nil {
		t.Fatalf("UpdateMailbox ganti password gagal: %v", err)
	}
	if _, _, err := st.GetWebmailSession(ctx, sessToken); !errors.Is(err, store.ErrWebmailSessionNotFound) {
		t.Fatalf("sesi webmail seharusnya dicabut setelah ganti password, didapat: %v", err)
	}

	// Uji UpdateOwnMailboxProfile (password lama salah ditolak, benar diterima).
	if _, err := mgr.UpdateOwnMailboxProfile(ctx, mb.ID, "Alice Self", "<p>Salam</p>", "block", "SalahPass!1", "Another!9999"); err == nil {
		t.Fatal("UpdateOwnMailboxProfile seharusnya menolak password saat ini yang salah")
	}
	profMB, err := mgr.UpdateOwnMailboxProfile(ctx, mb.ID, "Alice Self", "<p>Salam</p>", "block", "NewPass!4567", "FinalPass!888")
	if err != nil {
		t.Fatalf("UpdateOwnMailboxProfile valid gagal: %v", err)
	}
	if profMB.DisplayName != "Alice Self" || profMB.ExternalImagesPolicy != "block" {
		t.Fatalf("profil mailbox tidak diperbarui sesuai harapan: %+v", profMB)
	}
	// Verifikasi kanonikalisasi enum external_images_policy ('never' -> 'block', 'always' -> 'allow', invalid -> ErrValidation).
	neverMB, err := mgr.UpdateOwnMailboxProfile(ctx, mb.ID, "Alice Self", "<p>Salam</p>", "never", "", "")
	if err != nil || neverMB.ExternalImagesPolicy != "block" {
		t.Fatalf("nilai 'never' seharusnya dikanonikalisasi menjadi 'block', didapat: %+v err=%v", neverMB, err)
	}
	alwaysMB, err := mgr.UpdateOwnMailboxProfile(ctx, mb.ID, "Alice Self", "<p>Salam</p>", "always", "", "")
	if err != nil || alwaysMB.ExternalImagesPolicy != "allow" {
		t.Fatalf("nilai 'always' seharusnya dikanonikalisasi menjadi 'allow', didapat: %+v err=%v", alwaysMB, err)
	}
	if _, err := mgr.UpdateOwnMailboxProfile(ctx, mb.ID, "Alice Self", "<p>Salam</p>", "invalid", "", ""); !errors.Is(err, ErrValidation) {
		t.Fatalf("nilai 'invalid' seharusnya ditolak dengan ErrValidation, didapat: %v", err)
	}
	if _, _, err := mgr.AuthenticateMailbox(ctx, "alice@example.com", "FinalPass!888"); err != nil {
		t.Fatalf("login dengan password baru gagal: %v", err)
	}

	// Uji mailbox nonaktif ditolak login.
	if _, err := mgr.UpdateMailbox(ctx, mb.ID, "Alice Self", 2048, false, ""); err != nil {
		t.Fatalf("gagal menonaktifkan mailbox: %v", err)
	}
	if _, _, err := mgr.AuthenticateMailbox(ctx, "alice@example.com", "FinalPass!888"); err == nil {
		t.Fatal("AuthenticateMailbox seharusnya menolak mailbox nonaktif")
	}

	// Aktifkan kembali mailbox lalu nonaktifkan domain untuk menguji penolakan domain nonaktif.
	if _, err := mgr.UpdateMailbox(ctx, mb.ID, "Alice Self", 2048, true, ""); err != nil {
		t.Fatalf("gagal mengaktifkan kembali mailbox: %v", err)
	}
	domDisabled, err := st.GetMailDomain(ctx, dom.ID)
	if err != nil {
		t.Fatalf("gagal membaca domain: %v", err)
	}
	domDisabled.Active = false
	if err := st.UpdateMailDomainPolicy(ctx, domDisabled); err != nil {
		t.Fatalf("gagal menonaktifkan domain: %v", err)
	}
	if _, _, err := mgr.AuthenticateMailbox(ctx, "alice@example.com", "FinalPass!888"); err == nil {
		t.Fatal("AuthenticateMailbox seharusnya menolak domain nonaktif")
	}

	// Aktifkan kembali domain dan uji rotasi DKIM pada bulan yang sama (fp202612b).
	domDisabled.Active = true
	if err := st.UpdateMailDomainPolicy(ctx, domDisabled); err != nil {
		t.Fatalf("gagal mengaktifkan kembali domain: %v", err)
	}
	rotatedDom, dkimSpec, err := mgr.RotateDKIM(ctx, dom.ID)
	if err != nil {
		t.Fatalf("RotateDKIM gagal: %v", err)
	}
	if rotatedDom.DKIMSelector != "fp202612b" || !strings.HasPrefix(dkimSpec.FQDN, "fp202612b._domainkey.example.com") {
		t.Fatalf("selector hasil rotasi tidak sesuai: %s spec=%+v", rotatedDom.DKIMSelector, dkimSpec)
	}
	if selMap := mustReadString(t, filepath.Join(paths.MailConfigDir, "dkim_selectors.map")); !strings.Contains(selMap, "example.com fp202612b") {
		t.Fatalf("dkim_selectors.map tidak diperbarui setelah rotasi: %q", selMap)
	}

	// 6. Hapus domain beserta Maildir dan pastikan berkas DKIM + vhost + Maildir ikut terhapus.
	oldKeyPath := filepath.FromSlash(dom.DKIMKeyPath)
	newKeyPath := filepath.FromSlash(rotatedDom.DKIMKeyPath)
	if err := mgr.DeleteDomain(ctx, dom.ID, true); err != nil {
		t.Fatalf("DeleteDomain gagal: %v", err)
	}
	for _, p := range []string{
		oldKeyPath,
		newKeyPath,
		filepath.Join(paths.NginxAvailDir, "fikpanel-webmail-example.com.conf"),
		filepath.Join(paths.NginxEnabDir, "fikpanel-webmail-example.com.conf"),
		filepath.Join(paths.VmailRoot, "example.com"),
	} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("berkas/direktori %s seharusnya sudah dihapus, err=%v", p, err)
		}
	}
}

func TestSyncDomainToCloudflarePreservesUnrelatedTXT(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	paths := newTempOSPaths(t)

	fakeCF := &fakeCFClient{
		zones: []cloudflare.Zone{
			{ID: "zone-123", Name: "example.com"},
		},
		records: map[string][]cloudflare.DNSRecord{
			"zone-123": {
				{ID: "rec-google", Type: "TXT", Name: "example.com", Content: "google-site-verification=KEEP_ME"},
				{ID: "rec-spf", Type: "TXT", Name: "example.com", Content: "v=spf1 mx -all"},
				{ID: "rec-amail", Type: "A", Name: "mail.example.com", Content: "198.51.100.1", Proxied: true},
			},
		},
	}

	mgr := NewManager(Config{
		Store:    st,
		Paths:    paths,
		Runner:   &threadSafeMockRunner{},
		ServerIP: "203.0.113.10",
		CFClientFactory: func(context.Context) (CloudflareDNSClient, error) {
			return fakeCF, nil
		},
	})

	dom, _, err := mgr.CreateDomain(ctx, "example.com", "", "", true)
	if err != nil {
		t.Fatalf("CreateDomain gagal: %v", err)
	}

	res, err := mgr.SyncDomainToCloudflare(ctx, dom.ID)
	if err != nil {
		t.Fatalf("SyncDomainToCloudflare gagal: %v", err)
	}
	if res.Created != 4 || res.Updated != 2 {
		t.Fatalf("jumlah created/updated tidak sesuai: %+v", res)
	}

	// Pastikan record google-site-verification tidak disentuh atau tertimpa.
	foundGoogle := false
	foundAMail := false
	foundAWebmail := false
	for _, r := range fakeCF.records["zone-123"] {
		if r.ID == "rec-google" && r.Content == "google-site-verification=KEEP_ME" {
			foundGoogle = true
		}
		if r.Type == "A" && r.Name == "mail.example.com" {
			foundAMail = true
			if r.Proxied || r.Content != "203.0.113.10" {
				t.Fatalf("record A mail tidak sesuai: %+v", r)
			}
		}
		if r.Type == "A" && r.Name == "webmail.example.com" {
			foundAWebmail = true
			if r.Proxied || r.Content != "203.0.113.10" {
				t.Fatalf("record A webmail tidak sesuai: %+v", r)
			}
		}
	}
	if !foundGoogle {
		t.Fatal("record TXT google-site-verification ikut hilang/tertimpa")
	}
	if !foundAMail || !foundAWebmail {
		t.Fatalf("record A mail/webmail tidak ditemukan: mail=%v webmail=%v", foundAMail, foundAWebmail)
	}
	for _, s := range fakeCF.saved {
		if s.ID == "rec-google" {
			t.Fatal("SaveDNSRecord tidak boleh memodifikasi record TXT non-SPF")
		}
	}

	// Sinkronisasi ulang harus idempoten (semua unchanged).
	res2, err := mgr.SyncDomainToCloudflare(ctx, dom.ID)
	if err != nil {
		t.Fatalf("sinkronisasi ulang gagal: %v", err)
	}
	if res2.Created != 0 || res2.Updated != 0 {
		t.Fatalf("sinkronisasi ulang seharusnya tanpa perubahan: %+v", res2)
	}
}

func TestQueueAndMailLogs(t *testing.T) {
	ctx := context.Background()
	jsonLines := `{"queue_name":"deferred","queue_id":"ABC1234567","arrival_time":1766102400,"message_size":4096,"sender":"noreply@example.com","recipients":[{"address":"user1@dest.example","delay_reason":"Connection timed out"},{"address":"user2@dest.example","delay_reason":"Connection timed out"}]}
{"queue_name":"active","queue_id":"DEF9876543","arrival_time":1766102500,"message_size":1024,"sender":"alice@example.com","recipients":[{"address":"bob@dest.example"}]}`

	runner := &threadSafeMockRunner{
		fn: func(name string, args ...string) ([]byte, error) {
			switch {
			case name == "postqueue" && len(args) == 1 && args[0] == "-j":
				return []byte(jsonLines), nil
			case name == "journalctl":
				return nil, errors.New("journalctl tidak tersedia")
			default:
				return nil, nil
			}
		},
	}

	items, err := ListQueue(ctx, runner)
	if err != nil {
		t.Fatalf("ListQueue gagal: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("jumlah antrean seharusnya 2, didapat: %d", len(items))
	}
	if items[0].QueueID != "ABC1234567" || items[0].QueueName != "deferred" || items[0].DelayReason != "Connection timed out" || len(items[0].Recipients) != 2 {
		t.Fatalf("hasil parse item antrean pertama tidak sesuai: %+v", items[0])
	}

	// Baris warning stderr Postfix yang bercampur pada CombinedOutput wajib dilewati tanpa merusak parsing JSON.
	warnRunner := &threadSafeMockRunner{
		fn: func(name string, args ...string) ([]byte, error) {
			if name == "postqueue" && len(args) == 1 && args[0] == "-j" {
				return []byte("postqueue: warning: /etc/postfix/main.cf, line 42: overriding earlier entry: myhostname=armbian\n" + jsonLines), nil
			}
			return nil, nil
		},
	}
	warnItems, err := ListQueue(ctx, warnRunner)
	if err != nil || len(warnItems) != 2 {
		t.Fatalf("ListQueue dengan warning stderr Postfix gagal: len=%d err=%v", len(warnItems), err)
	}

	// Tolak injeksi shell pada queueID tanpa memanggil runner sama sekali.
	callsBefore := len(runner.getCalls())
	if err := DeleteQueueItem(ctx, runner, "; rm -rf /"); err == nil {
		t.Fatal("DeleteQueueItem seharusnya menolak queueID berbahaya")
	}
	if len(runner.getCalls()) != callsBefore {
		t.Fatal("runner tidak boleh dipanggil bila validasi queueID gagal")
	}

	if err := DeleteQueueItem(ctx, runner, "ABC1234567"); err != nil {
		t.Fatalf("DeleteQueueItem valid gagal: %v", err)
	}
	if err := FlushQueue(ctx, runner); err != nil {
		t.Fatalf("FlushQueue gagal: %v", err)
	}
	if err := DeleteAllQueue(ctx, runner); err != nil {
		t.Fatalf("DeleteAllQueue gagal: %v", err)
	}

	// Uji fallback tail berkas log ketika journalctl gagal dan clamp jumlah baris.
	logFile := filepath.Join(t.TempDir(), "mail.log")
	var logLines []string
	for i := 1; i <= 30; i++ {
		logLines = append(logLines, "line-"+strings.Repeat("x", 4)+"-"+time.Unix(int64(i), 0).UTC().Format("15:04:05"))
	}
	if err := os.WriteFile(logFile, []byte(strings.Join(logLines, "\n")+"\n"), 0640); err != nil {
		t.Fatalf("gagal menulis log uji: %v", err)
	}

	gotLogs, err := readMailLogsWithPath(ctx, runner, 5, logFile)
	if err != nil {
		t.Fatalf("readMailLogsWithPath gagal: %v", err)
	}
	if len(gotLogs) != 20 {
		t.Fatalf("clamp minimum baris seharusnya 20, didapat: %d", len(gotLogs))
	}
	if gotLogs[0] != logLines[10] || gotLogs[19] != logLines[29] {
		t.Fatalf("urutan tail baris log tidak sesuai: awal=%q akhir=%q", gotLogs[0], gotLogs[19])
	}

	// Verifikasi batas clamp atas 500 diteruskan ke journalctl.
	_, _ = readMailLogsWithPath(ctx, runner, 999, "")
	allCalls := runner.getCalls()
	lastCall := allCalls[len(allCalls)-1]
	wantJournal := recordedCmd{name: "journalctl", args: []string{"-u", "postfix", "-u", "postfix@-", "-u", "dovecot", "-u", "rspamd", "-n", "500", "--no-pager"}}
	if !reflect.DeepEqual(lastCall, wantJournal) {
		t.Fatalf("argumen journalctl clamp 500 tidak sesuai: got=%+v want=%+v", lastCall, wantJournal)
	}
}

func TestImportDMARCBytesDeduplication(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	paths := newTempOSPaths(t)
	now := time.Date(2025, 12, 19, 12, 0, 0, 0, time.UTC)

	mgr := NewManager(Config{
		Store:    st,
		Paths:    paths,
		Runner:   &threadSafeMockRunner{},
		ServerIP: "203.0.113.10",
		Now:      func() time.Time { return now },
	})
	dom, _, err := mgr.CreateDomain(ctx, "example.com", "", "", false)
	if err != nil {
		t.Fatalf("CreateDomain gagal: %v", err)
	}

	xmlData := []byte(`<?xml version="1.0" encoding="UTF-8" ?>
<feedback>
  <report_metadata>
    <org_name>google.com</org_name>
    <email>noreply-dmarc-support@google.com</email>
    <report_id>rep-001</report_id>
    <date_range>
      <begin>1766016000</begin>
      <end>1766102400</end>
    </date_range>
  </report_metadata>
  <policy_published>
    <domain>example.com</domain>
    <p>none</p>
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
    <identifiers><header_from>example.com</header_from></identifiers>
    <auth_results>
      <dkim><domain>example.com</domain></dkim>
      <spf><domain>example.com</domain></spf>
    </auth_results>
  </record>
</feedback>`)

	imp1, skip1, err := mgr.ImportDMARCBytes(ctx, dom.ID, "google!example.com!1.xml", xmlData)
	if err != nil {
		t.Fatalf("impor pertama DMARC gagal: %v", err)
	}
	if imp1 != 1 || skip1 != 0 {
		t.Fatalf("hasil impor pertama tidak sesuai: imported=%d skipped=%d", imp1, skip1)
	}

	imp2, skip2, err := mgr.ImportDMARCBytes(ctx, dom.ID, "google!example.com!1.xml", xmlData)
	if err != nil {
		t.Fatalf("impor kedua DMARC gagal: %v", err)
	}
	if imp2 != 0 || skip2 != 1 {
		t.Fatalf("deduplikasi impor DMARC gagal: imported=%d skipped=%d", imp2, skip2)
	}

	summary, reports, err := mgr.GetDMARCAnalytics(ctx, dom.ID, 30)
	if err != nil {
		t.Fatalf("GetDMARCAnalytics gagal: %v", err)
	}
	if summary.ReportCount != 1 || summary.TotalMessages != 5 || summary.PassCount != 5 || len(reports) != 1 {
		t.Fatalf("ringkasan analitik DMARC tidak sesuai: %+v len=%d", summary, len(reports))
	}
}

func TestStartInstallSSEAndDetectStatus(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	paths := newTempOSPaths(t)

	aptLockCalled := false
	runner := &threadSafeMockRunner{
		fn: func(name string, args ...string) ([]byte, error) {
			if name == "getent" {
				return nil, errors.New("not found")
			}
			if name == "systemctl" && len(args) == 2 && args[0] == "is-active" {
				return []byte("active\n"), nil
			}
			return []byte("ok"), nil
		},
	}

	mgr := NewManager(Config{
		Store:    st,
		Paths:    paths,
		Runner:   runner,
		ServerIP: "203.0.113.10",
		Port25Probe: func(context.Context) (bool, string) {
			return true, "terbuka"
		},
		AptLock: func(_ context.Context, fn func() error) error {
			aptLockCalled = true
			return fn()
		},
	})

	taskID, err := mgr.StartInstall(ctx)
	if err != nil {
		t.Fatalf("StartInstall gagal: %v", err)
	}

	snap, ch, unsub, err := mgr.SubscribeInstallTask(taskID)
	if err != nil {
		t.Fatalf("SubscribeInstallTask gagal: %v", err)
	}
	defer unsub()

	events := make([]InstallEvent, 0, 16)
	doneStatus := ""
	if snap.Status != "running" {
		doneStatus = snap.Status
	} else {
		timeout := time.After(10 * time.Second)
		for doneStatus == "" {
			select {
			case evt, ok := <-ch:
				if !ok {
					t.Fatal("channel SSE tertutup sebelum event done diterima")
				}
				events = append(events, evt)
				if evt.Type == "done" {
					doneStatus = evt.Status
				}
			case <-timeout:
				t.Fatal("waktu tunggu instalasi SSE habis")
			}
		}
	}

	if doneStatus != "success" {
		t.Fatalf("status instalasi seharusnya success, didapat: %s events=%+v", doneStatus, events)
	}
	if !aptLockCalled {
		t.Fatal("callback AptLock seharusnya dipanggil saat menjalankan apt-get")
	}
	if len(snap.Logs)+len(events) == 0 {
		t.Fatal("log SSE instalasi tidak boleh kosong")
	}

	// Verifikasi seluruh berkas konfigurasi tertulis dengan benar.
	for _, p := range []string{
		filepath.Join(paths.PostfixDir, "fikpanel-mail.cf"),
		filepath.Join(paths.PostfixDir, "main.cf"),
		filepath.Join(paths.PostfixDir, "master.cf"),
		filepath.Join(paths.DovecotConfDir, "99-fikpanel.conf"),
		filepath.Join(paths.RspamdLocalDir, "dkim_signing.conf"),
		filepath.Join(paths.RspamdLocalDir, "dmarc.conf"),
		filepath.Join(paths.RspamdLocalDir, "ratelimit.conf"),
		filepath.Join(paths.Fail2banDir, "fikpanel-mail.conf"),
		filepath.Join(paths.MailConfigDir, "master-users"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("berkas konfigurasi hasil instalasi tidak ditemukan: %s (%v)", p, err)
		}
	}

	// Verifikasi subscriber setelah selesai dapat me-replay riwayat log.
	afterSnap, afterCh, afterUnsub, err := mgr.SubscribeInstallTask(taskID)
	defer afterUnsub()
	if err != nil || afterSnap.Status != "success" || len(afterSnap.Logs) == 0 {
		t.Fatalf("replay log setelah selesai tidak sesuai: status=%s logs=%d err=%v", afterSnap.Status, len(afterSnap.Logs), err)
	}
	if _, open := <-afterCh; open {
		t.Fatal("channel subscriber untuk tugas yang sudah selesai harus langsung tertutup")
	}

	// Tambahkan satu situs dan satu mail domain untuk memastikan AvailableSiteDomains hanya menampilkan situs yang belum dikonfigurasi.
	if _, err := st.CreateSite(ctx, &store.Site{Domain: "site-free.example", Kind: "static", SSLMode: "none"}); err != nil {
		t.Fatalf("gagal membuat situs uji 1: %v", err)
	}
	if _, err := st.CreateSite(ctx, &store.Site{Domain: "site-used.example", Kind: "static", SSLMode: "none"}); err != nil {
		t.Fatalf("gagal membuat situs uji 2: %v", err)
	}
	if _, _, err := mgr.CreateDomain(ctx, "site-used.example", "", "", false); err != nil {
		t.Fatalf("gagal membuat mail domain uji: %v", err)
	}
	if err := mgr.SaveRelayConfig(ctx, &store.MailRelayConfig{Host: "smtp.relay.example", Port: 587, Username: "apikey", UseTLS: true}, "supersecret"); err != nil {
		t.Fatalf("SaveRelayConfig gagal: %v", err)
	}

	status := mgr.DetectStackStatus(ctx, true)
	if !status.Installed || !status.Ready || status.Port25Open == nil || !*status.Port25Open {
		t.Fatalf("status stack tidak sesuai: %+v", status)
	}
	if !status.RelayConfigured || status.RelayHost != "smtp.relay.example" || !status.RelayHasPassword || !status.RelayUseTLS {
		t.Fatalf("status relay tidak sesuai: %+v", status)
	}
	// Pastikan RelayUseTLS mencerminkan nilai tersimpan saat relay aktif dan kembali default true saat relay dihapus.
	if err := mgr.SaveRelayConfig(ctx, &store.MailRelayConfig{Host: "smtp.relay.example", Port: 25, UseTLS: false}, ""); err != nil {
		t.Fatalf("SaveRelayConfig UseTLS=false gagal: %v", err)
	}
	if stNoTLS := mgr.DetectStackStatus(ctx, false); !stNoTLS.RelayConfigured || stNoTLS.RelayUseTLS {
		t.Fatalf("RelayUseTLS seharusnya false saat relay dikonfigurasi tanpa TLS: %+v", stNoTLS)
	}
	if err := mgr.SaveRelayConfig(ctx, &store.MailRelayConfig{Host: "", Port: 587, UseTLS: false}, ""); err != nil {
		t.Fatalf("SaveRelayConfig hapus relay gagal: %v", err)
	}
	if stCleared := mgr.DetectStackStatus(ctx, false); stCleared.RelayConfigured || !stCleared.RelayUseTLS {
		t.Fatalf("RelayUseTLS seharusnya default true saat relay kosong: %+v", stCleared)
	}
	if !reflect.DeepEqual(status.AvailableSiteDomains, []string{"site-free.example"}) {
		t.Fatalf("AvailableSiteDomains tidak sesuai: %+v", status.AvailableSiteDomains)
	}

	// Uji IssueDomainTLS memakai sertifikat yang sudah tersedia (>14 hari).
	domUsed, err := st.GetMailDomainByName(ctx, "site-used.example")
	if err != nil {
		t.Fatalf("gagal membaca domain uji: %v", err)
	}
	expectedExpiry := time.Now().UTC().Add(60 * 24 * time.Hour).Truncate(time.Second)
	writeSelfSignedCert(t, paths.LetsEncryptDir, "mail.site-used.example", expectedExpiry)

	gotExpiry, err := mgr.IssueDomainTLS(ctx, domUsed.ID)
	if err != nil {
		t.Fatalf("IssueDomainTLS dengan cert yang ada gagal: %v", err)
	}
	if !gotExpiry.Equal(expectedExpiry) {
		t.Fatalf("waktu kedaluwarsa sertifikat tidak cocok: got=%v want=%v", gotExpiry, expectedExpiry)
	}
}

func TestWebmailACMEChallengeAndSANCertFallback(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	paths := newTempOSPaths(t)

	// Verifikasi blok ACME muncul sebelum catch-all 404 pada HTTP-only.
	httpConf, err := RenderWebmailNginxVhost("webmail.example.com", 1405, "", "")
	if err != nil {
		t.Fatalf("RenderWebmailNginxVhost HTTP gagal: %v", err)
	}
	acmeBlock := "location ^~ /.well-known/acme-challenge/ {\n        root /var/www/html;\n        allow all;\n    }"
	acmeIdxHTTP := strings.Index(httpConf, acmeBlock)
	catchAllIdx := strings.Index(httpConf, "location / {\n        return 404;\n    }")
	if acmeIdxHTTP < 0 || catchAllIdx < 0 || acmeIdxHTTP > catchAllIdx {
		t.Fatalf("blok ACME HTTP-only tidak berada sebelum catch-all 404:\n%s", httpConf)
	}

	// Verifikasi blok ACME muncul sebelum redirect HTTPS pada server blok port 80.
	httpsConf, err := RenderWebmailNginxVhost("webmail.example.com", 1405, "/etc/letsencrypt/live/mail.example.com/fullchain.pem", "/etc/letsencrypt/live/mail.example.com/privkey.pem")
	if err != nil {
		t.Fatalf("RenderWebmailNginxVhost HTTPS gagal: %v", err)
	}
	acmeIdxHTTPS := strings.Index(httpsConf, acmeBlock)
	redirIdx := strings.Index(httpsConf, "return 301 https://$host$request_uri;")
	if acmeIdxHTTPS < 0 || redirIdx < 0 || acmeIdxHTTPS > redirIdx {
		t.Fatalf("blok ACME HTTPS tidak berada sebelum redirect 301:\n%s", httpsConf)
	}

	// Hanya tulis sertifikat SAN di direktori mail.example.com (bukan webmail.example.com).
	certDir := filepath.Join(paths.LetsEncryptDir, "mail.example.com")
	writeSelfSignedCert(t, paths.LetsEncryptDir, "mail.example.com", time.Now().UTC().Add(60*24*time.Hour))

	runner := &threadSafeMockRunner{}
	availPath, err := WriteWebmailNginxVhost(ctx, paths, runner, "example.com", "mail.example.com", "webmail.example.com", 1405)
	if err != nil {
		t.Fatalf("WriteWebmailNginxVhost fallback SAN gagal: %v", err)
	}
	written := mustReadString(t, availPath)
	if !strings.Contains(written, filepath.ToSlash(filepath.Join(certDir, "fullchain.pem"))) ||
		!strings.Contains(written, filepath.ToSlash(filepath.Join(certDir, "privkey.pem"))) {
		t.Fatalf("WriteWebmailNginxVhost tidak memakai sertifikat SAN mail.example.com:\n%s", written)
	}

	// Pastikan IssueDomainTLS meneruskan --cert-name <mailHost> ke certbot.
	mgr := NewManager(Config{
		Store:    st,
		Paths:    paths,
		Runner:   runner,
		ServerIP: "203.0.113.10",
	})
	dom, _, err := mgr.CreateDomain(ctx, "nocert.example", "", "", true)
	if err != nil {
		t.Fatalf("CreateDomain gagal: %v", err)
	}
	if _, err := mgr.IssueDomainTLS(ctx, dom.ID); err != nil {
		t.Fatalf("IssueDomainTLS certbot mock gagal: %v", err)
	}
	foundCertName := false
	for _, call := range runner.getCalls() {
		if call.name != "certbot" {
			continue
		}
		for i := 0; i < len(call.args)-1; i++ {
			if call.args[i] == "--cert-name" && call.args[i+1] == "mail.nocert.example" {
				foundCertName = true
			}
		}
	}
	if !foundCertName {
		t.Fatalf("IssueDomainTLS tidak meneruskan --cert-name mail.nocert.example ke certbot: %+v", runner.getCalls())
	}
}

func TestSaveRelayConfigUpdatesDropInBeforePostfixReload(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	paths := newTempOSPaths(t)

	dropInPath := filepath.Join(paths.PostfixDir, "fikpanel-mail.cf")
	mainCFPath := filepath.Join(paths.PostfixDir, "main.cf")
	if err := WriteFileAtomic(dropInPath, []byte("# lama\n"), 0644); err != nil {
		t.Fatalf("gagal menyiapkan drop-in awal: %v", err)
	}

	var dropInAtReload string
	var mainCFAtReload string
	runner := &threadSafeMockRunner{
		fn: func(name string, args ...string) ([]byte, error) {
			if name == "systemctl" && len(args) == 2 && args[0] == "reload" && args[1] == "postfix" {
				if data, err := os.ReadFile(dropInPath); err == nil {
					dropInAtReload = string(data)
				}
				if data, err := os.ReadFile(mainCFPath); err == nil {
					mainCFAtReload = string(data)
				}
			}
			return nil, nil
		},
	}

	mgr := NewManager(Config{
		Store:    st,
		Paths:    paths,
		Runner:   runner,
		ServerIP: "203.0.113.10",
	})

	err := mgr.SaveRelayConfig(ctx, &store.MailRelayConfig{
		Host:     "smtp.newrelay.example",
		Port:     587,
		Username: "apikey",
		UseTLS:   true,
	}, "relay-secret-123")
	if err != nil {
		t.Fatalf("SaveRelayConfig gagal: %v", err)
	}

	wantRelayLine := "relayhost = [smtp.newrelay.example]:587"
	if !strings.Contains(dropInAtReload, wantRelayLine) {
		t.Fatalf("fikpanel-mail.cf belum memuat relayhost baru saat postfix di-reload:\n%s", dropInAtReload)
	}
	if !strings.Contains(mainCFAtReload, wantRelayLine) {
		t.Fatalf("main.cf belum memuat relayhost baru saat postfix di-reload:\n%s", mainCFAtReload)
	}
}

func TestDeleteDomainDKIMPrefixIsolation(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	paths := newTempOSPaths(t)

	mgr := NewManager(Config{
		Store:    st,
		Paths:    paths,
		Runner:   &threadSafeMockRunner{},
		ServerIP: "203.0.113.10",
		Now:      func() time.Time { return time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC) },
	})

	dom, _, err := mgr.CreateDomain(ctx, "example.com", "", "", false)
	if err != nil {
		t.Fatalf("CreateDomain example.com gagal: %v", err)
	}
	otherKey := filepath.Join(paths.RspamdDKIMDir, "example.com.au.fp202612.key")
	if err := WriteDKIMPrivateKey(otherKey, []byte("OTHER-DOMAIN-KEY")); err != nil {
		t.Fatalf("gagal menulis kunci domain lain: %v", err)
	}
	ownKey := filepath.FromSlash(dom.DKIMKeyPath)

	if err := mgr.DeleteDomain(ctx, dom.ID, false); err != nil {
		t.Fatalf("DeleteDomain example.com gagal: %v", err)
	}
	if _, err := os.Lstat(ownKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("kunci milik example.com seharusnya terhapus, err=%v", err)
	}
	if got := mustReadString(t, otherKey); got != "OTHER-DOMAIN-KEY" {
		t.Fatalf("kunci milik example.com.au tidak boleh berubah atau terhapus, didapat: %q", got)
	}
}

func TestCreateDomainDuplicateAndConcurrentPreservesKey(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	paths := newTempOSPaths(t)

	mgr := NewManager(Config{
		Store:    st,
		Paths:    paths,
		Runner:   &threadSafeMockRunner{},
		ServerIP: "203.0.113.10",
		Now:      func() time.Time { return time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC) },
	})

	const workers = 4
	type createRes struct {
		dom *store.MailDomain
		err error
	}
	results := make([]createRes, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			dom, _, err := mgr.CreateDomain(ctx, "race.example", "", "", false)
			results[idx] = createRes{dom: dom, err: err}
		}(i)
	}
	close(start)
	wg.Wait()

	var winner *store.MailDomain
	successCount := 0
	for _, res := range results {
		if res.err == nil {
			successCount++
			winner = res.dom
		}
	}
	if successCount != 1 || winner == nil {
		t.Fatalf("tepat satu CreateDomain harus menang, didapat: %d", successCount)
	}

	keyPath := filepath.FromSlash(winner.DKIMKeyPath)
	originalKey := mustReadString(t, keyPath)

	// Panggilan duplikat berikutnya tidak boleh menghapus atau menimpa kunci milik pemenang.
	if _, _, err := mgr.CreateDomain(ctx, "race.example", "", "", false); !errors.Is(err, store.ErrMailDomainExists) {
		t.Fatalf("CreateDomain duplikat seharusnya mengembalikan ErrMailDomainExists, didapat: %v", err)
	}
	if afterKey := mustReadString(t, keyPath); afterKey != originalKey {
		t.Fatal("kunci privat DKIM domain pemenang berubah atau terhapus setelah CreateDomain duplikat")
	}
}

func TestManagerCloudflareTunnelSyncAndPublicIPFunc(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	paths := newTempOSPaths(t)

	// 1. Pastikan PublicIPFunc diprioritaskan di atas antarmuka LAN privat
	mgrPub := NewManager(Config{
		Store:        st,
		Paths:        paths,
		Runner:       &threadSafeMockRunner{},
		PublicIPFunc: func(context.Context) string { return "198.51.100.77" },
	})
	if got := mgrPub.resolveServerIP(ctx); got != "198.51.100.77" {
		t.Fatalf("resolveServerIP harus memakai PublicIPFunc, didapat: %q", got)
	}

	// 2. Skenario Cloudflare Tunnel di server NAT/Armbian (IP privat 192.168.1.50 + CNAME *.cfargotunnel.com)
	cfFake := &fakeCFClient{
		zones: []cloudflare.Zone{
			{ID: "zone-tunnel", Name: "tunnel.example"},
		},
		records: map[string][]cloudflare.DNSRecord{
			"zone-tunnel": {
				{ID: "rec-apex", Type: "CNAME", Name: "tunnel.example", Content: "abc123.cfargotunnel.com", Proxied: true},
			},
		},
	}

	mgrTunnel := NewManager(Config{
		Store:     st,
		Paths:     paths,
		Runner:    &threadSafeMockRunner{},
		ServerIP:  "192.168.1.50",
		PanelPort: 1405,
		CFClientFactory: func(context.Context) (CloudflareDNSClient, error) {
			return cfFake, nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC) },
	})

	dom, _, err := mgrTunnel.CreateDomain(ctx, "tunnel.example", "", "", true)
	if err != nil {
		t.Fatalf("CreateDomain gagal: %v", err)
	}

	res, err := mgrTunnel.SyncDomainToCloudflare(ctx, dom.ID)
	if err != nil {
		t.Fatalf("SyncDomainToCloudflare mode Tunnel gagal: %v", err)
	}
	if res.TunnelTarget != "abc123.cfargotunnel.com" {
		t.Fatalf("TunnelTarget salah: %q", res.TunnelTarget)
	}

	var foundWebmailCNAME, foundPrivateA, foundQuotedDKIM bool
	for _, saved := range cfFake.saved {
		if saved.Name == "webmail.tunnel.example" && saved.Type == "CNAME" && saved.Content == "abc123.cfargotunnel.com" && saved.Proxied {
			foundWebmailCNAME = true
		}
		if saved.Type == "A" && saved.Content == "192.168.1.50" {
			foundPrivateA = true
		}
		if saved.Type == "TXT" && strings.Contains(saved.Name, "._domainkey.") && strings.HasPrefix(saved.Content, `"`) && strings.Contains(saved.Content, `" "`) {
			foundQuotedDKIM = true
		}
	}
	if !foundWebmailCNAME {
		t.Fatalf("CNAME webmail.tunnel.example -> abc123.cfargotunnel.com (Proxied) wajib dibuat, saved=%+v", cfFake.saved)
	}
	if foundPrivateA {
		t.Fatalf("IP LAN privat 192.168.1.50 tidak boleh dipublikasikan sebagai record A ke Cloudflare")
	}
	if !foundQuotedDKIM {
		t.Fatalf("record TXT DKIM > 255 byte wajib di-quote per chunk 255 byte untuk Cloudflare API v4, saved=%+v", cfFake.saved)
	}
	if len(res.Warnings) < 2 {
		t.Fatalf("peringatan panduan Public Hostname Tunnel & NAT wajib disertakan, didapat: %+v", res.Warnings)
	}

	// Re-sync kedua dengan konten DKIM ber-kutip harus mendeteksi unchanged tanpa update ulang.
	res2, err := mgrTunnel.SyncDomainToCloudflare(ctx, dom.ID)
	if err != nil {
		t.Fatalf("SyncDomainToCloudflare kedua gagal: %v", err)
	}
	if res2.Created != 0 || res2.Updated != 0 {
		t.Fatalf("re-sync identik harus 0 created & 0 updated, didapat created=%d updated=%d", res2.Created, res2.Updated)
	}

	// 3. Tanpa Cloudflare Tunnel, IP privat 192.168.1.50 harus ditolak secara eksplisit
	cfNoTunnel := &fakeCFClient{
		zones:   []cloudflare.Zone{{ID: "zone-nat", Name: "natonly.example"}},
		records: map[string][]cloudflare.DNSRecord{"zone-nat": {}},
	}
	mgrNAT := NewManager(Config{
		Store:    st,
		Paths:    paths,
		Runner:   &threadSafeMockRunner{},
		ServerIP: "192.168.1.50",
		CFClientFactory: func(context.Context) (CloudflareDNSClient, error) {
			return cfNoTunnel, nil
		},
	})
	domNAT, _, err := mgrNAT.CreateDomain(ctx, "natonly.example", "", "", true)
	if err != nil {
		t.Fatalf("CreateDomain natonly gagal: %v", err)
	}
	if _, err := mgrNAT.SyncDomainToCloudflare(ctx, domNAT.ID); err == nil || !strings.Contains(err.Error(), "IP lokal/NAT") {
		t.Fatalf("SyncDomainToCloudflare tanpa IP publik & tanpa Tunnel wajib menolak IP privat, didapat: %v", err)
	}
}

func TestDiagnoseLocalIMAPAndDefaultMailTLS(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	paths := newTempOSPaths(t)

	// 1. EnsureDefaultMailTLS harus membangkitkan cert & key fallback yang valid dan idempoten.
	if err := EnsureDefaultMailTLS(paths); err != nil {
		t.Fatalf("EnsureDefaultMailTLS gagal: %v", err)
	}
	certPath := filepath.Join(paths.MailConfigDir, "mail-default.pem")
	keyPath := filepath.Join(paths.MailConfigDir, "mail-default.key")
	if notAfter, err := readCertNotAfter(certPath); err != nil || notAfter.Before(time.Now().AddDate(5, 0, 0)) {
		t.Fatalf("sertifikat TLS fallback tidak valid: notAfter=%v err=%v", notAfter, err)
	}
	if !isReadableFile(keyPath) {
		t.Fatal("berkas kunci privat TLS fallback tidak ditemukan")
	}

	// 2. Uji tiga status diagnostik Dovecot: belum terpasang, tidak aktif, dan aktif namun tidak merespons.
	cases := []struct {
		name      string
		systemctl string
		wantCode  string
	}{
		{name: "dovecot tidak terpasang", systemctl: "", wantCode: "imap_not_installed"},
		{name: "dovecot mati", systemctl: "inactive\n", wantCode: "imap_stopped"},
		{name: "dovecot aktif namun port gagal", systemctl: "active\n", wantCode: "imap_unavailable"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &threadSafeMockRunner{
				fn: func(name string, args ...string) ([]byte, error) {
					if name == "systemctl" && len(args) == 2 && args[0] == "is-active" && args[1] == "dovecot" {
						if tc.systemctl == "" {
							return []byte("unknown\n"), errors.New("exit status 4")
						}
						if tc.systemctl != "active\n" {
							return []byte(tc.systemctl), errors.New("exit status 3")
						}
						return []byte(tc.systemctl), nil
					}
					return nil, nil
				},
			}
			mgr := NewManager(Config{Store: st, Paths: paths, Runner: runner})
			code, msg := mgr.DiagnoseLocalIMAP(ctx)
			if code != tc.wantCode || strings.TrimSpace(msg) == "" {
				t.Fatalf("DiagnoseLocalIMAP(%s): dapat code=%q msg=%q, mau code=%q", tc.name, code, msg, tc.wantCode)
			}
		})
	}
}

func TestConfigureDovecotAppArmorAndParentDirPerms(t *testing.T) {
	base := t.TempDir()
	parentDir := filepath.Join(base, "fikpanel")
	mailDir := filepath.Join(parentDir, "mail")
	if err := os.MkdirAll(parentDir, 0750); err != nil {
		t.Fatalf("gagal membuat direktori induk uji: %v", err)
	}
	if err := ensureMailConfigDirTraversable(mailDir); err != nil {
		t.Fatalf("ensureMailConfigDirTraversable gagal: %v", err)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(parentDir); err != nil || fi.Mode().Perm()&0001 == 0 {
			t.Fatalf("direktori induk /etc/fikpanel wajib dapat dilintasi (world +x), didapat: %04o err=%v", fi.Mode().Perm(), err)
		}
		if fi, err := os.Stat(mailDir); err != nil || fi.Mode().Perm() != 0755 {
			t.Fatalf("direktori mail wajib 0755, didapat: %04o err=%v", fi.Mode().Perm(), err)
		}
	}

	apparmorDir := filepath.Join(base, "apparmor.d")
	localDir := filepath.Join(apparmorDir, "local")
	if err := os.MkdirAll(localDir, 0755); err != nil {
		t.Fatalf("gagal membuat direktori apparmor.d uji: %v", err)
	}
	for _, prof := range []string{"usr.lib.dovecot.auth", "usr.sbin.dovecot", "usr.lib.dovecot.imap", "usr.lib.dovecot.lmtp"} {
		if err := os.WriteFile(filepath.Join(apparmorDir, prof), []byte("# profile\n"), 0644); err != nil {
			t.Fatalf("gagal menulis profil apparmor uji %s: %v", prof, err)
		}
	}

	runner := &threadSafeMockRunner{}
	paths := OSPaths{
		MailConfigDir: mailDir,
		VmailRoot:     filepath.Join(base, "vmail"),
	}
	configureDovecotAppArmor(context.Background(), apparmorDir, paths, runner, nil)

	authLocal := mustReadString(t, filepath.Join(localDir, "usr.lib.dovecot.auth"))
	wantMailRule := filepath.ToSlash(mailDir) + "/** r,"
	if !strings.Contains(authLocal, wantMailRule) {
		t.Fatalf("override AppArmor auth kehilangan aturan %q:\n%s", wantMailRule, authLocal)
	}

	imapLocal := mustReadString(t, filepath.Join(localDir, "usr.lib.dovecot.imap"))
	wantVmailRule := filepath.ToSlash(paths.VmailRoot) + "/** rwk,"
	if !strings.Contains(imapLocal, wantVmailRule) {
		t.Fatalf("override AppArmor imap kehilangan aturan %q:\n%s", wantVmailRule, imapLocal)
	}

	if len(runner.getCalls()) != 4 {
		t.Fatalf("apparmor_parser -r seharusnya dipanggil untuk 4 profil Dovecot, didapat: %+v", runner.getCalls())
	}

	// Uji disableDovecotSystemPAM menonaktifkan !include auth-system.conf.ext secara idempoten.
	dovecotDir := filepath.Join(base, "dovecot-confd")
	if err := os.MkdirAll(dovecotDir, 0755); err != nil {
		t.Fatalf("gagal membuat direktori dovecot uji: %v", err)
	}
	authConf := filepath.Join(dovecotDir, "10-auth.conf")
	if err := os.WriteFile(authConf, []byte("# auth\n!include auth-system.conf.ext\n"), 0644); err != nil {
		t.Fatalf("gagal menulis 10-auth.conf uji: %v", err)
	}
	disableDovecotSystemPAM(dovecotDir)
	gotAuth := mustReadString(t, authConf)
	if !strings.Contains(gotAuth, "#!include auth-system.conf.ext") {
		t.Fatalf("disableDovecotSystemPAM harus mengomentari !include auth-system.conf.ext:\n%s", gotAuth)
	}
}
