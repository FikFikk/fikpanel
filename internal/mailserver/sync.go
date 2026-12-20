package mailserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"fikpanel/internal/store"
)

// MasterUserName adalah nama pengguna master Dovecot yang hanya diizinkan dari alamat loopback.
const MasterUserName = "fikpanel_master"

// CommandRunner mengabstraksikan eksekusi perintah sistem agar seluruh sinkronisasi dapat diuji tanpa hak root.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecCommandRunner menjalankan perintah sistem secara langsung melalui exec.CommandContext.
type ExecCommandRunner struct{}

// Run mengeksekusi perintah sistem dan mengembalikan gabungan keluaran stdout dan stderr.
func (ExecCommandRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.CombinedOutput()
}

// OSPaths menyimpan seluruh direktori konfigurasi dan penyimpanan stack mail server pada sistem operasi.
type OSPaths struct {
	MailConfigDir  string // default "/etc/fikpanel/mail"
	VmailRoot      string // default "/var/vmail"
	PostfixDir     string // default "/etc/postfix"
	DovecotConfDir string // default "/etc/dovecot/conf.d"
	RspamdLocalDir string // default "/etc/rspamd/local.d"
	RspamdDKIMDir  string // default "/var/lib/rspamd/dkim"
	Fail2banDir    string // default "/etc/fail2ban/jail.d"
	NginxAvailDir  string // default "/etc/nginx/sites-available"
	NginxEnabDir   string // default "/etc/nginx/sites-enabled"
	LetsEncryptDir string // default "/etc/letsencrypt/live"
}

// DefaultOSPaths mengembalikan konfigurasi path produksi standar pada server Linux.
func DefaultOSPaths() OSPaths {
	return OSPaths{
		MailConfigDir:  "/etc/fikpanel/mail",
		VmailRoot:      "/var/vmail",
		PostfixDir:     "/etc/postfix",
		DovecotConfDir: "/etc/dovecot/conf.d",
		RspamdLocalDir: "/etc/rspamd/local.d",
		RspamdDKIMDir:  "/var/lib/rspamd/dkim",
		Fail2banDir:    "/etc/fail2ban/jail.d",
		NginxAvailDir:  "/etc/nginx/sites-available",
		NginxEnabDir:   "/etc/nginx/sites-enabled",
		LetsEncryptDir: "/etc/letsencrypt/live",
	}
}

// SNICertPair memetakan hostname layanan email ke berkas sertifikat fullchain dan kunci privat TLS.
type SNICertPair struct {
	Host     string
	CertPath string
	KeyPath  string
}

// isReadableFile memastikan path menunjuk pada berkas biasa (atau tautan ke berkas) dan bukan direktori.
func isReadableFile(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	return !fi.IsDir()
}

