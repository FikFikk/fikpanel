package mailserver

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"fikpanel/internal/store"
)

type recordedCmd struct {
	name string
	args []string
}

type mockCommandRunner struct {
	calls []recordedCmd
	fn    func(name string, args ...string) ([]byte, error)
}

func (m *mockCommandRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	copied := append([]string(nil), args...)
	m.calls = append(m.calls, recordedCmd{name: name, args: copied})
	if m.fn != nil {
		return m.fn(name, args...)
	}
	return nil, nil
}

func newTempOSPaths(t *testing.T) OSPaths {
	t.Helper()
	base := t.TempDir()
	return OSPaths{
		MailConfigDir:  filepath.Join(base, "mail"),
		VmailRoot:      filepath.Join(base, "vmail"),
		PostfixDir:     filepath.Join(base, "postfix"),
		DovecotConfDir: filepath.Join(base, "dovecot"),
		RspamdLocalDir: filepath.Join(base, "rspamd"),
		RspamdDKIMDir:  filepath.Join(base, "rspamd-dkim"),
		Fail2banDir:    filepath.Join(base, "fail2ban"),
		NginxAvailDir:  filepath.Join(base, "nginx", "sites-available"),
		NginxEnabDir:   filepath.Join(base, "nginx", "sites-enabled"),
		LetsEncryptDir: filepath.Join(base, "letsencrypt", "live"),
	}
}

func writeDummyCertPair(t *testing.T, letsEncryptDir, host string) (certPath, keyPath string) {
	t.Helper()
	dir := filepath.Join(letsEncryptDir, host)
	if err := os.MkdirAll(dir, 0750); err != nil {
		t.Fatalf("gagal membuat direktori sertifikat uji: %v", err)
	}
	certPath = filepath.Join(dir, "fullchain.pem")
	keyPath = filepath.Join(dir, "privkey.pem")
	if err := os.WriteFile(certPath, []byte("CERT"), 0644); err != nil {
		t.Fatalf("gagal menulis cert uji: %v", err)
	}
	if err := os.WriteFile(keyPath, []byte("KEY"), 0600); err != nil {
		t.Fatalf("gagal menulis key uji: %v", err)
	}
	return certPath, keyPath
}

func mustReadString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("gagal membaca berkas %s: %v", path, err)
	}
	return string(data)
}

func TestDefaultOSPaths(t *testing.T) {
	p := DefaultOSPaths()
	if p.MailConfigDir != "/etc/fikpanel/mail" ||
		p.VmailRoot != "/var/vmail" ||
		p.PostfixDir != "/etc/postfix" ||
		p.DovecotConfDir != "/etc/dovecot/conf.d" ||
		p.RspamdLocalDir != "/etc/rspamd/local.d" ||
		p.RspamdDKIMDir != "/var/lib/rspamd/dkim" ||
		p.Fail2banDir != "/etc/fail2ban/jail.d" ||
		p.NginxAvailDir != "/etc/nginx/sites-available" ||
		p.NginxEnabDir != "/etc/nginx/sites-enabled" ||
		p.LetsEncryptDir != "/etc/letsencrypt/live" {
		t.Fatalf("nilai DefaultOSPaths tidak sesuai: %+v", p)
	}
}

func TestWriteFileAtomicRejectsSymlinkAndInvalidPath(t *testing.T) {
	dir := t.TempDir()
	if err := WriteFileAtomic("", []byte("x"), 0644); err == nil {
		t.Fatal("seharusnya menolak path kosong")
	}
	if err := WriteFileAtomic(filepath.Join(dir, "bad\nname"), []byte("x"), 0644); err == nil {
		t.Fatal("seharusnya menolak newline di path")
	}

	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("asal"), 0644); err != nil {
		t.Fatalf("gagal menulis berkas target: %v", err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(target, link); err == nil {
		if err := WriteFileAtomic(link, []byte("baru"), 0644); err == nil {
			t.Fatal("WriteFileAtomic seharusnya menolak target symlink")
		}
		if got := mustReadString(t, target); got != "asal" {
			t.Fatalf("berkas target symlink ikut berubah: %q", got)
		}
	}
}

func TestSyncMailMapsFull(t *testing.T) {
	paths := newTempOSPaths(t)
	certPath, keyPath := writeDummyCertPair(t, paths.LetsEncryptDir, "mail.alpha.example")
	saslDBPath := filepath.Join(paths.MailConfigDir, "sasl_passwd.db")
	sniDBPath := filepath.Join(paths.MailConfigDir, "sni_maps.db")
	runner := &mockCommandRunner{
		fn: func(name string, args ...string) ([]byte, error) {
			if name == "postmap" && len(args) == 1 && args[0] == filepath.Join(paths.MailConfigDir, "sasl_passwd") {
				if err := os.WriteFile(saslDBPath, []byte("db"), 0644); err != nil {
					return nil, err
				}
			}
			if name == "postmap" && len(args) == 2 && args[0] == "-F" && strings.HasPrefix(args[1], "hash:") {
				if err := os.WriteFile(sniDBPath, []byte("db"), 0644); err != nil {
					return nil, err
				}
			}
			return nil, nil
		},
	}

	dkimKeyAlpha := filepath.ToSlash(filepath.Join(paths.RspamdDKIMDir, "alpha.example", "fp202612.key"))
	domains := []store.MailDomain{
		{
			ID:             1,
			Domain:         "alpha.example",
			MailHostname:   "mail.alpha.example",
			Active:         true,
			DKIMSelector:   "fp202612",
			DKIMKeyPath:    dkimKeyAlpha,
			CatchAllTarget: "catch@alpha.example",
		},
		{
			ID:     2,
			Domain: "beta.example",
			Active: true,
		},
		{
			ID:             3,
			Domain:         "disabled.example",
			Active:         false,
			CatchAllTarget: "ops@alpha.example",
			DKIMSelector:   "fp202612",
			DKIMKeyPath:    "/etc/rspamd/dkim/disabled.key",
		},
	}

	hashAlice := "{BLF-CRYPT}$2a$12$abcdefghijklmnopqrstuvwx123456789012345678901234567890"
	hashBob := "{BLF-CRYPT}$2a$12$zyxwvutsrqponmlkjihgfedc123456789012345678901234567890"
	masterHash := "{BLF-CRYPT}$2a$12$mastersecrethashvalue12345678901234567890123456789012"

	mailboxes := []store.MailMailbox{
		{
			ID:           10,
			DomainID:     1,
			LocalPart:    "alice",
			Email:        "alice@alpha.example",
			PasswordHash: hashAlice,
			QuotaMB:      1024,
			Active:       true,
		},
		{
			ID:           11,
			DomainID:     2,
			LocalPart:    "bob",
			Email:        "bob@beta.example",
			PasswordHash: hashBob,
			QuotaMB:      0,
			Active:       true,
		},
		{
			ID:           12,
			DomainID:     1,
			LocalPart:    "inactive",
			Email:        "inactive@alpha.example",
			PasswordHash: hashAlice,
			QuotaMB:      512,
			Active:       false,
		},
		{
			ID:           13,
			DomainID:     3,
			LocalPart:    "ghost",
			Email:        "ghost@disabled.example",
			PasswordHash: hashAlice,
			QuotaMB:      100,
			Active:       true,
		},
	}

	aliases := []store.MailAlias{
		{
			ID:               20,
			DomainID:         1,
			SourceEmail:      "sales@alpha.example",
			DestinationEmail: "bob@beta.example",
			Active:           true,
		},
		{
			ID:               21,
			DomainID:         1,
			SourceEmail:      "sales@alpha.example",
			DestinationEmail: "alice@alpha.example",
			Active:           true,
		},
		{
			ID:               22,
			DomainID:         1,
			SourceEmail:      "alice@alpha.example",
			DestinationEmail: "bob@beta.example",
			Active:           true,
		},
		{
			ID:               23,
			DomainID:         1,
			SourceEmail:      "old@alpha.example",
			DestinationEmail: "alice@alpha.example",
			Active:           false,
		},
	}

	relay := &store.MailRelayConfig{
		Host:     "smtp.relay.example",
		Port:     587,
		Username: "apikey",
		Password: "secret-relay-password",
		UseTLS:   true,
	}

	err := SyncMailMaps(context.Background(), paths, runner, domains, mailboxes, aliases, relay, masterHash)
	if err != nil {
		t.Fatalf("SyncMailMaps gagal tak terduga: %v", err)
	}

	if got, want := mustReadString(t, filepath.Join(paths.MailConfigDir, "vdomains")), "alpha.example OK\nbeta.example OK\n"; got != want {
		t.Fatalf("isi vdomains tidak cocok:\ngot:  %q\nwant: %q", got, want)
	}

	if got, want := mustReadString(t, filepath.Join(paths.MailConfigDir, "vmailboxes")), "alice@alpha.example alpha.example/alice/\nbob@beta.example beta.example/bob/\n"; got != want {
		t.Fatalf("isi vmailboxes tidak cocok:\ngot:  %q\nwant: %q", got, want)
	}

	wantValias := "@alpha.example catch@alpha.example\nalice@alpha.example bob@beta.example\nsales@alpha.example alice@alpha.example, bob@beta.example\n"
	if got := mustReadString(t, filepath.Join(paths.MailConfigDir, "valias")); got != wantValias {
		t.Fatalf("isi valias tidak cocok:\ngot:  %q\nwant: %q", got, wantValias)
	}

	wantSender := "alice@alpha.example alice@alpha.example, bob@beta.example\nbob@beta.example bob@beta.example\nsales@alpha.example alice@alpha.example, bob@beta.example\n"
	if got := mustReadString(t, filepath.Join(paths.MailConfigDir, "sender_login")); got != wantSender {
		t.Fatalf("isi sender_login tidak cocok:\ngot:  %q\nwant: %q", got, wantSender)
	}

	vmailRoot := strings.TrimRight(filepath.ToSlash(paths.VmailRoot), "/")
	wantUsers := "alice@alpha.example:" + hashAlice + ":5000:5000::" + vmailRoot + "/alpha.example/alice::userdb_quota_rule=*:storage=1024M\n" +
		"bob@beta.example:" + hashBob + ":5000:5000::" + vmailRoot + "/beta.example/bob::\n"
	if got := mustReadString(t, filepath.Join(paths.MailConfigDir, "users")); got != wantUsers {
		t.Fatalf("isi users tidak cocok:\ngot:  %q\nwant: %q", got, wantUsers)
	}

	wantMaster := MasterUserName + ":" + masterHash + "::::::allow_nets=127.0.0.1,::1\n"
	if got := mustReadString(t, filepath.Join(paths.MailConfigDir, "master-users")); got != wantMaster {
		t.Fatalf("isi master-users tidak cocok:\ngot:  %q\nwant: %q", got, wantMaster)
	}

	if got, want := mustReadString(t, filepath.Join(paths.MailConfigDir, "dkim_selectors.map")), "alpha.example fp202612\n"; got != want {
		t.Fatalf("isi dkim_selectors.map tidak cocok:\ngot:  %q\nwant: %q", got, want)
	}
	if got, want := mustReadString(t, filepath.Join(paths.MailConfigDir, "dkim_paths.map")), "alpha.example "+dkimKeyAlpha+"\n"; got != want {
		t.Fatalf("isi dkim_paths.map tidak cocok:\ngot:  %q\nwant: %q", got, want)
	}

	if got, want := mustReadString(t, filepath.Join(paths.MailConfigDir, "sasl_passwd")), "[smtp.relay.example]:587 apikey:secret-relay-password\n"; got != want {
		t.Fatalf("isi sasl_passwd tidak cocok:\ngot:  %q\nwant: %q", got, want)
	}

	wantSNI := "mail.alpha.example " + filepath.ToSlash(keyPath) + " " + filepath.ToSlash(certPath) + "\n"
	if got := mustReadString(t, filepath.Join(paths.MailConfigDir, "sni_maps")); got != wantSNI {
		t.Fatalf("isi sni_maps tidak cocok:\ngot:  %q\nwant: %q", got, wantSNI)
	}

	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(paths.MailConfigDir); err != nil || fi.Mode().Perm() != 0755 {
			t.Fatalf("izin direktori MailConfigDir harus 0755 agar daemon non-root bisa melintasinya, didapat: %v err=%v", fi.Mode().Perm(), err)
		}
		if fi, err := os.Stat(filepath.Join(paths.MailConfigDir, "sasl_passwd")); err != nil || fi.Mode().Perm() != 0600 {
			t.Fatalf("izin sasl_passwd harus 0600, didapat: %v err=%v", fi.Mode().Perm(), err)
		}
		if fi, err := os.Stat(saslDBPath); err != nil || fi.Mode().Perm() != 0600 {
			t.Fatalf("izin sasl_passwd.db harus 0600, didapat: %v err=%v", fi.Mode().Perm(), err)
		}
		if fi, err := os.Stat(sniDBPath); err != nil || fi.Mode().Perm() != 0600 {
			t.Fatalf("izin sni_maps.db harus 0600, didapat: %v err=%v", fi.Mode().Perm(), err)
		}
		if fi, err := os.Stat(filepath.Join(paths.MailConfigDir, "users")); err != nil || fi.Mode().Perm() != 0640 {
			t.Fatalf("izin users harus 0640, didapat: %v err=%v", fi.Mode().Perm(), err)
		}
		if fi, err := os.Stat(filepath.Join(paths.MailConfigDir, "master-users")); err != nil || fi.Mode().Perm() != 0640 {
			t.Fatalf("izin master-users harus 0640, didapat: %v err=%v", fi.Mode().Perm(), err)
		}
	}

	wantCalls := []recordedCmd{
		{name: "postmap", args: []string{filepath.Join(paths.MailConfigDir, "vdomains")}},
		{name: "postmap", args: []string{filepath.Join(paths.MailConfigDir, "vmailboxes")}},
		{name: "postmap", args: []string{filepath.Join(paths.MailConfigDir, "valias")}},
		{name: "postmap", args: []string{filepath.Join(paths.MailConfigDir, "sender_login")}},
		{name: "postmap", args: []string{filepath.Join(paths.MailConfigDir, "sasl_passwd")}},
		{name: "postmap", args: []string{"-F", "hash:" + filepath.Join(paths.MailConfigDir, "sni_maps")}},
		{name: "systemctl", args: []string{"reload", "postfix"}},
		{name: "systemctl", args: []string{"reload", "dovecot"}},
		{name: "systemctl", args: []string{"reload", "rspamd"}},
	}
	if !reflect.DeepEqual(runner.calls, wantCalls) {
		t.Fatalf("daftar perintah sistem tidak cocok:\ngot:  %+v\nwant: %+v", runner.calls, wantCalls)
	}
}