// hasWhitespace memeriksa adanya karakter spasi, tab, atau whitespace Unicode.
func hasWhitespace(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

// WriteFileAtomic menulis isi berkas secara atomik melalui berkas sementara di direktori yang sama serta menolak symlink target.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if path == "" {
		return errEmptyPath("path berkas")
	}
	if strings.ContainsAny(path, "\x00\r\n") {
		return errors.New("path berkas mengandung karakter kontrol yang tidak diizinkan")
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("penulisan ditolak karena target adalah symlink: %s", filepath.Base(path))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("gagal memeriksa target berkas %s: %w", path, err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return fmt.Errorf("gagal membuat direktori tujuan %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".fikpanel-tmp-*")
	if err != nil {
		return fmt.Errorf("gagal membuat berkas sementara di %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gagal menulis data ke berkas sementara %s: %w", tmpPath, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gagal mengatur izin berkas sementara %s: %w", tmpPath, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gagal menyinkronkan berkas sementara %s ke disk: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("gagal menutup berkas sementara %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("gagal memindahkan berkas sementara ke %s: %w", path, err)
	}

	cleanup = false
	return nil
}

// appendUnique menambah elemen unik ke dalam peta slice string agar hasil peta Postfix deterministik tanpa duplikasi kunci.
func appendUnique(m map[string][]string, key, val string) {
	for _, existing := range m[key] {
		if existing == val {
			return
		}
	}
	m[key] = append(m[key], val)
}

// formatGroupedMap merangkai peta key -> []values menjadi format Postfix hash map terurut.
func formatGroupedMap(m map[string][]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, k := range keys {
		vals := append([]string(nil), m[k]...)
		sort.Strings(vals)
		fmt.Fprintf(&b, "%s %s\n", k, strings.Join(vals, ", "))
	}
	return b.String()
}

// DiscoverSNICerts mengumpulkan pasangan sertifikat TLS Let's Encrypt yang tersedia untuk setiap domain email aktif.
func DiscoverSNICerts(paths OSPaths, domains []store.MailDomain) []SNICertPair {
	if paths.LetsEncryptDir == "" {
		return nil
	}
	pairs := make([]SNICertPair, 0)
	seen := make(map[string]struct{})
	for _, d := range domains {
		if !d.Active {
			continue
		}
		normDomain, err := NormalizeDomain(d.Domain)
		if err != nil {
			continue
		}
		mailHost := d.MailHostname
		if mailHost == "" {
			mailHost = "mail." + normDomain
		}
		normMailHost, err := NormalizeDomain(mailHost)
		if err != nil {
			continue
		}
		if _, dup := seen[normMailHost]; dup {
			continue
		}
		certPath := filepath.Join(paths.LetsEncryptDir, normMailHost, "fullchain.pem")
		keyPath := filepath.Join(paths.LetsEncryptDir, normMailHost, "privkey.pem")
		if isReadableFile(certPath) && isReadableFile(keyPath) {
			seen[normMailHost] = struct{}{}
			pairs = append(pairs, SNICertPair{
				Host:     normMailHost,
				CertPath: certPath,
				KeyPath:  keyPath,
			})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].Host < pairs[j].Host
	})
	return pairs
}

// chmodIfExists mengatur izin berkas bila tersedia dan mengembalikan error bila gagal selain ErrNotExist.
func chmodIfExists(path string, perm os.FileMode) error {
	if err := os.Chmod(path, perm); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("gagal mengatur izin %04o pada %s: %w", perm, filepath.Base(path), err)
	}
	return nil
}

// ensureMailConfigDirTraversable memastikan direktori peta mail beserta induknya (mis. /etc/fikpanel)
// dapat dilintasi oleh daemon non-root (dovecot, postfix, _rspamd) sambil menjaga izin ketat per berkas rahasia.
func ensureMailConfigDirTraversable(mailConfigDir string) error {
	cleanDir := filepath.Clean(mailConfigDir)
	if err := os.MkdirAll(cleanDir, 0755); err != nil {
		return fmt.Errorf("gagal membuat direktori konfigurasi mail %s: %w", cleanDir, err)
	}
	if err := chmodIfExists(cleanDir, 0755); err != nil {
		return err
	}
	parent := filepath.Dir(cleanDir)
	if parent != "" && parent != cleanDir && parent != "/" && parent != "/etc" {
		if fi, err := os.Stat(parent); err == nil && fi.IsDir() && fi.Mode().Perm()&0001 == 0 {
			_ = os.Chmod(parent, fi.Mode().Perm()|0055)
		}
	}
	return nil
}

// SyncMailMaps memvalidasi seluruh entitas email, menulis peta Postfix/Dovecot/Rspamd secara atomik, menjalankan postmap, dan me-reload layanan terkait.
func SyncMailMaps(
	ctx context.Context,
	paths OSPaths,
	runner CommandRunner,
	domains []store.MailDomain,
	mailboxes []store.MailMailbox,
	aliases []store.MailAlias,
	relay *store.MailRelayConfig,
	masterSecretHash string,
) error {
	if err := validateConfigPath("direktori konfigurasi mail", paths.MailConfigDir); err != nil {
		return err
	}
	if err := validateConfigPath("direktori penyimpanan vmail", paths.VmailRoot); err != nil {
		return err
	}
	if masterSecretHash != "" && strings.ContainsAny(masterSecretHash, "\x00\r\n:") {
		return errors.New("hash master-user Dovecot mengandung karakter tidak valid")
	}

	relayActive := relay != nil && relay.Host != ""
	if relayActive {
		if err := ValidateRelayHost(relay.Host, relay.Port); err != nil {
			return fmt.Errorf("konfigurasi SMTP relay tidak valid: %w", err)
		}
		if strings.ContainsAny(relay.Username, "\x00\r\n:") || hasWhitespace(relay.Username) {
			return errors.New("username SMTP relay mengandung karakter tidak valid")
		}
		if strings.ContainsAny(relay.Password, "\x00\r\n") || hasWhitespace(relay.Password) {
			return errors.New("password SMTP relay mengandung karakter tidak valid")
		}
	}

	type normalizedDomain struct {
		raw          store.MailDomain
		name         string
		catchAll     string
		dkimSelector string
	}

	domainsByID := make(map[int64]normalizedDomain, len(domains))
	activeDomains := make([]normalizedDomain, 0, len(domains))
	for _, d := range domains {
		normName, err := NormalizeDomain(d.Domain)
		if err != nil {
			return fmt.Errorf("domain email %q tidak valid: %w", d.Domain, err)
		}
		if d.MailHostname != "" {
			if _, err := NormalizeDomain(d.MailHostname); err != nil {
				return fmt.Errorf("mail hostname %q tidak valid: %w", d.MailHostname, err)
			}
		}
		var catchAll string
		if d.CatchAllTarget != "" {
			_, _, normTarget, err := NormalizeEmail(d.CatchAllTarget)
			if err != nil {
				return fmt.Errorf("alamat catch-all domain %s tidak valid: %w", normName, err)
			}
			catchAll = normTarget
		}
		var dkimSel string
		if d.DKIMSelector != "" {
			sel, err := ValidateSelector(d.DKIMSelector)
			if err != nil {
				return fmt.Errorf("selector DKIM domain %s tidak valid: %w", normName, err)
			}
			dkimSel = sel
		}
		if d.DKIMKeyPath != "" {
			if err := validateConfigPath("path kunci DKIM domain "+normName, d.DKIMKeyPath); err != nil {
				return err
			}
		}
		nd := normalizedDomain{
			raw:          d,
			name:         normName,
			catchAll:     catchAll,
			dkimSelector: dkimSel,
		}
		domainsByID[d.ID] = nd
		if d.Active {
			activeDomains = append(activeDomains, nd)
		}
	}
	sort.Slice(activeDomains, func(i, j int) bool {
		return activeDomains[i].name < activeDomains[j].name
	})

	var (
		vdomainsBuf      strings.Builder
		vmailboxesLines  []string
		usersLines       []string
		dkimSelLines     []string
		dkimPathLines    []string
		valiasMap        = make(map[string][]string)
		senderLoginMap   = make(map[string][]string)
		vmailRootForward = strings.TrimRight(filepath.ToSlash(paths.VmailRoot), "/")
	)

	for _, nd := range activeDomains {
		fmt.Fprintf(&vdomainsBuf, "%s OK\n", nd.name)
		if nd.catchAll != "" {
			appendUnique(valiasMap, "@"+nd.name, nd.catchAll)
		}
		if nd.dkimSelector != "" && nd.raw.DKIMKeyPath != "" {
			dkimSelLines = append(dkimSelLines, fmt.Sprintf("%s %s\n", nd.name, nd.dkimSelector))
			dkimPathLines = append(dkimPathLines, fmt.Sprintf("%s %s\n", nd.name, nd.raw.DKIMKeyPath))
		}
	}

	for _, m := range mailboxes {
		localPart, domName, email, err := NormalizeEmail(m.Email)
		if err != nil {
			return fmt.Errorf("alamat mailbox %q tidak valid: %w", m.Email, err)
		}
		if m.LocalPart != "" {
			normLP, err := NormalizeLocalPart(m.LocalPart)
			if err != nil {
				return fmt.Errorf("bagian lokal mailbox %q tidak valid: %w", m.LocalPart, err)
			}
			if normLP != localPart {
				return fmt.Errorf("bagian lokal mailbox %q tidak cocok dengan alamat %s", m.LocalPart, email)
			}
		}
		if err := ValidateQuotaMB(m.QuotaMB); err != nil {
			return fmt.Errorf("kuota mailbox %s tidak valid: %w", email, err)
		}
		if strings.ContainsAny(m.PasswordHash, "\x00\r\n:") {
			return fmt.Errorf("hash password mailbox %s mengandung karakter tidak valid", email)
		}

		nd, ok := domainsByID[m.DomainID]
		if !ok {
			return fmt.Errorf("mailbox %s merujuk pada domain ID %d yang tidak ditemukan", email, m.DomainID)
		}
		if domName != nd.name {
			return fmt.Errorf("domain mailbox %s tidak cocok dengan domain ID %d (%s)", email, m.DomainID, nd.name)
		}
		if !nd.raw.Active || !m.Active {
			continue
		}
		if m.PasswordHash == "" {
			return fmt.Errorf("hash password mailbox aktif %s tidak boleh kosong", email)
		}

		vmailboxesLines = append(vmailboxesLines, fmt.Sprintf("%s %s/%s/\n", email, domName, localPart))
		appendUnique(senderLoginMap, email, email)

		homeDir := vmailRootForward + "/" + domName + "/" + localPart
		extraField := ""
		if m.QuotaMB > 0 {
			extraField = fmt.Sprintf("userdb_quota_rule=*:storage=%dM", m.QuotaMB)
		}
		usersLines = append(usersLines, fmt.Sprintf("%s:%s:5000:5000::%s::%s\n", email, m.PasswordHash, homeDir, extraField))
	}

	for _, a := range aliases {
		_, srcDom, srcEmail, err := NormalizeEmail(a.SourceEmail)
		if err != nil {
			return fmt.Errorf("alamat sumber alias %q tidak valid: %w", a.SourceEmail, err)
		}
		_, _, dstEmail, err := NormalizeEmail(a.DestinationEmail)
		if err != nil {
			return fmt.Errorf("alamat tujuan alias %q tidak valid: %w", a.DestinationEmail, err)
		}

		nd, ok := domainsByID[a.DomainID]
		if !ok {
			return fmt.Errorf("alias %s merujuk pada domain ID %d yang tidak ditemukan", srcEmail, a.DomainID)
		}
		if srcDom != nd.name {
			return fmt.Errorf("domain sumber alias %s tidak cocok dengan domain ID %d (%s)", srcEmail, a.DomainID, nd.name)
		}
		if !nd.raw.Active || !a.Active {
			continue
		}

		appendUnique(valiasMap, srcEmail, dstEmail)
		appendUnique(senderLoginMap, srcEmail, dstEmail)
	}

	sort.Strings(vmailboxesLines)
	sort.Strings(usersLines)

	vdomainsPath := filepath.Join(paths.MailConfigDir, "vdomains")
	vmailboxesPath := filepath.Join(paths.MailConfigDir, "vmailboxes")
	valiasPath := filepath.Join(paths.MailConfigDir, "valias")
	senderLoginPath := filepath.Join(paths.MailConfigDir, "sender_login")
	usersPath := filepath.Join(paths.MailConfigDir, "users")
	masterUsersPath := filepath.Join(paths.MailConfigDir, "master-users")
	dkimSelPath := filepath.Join(paths.MailConfigDir, "dkim_selectors.map")
	dkimPathsPath := filepath.Join(paths.MailConfigDir, "dkim_paths.map")
	saslPasswdPath := filepath.Join(paths.MailConfigDir, "sasl_passwd")
	sniMapsPath := filepath.Join(paths.MailConfigDir, "sni_maps")

	var sniBuf strings.Builder
	for _, pair := range DiscoverSNICerts(paths, domains) {
		fmt.Fprintf(&sniBuf, "%s %s %s\n", pair.Host, filepath.ToSlash(pair.KeyPath), filepath.ToSlash(pair.CertPath))
	}

	writes := []struct {
		path string
		data string
		perm os.FileMode
	}{
		{vdomainsPath, vdomainsBuf.String(), 0644},
		{vmailboxesPath, strings.Join(vmailboxesLines, ""), 0644},
		{valiasPath, formatGroupedMap(valiasMap), 0644},
		{senderLoginPath, formatGroupedMap(senderLoginMap), 0644},
		{usersPath, strings.Join(usersLines, ""), 0640},
		{dkimSelPath, strings.Join(dkimSelLines, ""), 0644},
		{dkimPathsPath, strings.Join(dkimPathLines, ""), 0644},
		{sniMapsPath, sniBuf.String(), 0640},
	}

	// Pastikan direktori peta beserta induknya dapat dilintasi daemon non-root (postfix, dovecot, _rspamd) sambil menjaga izin ketat per berkas.
	if err := ensureMailConfigDirTraversable(paths.MailConfigDir); err != nil {
		return err
	}

	for _, w := range writes {
		if err := WriteFileAtomic(w.path, []byte(w.data), w.perm); err != nil {
			return fmt.Errorf("gagal menulis peta konfigurasi mail %s: %w", filepath.Base(w.path), err)
		}
	}
	// Berikan akses baca grup dovecot pada berkas passwd-file agar proses auth Dovecot tidak mendapat Permission denied.
	chownToAnyGroup(usersPath, "dovecot")

	if masterSecretHash != "" {
		masterLine := fmt.Sprintf("%s:%s::::::allow_nets=127.0.0.1,::1\n", MasterUserName, masterSecretHash)
		if err := WriteFileAtomic(masterUsersPath, []byte(masterLine), 0640); err != nil {
			return fmt.Errorf("gagal menulis berkas master-users Dovecot: %w", err)
		}
		chownToAnyGroup(masterUsersPath, "dovecot")
	}

	// Pastikan kunci DKIM domain aktif juga dapat dibaca oleh grup _rspamd/rspamd.
	if paths.RspamdDKIMDir != "" {
		chownToAnyGroup(paths.RspamdDKIMDir, "_rspamd", "rspamd")
		for _, nd := range activeDomains {
			if nd.raw.DKIMKeyPath != "" {
				chownToAnyGroup(filepath.FromSlash(nd.raw.DKIMKeyPath), "_rspamd", "rspamd")
			}
		}
	}

	// Sinkronkan juga blok SNI Dovecot jika konfigurasi 99-fikpanel.conf sudah terpasang pada host.
	dovecotDropIn := filepath.Join(paths.DovecotConfDir, "99-fikpanel.conf")
	if isReadableFile(dovecotDropIn) {
		_ = EnsureDefaultMailTLS(paths)
		sniPairs := DiscoverSNICerts(paths, domains)
		if err := WriteFileAtomic(dovecotDropIn, []byte(RenderDovecotConfig(paths, sniPairs)), 0644); err != nil {
			return fmt.Errorf("gagal memperbarui konfigurasi SNI Dovecot: %w", err)
		}
	}

	hashMaps := []string{
		vdomainsPath,
		vmailboxesPath,
		valiasPath,
		senderLoginPath,
	}

	if relayActive {
		saslLine := fmt.Sprintf("[%s]:%d %s:%s\n", relay.Host, relay.Port, relay.Username, relay.Password)
		if err := WriteFileAtomic(saslPasswdPath, []byte(saslLine), 0600); err != nil {
			return fmt.Errorf("gagal menulis berkas sasl_passwd Postfix: %w", err)
		}
		chownToUserAndGroup(saslPasswdPath, "postfix", "postfix")
		hashMaps = append(hashMaps, saslPasswdPath)
	} else {
		_ = os.Remove(saslPasswdPath)
		_ = os.Remove(saslPasswdPath + ".db")
	}

	if runner == nil {
		return nil
	}

	for _, mapPath := range hashMaps {
		if out, err := runner.Run(ctx, "postmap", mapPath); err != nil {
			// Bila Postfix belum terpasang di host, berkas peta teks tetap tersimpan dan akan dikompilasi saat instalasi stack.
			if errors.Is(err, exec.ErrNotFound) {
				return nil
			}
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return fmt.Errorf("%w: gagal mengompilasi peta Postfix %s: %s: %w", ErrMapSyncFailed, filepath.Base(mapPath), msg, err)
			}
			return fmt.Errorf("%w: gagal mengompilasi peta Postfix %s: %w", ErrMapSyncFailed, filepath.Base(mapPath), err)
		}
		if mapPath == saslPasswdPath {
			if err := chmodIfExists(saslPasswdPath+".db", 0600); err != nil {
				return fmt.Errorf("%w: %w", ErrMapSyncFailed, err)
			}
			// Proses postfix/smtp berjalan sebagai user postfix sehingga pemilik sasl_passwd.db 0600 harus postfix:postfix.
			chownToUserAndGroup(saslPasswdPath+".db", "postfix", "postfix")
		}
	}

	// Kompilasi sni_maps wajib memakai postmap -F agar Postfix 3.4+ menyematkan isi PEM cert dan key.
	if out, err := runner.Run(ctx, "postmap", "-F", "hash:"+sniMapsPath); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil
		}
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%w: gagal mengompilasi peta SNI Postfix %s: %s: %w", ErrMapSyncFailed, filepath.Base(sniMapsPath), msg, err)
		}
		return fmt.Errorf("%w: gagal mengompilasi peta SNI Postfix %s: %w", ErrMapSyncFailed, filepath.Base(sniMapsPath), err)
	}
	if err := chmodIfExists(sniMapsPath+".db", 0600); err != nil {
		return fmt.Errorf("%w: %w", ErrMapSyncFailed, err)
	}

	// Reload layanan bersifat non-fatal agar lingkungan tanpa systemd atau layanan belum berjalan tidak menggagalkan sinkronisasi peta.
	for _, svc := range []string{"postfix", "dovecot", "rspamd"} {
		_, _ = runner.Run(ctx, "systemctl", "reload", svc)
	}

	return nil
}