func TestSyncMailMapsRemovesRelayAndSkipsMasterUserWhenEmpty(t *testing.T) {
	paths := newTempOSPaths(t)
	if err := os.MkdirAll(paths.MailConfigDir, 0750); err != nil {
		t.Fatalf("gagal membuat direktori mail: %v", err)
	}
	saslPath := filepath.Join(paths.MailConfigDir, "sasl_passwd")
	if err := os.WriteFile(saslPath, []byte("stale"), 0600); err != nil {
		t.Fatalf("gagal membuat sasl_passwd lama: %v", err)
	}
	if err := os.WriteFile(saslPath+".db", []byte("stale"), 0600); err != nil {
		t.Fatalf("gagal membuat sasl_passwd.db lama: %v", err)
	}

	runner := &mockCommandRunner{}
	domains := []store.MailDomain{{ID: 1, Domain: "example.com", Active: true}}
	if err := SyncMailMaps(context.Background(), paths, runner, domains, nil, nil, nil, ""); err != nil {
		t.Fatalf("SyncMailMaps tanpa relay gagal: %v", err)
	}

	if _, err := os.Stat(saslPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sasl_passwd seharusnya sudah dihapus, err=%v", err)
	}
	if _, err := os.Stat(saslPath + ".db"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sasl_passwd.db seharusnya sudah dihapus, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.MailConfigDir, "master-users")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("master-users tidak boleh dibuat bila masterSecretHash kosong, err=%v", err)
	}
	for _, call := range runner.calls {
		if call.name == "postmap" && len(call.args) > 0 && strings.HasSuffix(call.args[0], "sasl_passwd") {
			t.Fatal("postmap tidak boleh dipanggil untuk sasl_passwd saat relay nonaktif")
		}
	}
}

func TestSyncMailMapsValidationAndPostmapFailure(t *testing.T) {
	paths := newTempOSPaths(t)
	validDomains := []store.MailDomain{{ID: 1, Domain: "example.com", Active: true}}
	validHash := "{BLF-CRYPT}$2a$12$abcdefghijklmnopqrstuvwx123456789012345678901234567890"

	cases := []struct {
		name      string
		domains   []store.MailDomain
		mailboxes []store.MailMailbox
		aliases   []store.MailAlias
		relay     *store.MailRelayConfig
		master    string
	}{
		{
			name:    "domain mengandung newline",
			domains: []store.MailDomain{{ID: 1, Domain: "example.com\nevil", Active: true}},
		},
		{
			name:      "mailbox mengandung titik dua",
			domains:   validDomains,
			mailboxes: []store.MailMailbox{{ID: 1, DomainID: 1, Email: "a:b@example.com", PasswordHash: validHash, Active: true}},
		},
		{
			name:      "password hash mengandung titik dua",
			domains:   validDomains,
			mailboxes: []store.MailMailbox{{ID: 1, DomainID: 1, Email: "a@example.com", PasswordHash: validHash + ":extra", Active: true}},
		},
		{
			name:    "alias mengandung newline",
			domains: validDomains,
			aliases: []store.MailAlias{{ID: 1, DomainID: 1, SourceEmail: "a@example.com\n", DestinationEmail: "b@example.com", Active: true}},
		},
		{
			name:    "master hash mengandung titik dua",
			domains: validDomains,
			master:  "{BLF-CRYPT}abc:def",
		},
		{
			name:    "relay username mengandung titik dua",
			domains: validDomains,
			relay:   &store.MailRelayConfig{Host: "smtp.example.com", Port: 587, Username: "user:bad", Password: "pw"},
		},
		{
			name:      "domain mailbox tidak cocok dengan domain_id",
			domains:   validDomains,
			mailboxes: []store.MailMailbox{{ID: 1, DomainID: 1, Email: "a@other.example", PasswordHash: validHash, Active: true}},
		},
		{
			name:    "domain sumber alias tidak cocok dengan domain_id",
			domains: validDomains,
			aliases: []store.MailAlias{{ID: 1, DomainID: 1, SourceEmail: "a@other.example", DestinationEmail: "b@example.com", Active: true}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := SyncMailMaps(context.Background(), paths, nil, tc.domains, tc.mailboxes, tc.aliases, tc.relay, tc.master); err == nil {
				t.Fatalf("kasus %s seharusnya ditolak", tc.name)
			}
		})
	}

	sniFailRunner := &mockCommandRunner{
		fn: func(name string, args ...string) ([]byte, error) {
			if name == "postmap" && len(args) == 2 && args[0] == "-F" && strings.HasPrefix(args[1], "hash:") {
				return []byte("pem error"), errors.New("exit status 1")
			}
			return nil, nil
		},
	}
	if err := SyncMailMaps(context.Background(), paths, sniFailRunner, validDomains, nil, nil, nil, ""); err == nil || !strings.Contains(err.Error(), "sni_maps") {
		t.Fatalf("seharusnya mengembalikan error postmap -F sni_maps, didapat: %v", err)
	}
	for _, call := range sniFailRunner.calls {
		if call.name == "systemctl" {
			t.Fatal("systemctl reload tidak boleh dijalankan bila postmap -F sni_maps gagal")
		}
	}

	runner := &mockCommandRunner{
		fn: func(name string, args ...string) ([]byte, error) {
			if name == "postmap" && strings.HasSuffix(args[0], "valias") {
				return []byte("syntax error"), errors.New("exit status 1")
			}
			return nil, nil
		},
	}
	err := SyncMailMaps(context.Background(), paths, runner, validDomains, nil, nil, nil, "")
	if err == nil || !strings.Contains(err.Error(), "valias") {
		t.Fatalf("seharusnya mengembalikan error postmap valias, didapat: %v", err)
	}
	if !errors.Is(err, ErrMapSyncFailed) {
		t.Fatalf("error postmap nyata wajib membungkus ErrMapSyncFailed, didapat: %v", err)
	}

	// Saat biner postmap belum terpasang (exec.ErrNotFound), berkas peta teks tetap ditulis tanpa error 500.
	noPostfixRunner := &mockCommandRunner{
		fn: func(name string, _ ...string) ([]byte, error) {
			if name == "postmap" {
				return nil, &exec.Error{Name: "postmap", Err: exec.ErrNotFound}
			}
			return nil, nil
		},
	}
	if err := SyncMailMaps(context.Background(), paths, noPostfixRunner, validDomains, nil, nil, nil, ""); err != nil {
		t.Fatalf("SyncMailMaps seharusnya melewati postmap saat Postfix belum terpasang (exec.ErrNotFound), didapat: %v", err)
	}
	for _, call := range runner.calls {
		if call.name == "systemctl" {
			t.Fatal("systemctl reload tidak boleh dijalankan bila postmap gagal")
		}
	}
}

func TestConfigGenerators(t *testing.T) {
	paths := DefaultOSPaths()

	dropInNoRelay, err := RenderPostfixDropIn("mail.example.com", paths, nil)
	if err != nil {
		t.Fatalf("RenderPostfixDropIn tanpa relay gagal: %v", err)
	}
	for _, want := range []string{
		"myhostname = mail.example.com",
		"mydestination = localhost",
		"mynetworks = 127.0.0.0/8 [::1]/128",
		"virtual_mailbox_domains = hash:/etc/fikpanel/mail/vdomains",
		"virtual_mailbox_maps = hash:/etc/fikpanel/mail/vmailboxes",
		"virtual_alias_maps = hash:/etc/fikpanel/mail/valias",
		"virtual_transport = lmtp:unix:private/dovecot-lmtp",
		"smtpd_sasl_type = dovecot",
		"smtpd_sasl_path = private/auth",
		"smtpd_sasl_auth_enable = yes",
		"smtpd_sender_login_maps = hash:/etc/fikpanel/mail/sender_login",
		"smtpd_relay_restrictions = permit_mynetworks, permit_sasl_authenticated, defer_unauth_destination",
		"smtpd_sender_restrictions = reject_sender_login_mismatch",
		"smtpd_tls_mandatory_protocols = >=TLSv1.2",
		"smtpd_tls_protocols = >=TLSv1.2",
		"tls_server_sni_maps = hash:/etc/fikpanel/mail/sni_maps",
		"smtpd_milters = inet:127.0.0.1:11332",
		"non_smtpd_milters = inet:127.0.0.1:11332",
		"milter_protocol = 6",
		"milter_default_action = accept",
	} {
		if !strings.Contains(dropInNoRelay, want) {
			t.Fatalf("konfigurasi Postfix drop-in kehilangan baris wajib %q:\n%s", want, dropInNoRelay)
		}
	}
	if strings.Contains(dropInNoRelay, "relayhost =") {
		t.Fatal("relayhost tidak boleh muncul bila relay nil")
	}

	relay := &store.MailRelayConfig{Host: "smtp.sendgrid.net", Port: 587, UseTLS: true}
	dropInRelay, err := RenderPostfixDropIn("mail.example.com", paths, relay)
	if err != nil {
		t.Fatalf("RenderPostfixDropIn dengan relay gagal: %v", err)
	}
	for _, want := range []string{
		"relayhost = [smtp.sendgrid.net]:587",
		"smtp_sasl_auth_enable = yes",
		"smtp_sasl_password_maps = hash:/etc/fikpanel/mail/sasl_passwd",
		"smtp_sasl_security_options = noanonymous",
		"smtp_sasl_tls_security_options = noanonymous",
		"smtp_tls_CApath = /etc/ssl/certs",
		"smtp_tls_security_level = encrypt",
	} {
		if !strings.Contains(dropInRelay, want) {
			t.Fatalf("konfigurasi relay Postfix kehilangan baris %q:\n%s", want, dropInRelay)
		}
	}

	// Kredensial SASL tetap memaksa enkripsi TLS walaupun UseTLS=false.
	relaySASLNoTLS := &store.MailRelayConfig{Host: "smtp.sendgrid.net", Port: 587, Username: "apikey", UseTLS: false}
	dropInSASLNoTLS, err := RenderPostfixDropIn("mail.example.com", paths, relaySASLNoTLS)
	if err != nil {
		t.Fatalf("RenderPostfixDropIn relay SASL tanpa UseTLS gagal: %v", err)
	}
	if !strings.Contains(dropInSASLNoTLS, "smtp_tls_security_level = encrypt") {
		t.Fatalf("relay dengan username SASL wajib memaksa smtp_tls_security_level = encrypt:\n%s", dropInSASLNoTLS)
	}

	// Relay tanpa UseTLS dan tanpa username SASL memakai smtp_tls_security_level = may.
	relayPlain := &store.MailRelayConfig{Host: "smtp.internal.local", Port: 25, UseTLS: false}
	dropInPlain, err := RenderPostfixDropIn("mail.example.com", paths, relayPlain)
	if err != nil {
		t.Fatalf("RenderPostfixDropIn relay tanpa TLS/SASL gagal: %v", err)
	}
	if !strings.Contains(dropInPlain, "smtp_tls_security_level = may") || strings.Contains(dropInPlain, "smtp_tls_security_level = encrypt") {
		t.Fatalf("relay tanpa UseTLS dan tanpa username harus memakai smtp_tls_security_level = may:\n%s", dropInPlain)
	}

	if _, err := RenderPostfixDropIn("mail.example.com\nmynetworks = 0.0.0.0/0", paths, nil); err == nil {
		t.Fatal("seharusnya menolak injeksi newline pada hostname Postfix")
	}
	badPaths := paths
	badPaths.MailConfigDir = "/etc/fikpanel/mail\nfoo"
	if _, err := RenderPostfixDropIn("mail.example.com", badPaths, nil); err == nil {
		t.Fatal("seharusnya menolak injeksi newline pada MailConfigDir")
	}

	master := RenderPostfixMasterSubmission()
	for _, want := range []string{
		"submission inet",
		"submissions inet",
		"smtpd_tls_security_level=encrypt",
		"smtpd_tls_wrappermode=yes",
		"smtpd_recipient_restrictions=permit_sasl_authenticated,reject",
		"smtpd_sender_restrictions=reject_sender_login_mismatch",
	} {
		if !strings.Contains(master, want) {
			t.Fatalf("master.cf submission kehilangan baris %q", want)
		}
	}

	dovecot := RenderDovecotConfig(paths, []SNICertPair{
		{Host: "mail.b.example", CertPath: "/etc/letsencrypt/live/mail.b.example/fullchain.pem", KeyPath: "/etc/letsencrypt/live/mail.b.example/privkey.pem"},
		{Host: "bad\nhost.example", CertPath: "/etc/a.pem", KeyPath: "/etc/a.key"},
	})
	for _, want := range []string{
		"protocols = imap lmtp",
		"auth_username_format = %Lu",
		"mail_location = maildir:/var/vmail/%d/%n:LAYOUT=fs",
		"mail_uid = 5000",
		"mail_gid = 5000",
		"lock_method = flock",
		"auth_master_user_separator = *",
		"args = /etc/fikpanel/mail/master-users",
		"master = yes",
		"pass = yes",
		"args = scheme=BLF-CRYPT username_format=%Lu /etc/fikpanel/mail/users",
		"default_fields = uid=5000 gid=5000 home=/var/vmail/%d/%n",
		"quota = count:User quota",
		"quota_vsizes = yes",
		"unix_listener /var/spool/postfix/private/dovecot-lmtp",
		"unix_listener /var/spool/postfix/private/auth",
		"ssl = required",
		"ssl_min_protocol = TLSv1.2",
		"ssl_cert = </etc/fikpanel/mail/mail-default.pem",
		"ssl_key = </etc/fikpanel/mail/mail-default.key",
		"inet_listener imaps {",
		"port = 993",
		"namespace inbox {",
		"special_use = \\Sent",
		"special_use = \\Drafts",
		"special_use = \\Trash",
		"local_name mail.b.example {",
		"ssl_cert = </etc/letsencrypt/live/mail.b.example/fullchain.pem",
		"ssl_key = </etc/letsencrypt/live/mail.b.example/privkey.pem",
	} {
		if !strings.Contains(dovecot, want) {
			t.Fatalf("konfigurasi Dovecot kehilangan baris %q:\n%s", want, dovecot)
		}
	}
	if strings.Contains(dovecot, "bad\nhost.example") {
		t.Fatal("entri SNI yang mengandung newline seharusnya diabaikan")
	}

	rspamdDKIM := RenderRspamdDKIMConfig(paths)
	for _, want := range []string{
		`dkim_selectors.map`,
		`dkim_paths.map`,
		`try_fallback = false;`,
		`sign_authenticated = true;`,
		`sign_local = true;`,
		`use_domain = "header";`,
	} {
		if !strings.Contains(rspamdDKIM, want) {
			t.Fatalf("konfigurasi Rspamd DKIM kehilangan %q", want)
		}
	}

	dmarcConf, ratelimitConf := RenderRspamdDMARCAndRatelimit()
	if !strings.Contains(dmarcConf, "reporting = false;") || !strings.Contains(dmarcConf, `reject = "reject";`) || !strings.Contains(dmarcConf, `quarantine = "add_header";`) {
		t.Fatalf("konfigurasi DMARC Rspamd tidak sesuai: %s", dmarcConf)
	}
	if !strings.Contains(ratelimitConf, `"100 / 1h"`) {
		t.Fatalf("konfigurasi ratelimit Rspamd tidak sesuai: %s", ratelimitConf)
	}

	f2b := RenderFail2banMailJail()
	for _, want := range []string{"[postfix]", "[postfix-sasl]", "[dovecot]", "maxretry = 5", "bantime = 1h"} {
		if !strings.Contains(f2b, want) {
			t.Fatalf("konfigurasi Fail2ban kehilangan %q", want)
		}
	}
}

func TestRenderWebmailNginxVhost(t *testing.T) {
	httpOnly, err := RenderWebmailNginxVhost("webmail.example.com", 8443, "", "")
	if err != nil {
		t.Fatalf("RenderWebmailNginxVhost HTTP gagal: %v", err)
	}
	for _, want := range []string{
		"listen 80;",
		"server_name webmail.example.com;",
		"location = / {\n        return 302 /webmail/;\n    }",
		"location = /webmail {\n        return 302 /webmail/;\n    }",
		"location /webmail/api/events",
		"proxy_pass http://127.0.0.1:8443;",
		"proxy_http_version 1.1;",
		`proxy_set_header Connection "";`,
		"proxy_buffering off;",
		"proxy_cache off;",
		"proxy_read_timeout 3600s;",
		"client_max_body_size 30m;",
		"location /assets/",
		"location = /favicon.svg",
		"location /api/ {\n        return 404;\n    }",
		"location / {\n        return 404;\n    }",
	} {
		if !strings.Contains(httpOnly, want) {
			t.Fatalf("vhost webmail HTTP kehilangan %q:\n%s", want, httpOnly)
		}
	}
	if strings.Contains(httpOnly, "443 ssl") {
		t.Fatal("vhost HTTP-only tidak boleh berisi blok SSL 443")
	}

	httpsConf, err := RenderWebmailNginxVhost(
		"webmail.example.com",
		8443,
		"/etc/letsencrypt/live/webmail.example.com/fullchain.pem",
		"/etc/letsencrypt/live/webmail.example.com/privkey.pem",
	)
	if err != nil {
		t.Fatalf("RenderWebmailNginxVhost HTTPS gagal: %v", err)
	}
	for _, want := range []string{
		"return 301 https://$host$request_uri;",
		"listen 443 ssl http2;",
		"ssl_certificate /etc/letsencrypt/live/webmail.example.com/fullchain.pem;",
		"ssl_certificate_key /etc/letsencrypt/live/webmail.example.com/privkey.pem;",
		"location /api/ {\n        return 404;\n    }",
	} {
		if !strings.Contains(httpsConf, want) {
			t.Fatalf("vhost webmail HTTPS kehilangan %q:\n%s", want, httpsConf)
		}
	}

	if _, err := RenderWebmailNginxVhost("webmail.example.com; evil", 8443, "", ""); err == nil {
		t.Fatal("seharusnya menolak injeksi pada hostname webmail")
	}
	if _, err := RenderWebmailNginxVhost("webmail.example.com", 0, "", ""); err == nil {
		t.Fatal("seharusnya menolak port panel 0")
	}
	if _, err := RenderWebmailNginxVhost("webmail.example.com", 8443, "/tmp/cert.pem", ""); err == nil {
		t.Fatal("seharusnya menolak pasangan cert/key yang tidak lengkap")
	}
}

func TestWriteAndRemoveWebmailNginxVhostWithRollback(t *testing.T) {
	paths := newTempOSPaths(t)
	certPath, keyPath := writeDummyCertPair(t, paths.LetsEncryptDir, "webmail.example.com")

	runner := &mockCommandRunner{}
	availPath, err := WriteWebmailNginxVhost(context.Background(), paths, runner, "example.com", "mail.example.com", "webmail.example.com", 8080)
	if err != nil {
		t.Fatalf("WriteWebmailNginxVhost gagal: %v", err)
	}
	enabPath := filepath.Join(paths.NginxEnabDir, "fikpanel-webmail-example.com.conf")

	content := mustReadString(t, availPath)
	if !strings.Contains(content, filepath.ToSlash(certPath)) || !strings.Contains(content, filepath.ToSlash(keyPath)) {
		t.Fatalf("vhost HTTPS tidak memakai sertifikat Let's Encrypt yang ditemukan:\n%s", content)
	}
	if _, err := os.Lstat(enabPath); err != nil {
		t.Fatalf("tautan/berkas sites-enabled seharusnya ada: %v", err)
	}
	wantCalls := []recordedCmd{
		{name: "nginx", args: []string{"-t"}},
		{name: "systemctl", args: []string{"reload", "nginx"}},
	}
	if !reflect.DeepEqual(runner.calls, wantCalls) {
		t.Fatalf("urutan perintah nginx tidak cocok: %+v", runner.calls)
	}

	// Uji rollback saat memperbarui vhost yang sudah ada dan nginx -t gagal.
	failRunner := &mockCommandRunner{
		fn: func(name string, args ...string) ([]byte, error) {
			if name == "nginx" && len(args) > 0 && args[0] == "-t" {
				return []byte("emerg: invalid directive"), errors.New("exit status 1")
			}
			return nil, nil
		},
	}
	if _, err := WriteWebmailNginxVhost(context.Background(), paths, failRunner, "example.com", "mail.example.com", "webmail.example.com", 9090); err == nil {
		t.Fatal("seharusnya gagal bila nginx -t mengembalikan error")
	}
	restored := mustReadString(t, availPath)
	if !strings.Contains(restored, "127.0.0.1:8080") || strings.Contains(restored, "127.0.0.1:9090") {
		t.Fatalf("rollback pembaruan vhost tidak memulihkan port lama:\n%s", restored)
	}

	// Uji rollback untuk vhost baru (berkas harus ikut dibersihkan).
	if _, err := WriteWebmailNginxVhost(context.Background(), paths, failRunner, "new.example", "mail.new.example", "webmail.new.example", 8080); err == nil {
		t.Fatal("seharusnya gagal bila nginx -t gagal pada vhost baru")
	}
	newAvail := filepath.Join(paths.NginxAvailDir, "fikpanel-webmail-new.example.conf")
	newEnab := filepath.Join(paths.NginxEnabDir, "fikpanel-webmail-new.example.conf")
	if _, err := os.Lstat(newAvail); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("berkas vhost baru seharusnya dihapus saat rollback, err=%v", err)
	}
	if _, err := os.Lstat(newEnab); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tautan vhost baru seharusnya dihapus saat rollback, err=%v", err)
	}

	// Uji error rollback dilaporkan eksplisit bila pemulihan sites-enabled gagal saat nginx -t gagal.
	rbFailRunner := &mockCommandRunner{
		fn: func(name string, args ...string) ([]byte, error) {
			if name == "nginx" && len(args) > 0 && args[0] == "-t" {
				rbTarget := filepath.Join(paths.NginxEnabDir, "fikpanel-webmail-broken.example.conf")
				_ = os.Remove(rbTarget)
				_ = os.MkdirAll(filepath.Join(rbTarget, "nested"), 0750)
				return []byte("syntax error"), errors.New("exit status 1")
			}
			return nil, nil
		},
	}
	_, rbErr := WriteWebmailNginxVhost(context.Background(), paths, rbFailRunner, "broken.example", "mail.broken.example", "webmail.broken.example", 8080)
	if rbErr == nil || !strings.Contains(rbErr.Error(), "rollback vhost gagal") || strings.Contains(rbErr.Error(), "telah di-rollback") {
		t.Fatalf("error rollback seharusnya dilaporkan eksplisit tanpa klaim rollback sukses, didapat: %v", rbErr)
	}

	// Uji rollbackVhost menggabungkan error pemulihan kedua berkas dan createAtomicSymlink tidak menghapus berkas lama/meninggalkan temp symlink saat gagal.
	preserveDir := t.TempDir()
	preserveFile := filepath.Join(preserveDir, "existing.conf")
	if err := os.WriteFile(preserveFile, []byte("tetap-utuh"), 0644); err != nil {
		t.Fatalf("gagal menulis berkas preservasi: %v", err)
	}
	linkTarget := filepath.Join(preserveDir, "target.conf")
	if err := os.WriteFile(linkTarget, []byte("target-baru"), 0644); err != nil {
		t.Fatalf("gagal menulis target symlink: %v", err)
	}
	if err := createAtomicSymlink(linkTarget, preserveFile); err != nil {
		if got := mustReadString(t, preserveFile); got != "tetap-utuh" {
			t.Fatalf("berkas lama seharusnya tidak terhapus saat pembuatan symlink gagal, didapat: %q", got)
		}
	} else {
		if fi, statErr := os.Lstat(preserveFile); statErr != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("tujuan seharusnya berupa symlink atomik bila os.Symlink berhasil: fi=%v err=%v", fi, statErr)
		}
	}
	if entries, readErr := os.ReadDir(preserveDir); readErr == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".fikpanel-link-") {
				t.Fatalf("berkas symlink sementara tertinggal: %s", e.Name())
			}
		}
	}
	nonEmptyAvail := filepath.Join(paths.NginxAvailDir, "fikpanel-webmail-avail.example.conf")
	if err := os.MkdirAll(filepath.Join(nonEmptyAvail, "nested"), 0750); err != nil {
		t.Fatalf("gagal membuat direktori uji rollback: %v", err)
	}
	nonEmptyEnab := filepath.Join(paths.NginxEnabDir, "fikpanel-webmail-broken.example.conf")
	joinedErr := rollbackVhost(nonEmptyEnab, vhostFileState{}, nonEmptyAvail, vhostFileState{})
	if joinedErr == nil || !strings.Contains(joinedErr.Error(), filepath.Base(nonEmptyEnab)) || !strings.Contains(joinedErr.Error(), filepath.Base(nonEmptyAvail)) {
		t.Fatalf("rollbackVhost seharusnya menggabungkan error kedua berkas, didapat: %v", joinedErr)
	}

	// Uji penghapusan vhost yang valid.
	removeRunner := &mockCommandRunner{}
	if err := RemoveWebmailNginxVhost(context.Background(), paths, removeRunner, "example.com"); err != nil {
		t.Fatalf("RemoveWebmailNginxVhost gagal: %v", err)
	}
	if _, err := os.Lstat(availPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("berkas sites-available seharusnya terhapus, err=%v", err)
	}
	if _, err := os.Lstat(enabPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tautan sites-enabled seharusnya terhapus, err=%v", err)
	}
}
