package mailserver

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"fikpanel/internal/cloudflare"
	"fikpanel/internal/mail"
	"fikpanel/internal/store"
)

const (
	defaultPanelPort         = 1405
	defaultLocalIMAPHost     = "127.0.0.1"
	defaultLocalIMAPPort     = 993
	defaultLocalSMTPHost     = "127.0.0.1"
	defaultLocalSMTPPort     = 587
	defaultSSOTokenTTL       = 30 * time.Second
	defaultDMARCWindowDays   = 30
	maxDMARCWindowDays       = 365
	maxDisplayNameLen        = 120
	maxSignatureHTMLLen      = 16384
	certRenewThresholdWindow = 14 * 24 * time.Hour
	defaultMockCertLifetime  = 90 * 24 * time.Hour
)

var (
	// ErrInvalidCredentials dikembalikan bila email atau password mailbox tidak valid.
	ErrInvalidCredentials = errors.New("email atau password tidak valid")
	// ErrMailboxDisabled dikembalikan bila mailbox, domain, atau portal webmail sedang dinonaktifkan.
	ErrMailboxDisabled = errors.New("mailbox atau portal webmail sedang dinonaktifkan")
	// ErrValidation dikembalikan bila input pengguna gagal divalidasi.
	ErrValidation = errors.New("input tidak valid")
	// ErrMapSyncFailed dikembalikan bila perubahan password sudah tersimpan di DB tetapi sinkronisasi peta mail gagal.
	ErrMapSyncFailed = errors.New("sinkronisasi peta server email gagal")
)

// CloudflareDNSClient mendefinisikan kontrak sempit klien Cloudflare API untuk sinkronisasi DNS domain email.
type CloudflareDNSClient interface {
	ListZones(ctx context.Context, serverIP string) ([]cloudflare.Zone, error)
	ListDNSRecords(ctx context.Context, zoneID, serverIP string) ([]cloudflare.DNSRecord, error)
	SaveDNSRecord(ctx context.Context, zoneID string, input cloudflare.DNSRecordInput) (*cloudflare.DNSRecord, error)
}

// Pastikan *cloudflare.Client selalu memenuhi kontrak CloudflareDNSClient.
var _ CloudflareDNSClient = (*cloudflare.Client)(nil)

// Antarmuka opsional klien Cloudflare untuk lookup zona cepat, hapus record konflik, dan konfigurasi Tunnel.
type cloudflareZoneFinder interface {
	FindZoneByName(ctx context.Context, domain string) (*cloudflare.Zone, error)
}
type cloudflareDNSDeleter interface {
	DeleteDNSRecord(ctx context.Context, zoneID, recordID string) error
}
type cloudflareTunnelConfigurator interface {
	EnsureTunnelPublicHostname(ctx context.Context, accountID, tunnelID, hostname, serviceURL string) (bool, error)
}

// CloudflareSyncItem mencatat hasil sinkronisasi satu record DNS pada Cloudflare.
type CloudflareSyncItem struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Action  string `json:"action"` // "created" | "updated" | "unchanged"
	Proxied bool   `json:"proxied"`
}

// CloudflareSyncResult merangkum hasil sinkronisasi seluruh record DNS email domain ke Cloudflare.
type CloudflareSyncResult struct {
	ZoneID       string               `json:"zone_id"`
	ZoneName     string               `json:"zone_name"`
	TunnelTarget string               `json:"tunnel_target,omitempty"`
	Created      int                  `json:"created"`
	Updated      int                  `json:"updated"`
	Items        []CloudflareSyncItem `json:"items"`
	Warnings     []string             `json:"warnings,omitempty"`
}

// MailboxWithUsage melengkapi metadata mailbox dengan pemakaian ruang disk Maildir aktual dalam byte.
type MailboxWithUsage struct {
	store.MailMailbox
	UsedBytes int64 `json:"used_bytes"`
}

// Config menampung seluruh dependensi dan parameter konfigurasi orkestrator Manager.
type Config struct {
	Store           *store.Store
	MailSvc         *mail.Service
	Paths           OSPaths
	Runner          CommandRunner
	Resolver        DNSResolver
	Port25Probe     Port25Prober
	PanelPort       int
	ServerIP        string
	PublicIPFunc    func(ctx context.Context) string
	LocalIMAPHost   string
	LocalIMAPPort   int
	LocalIMAPSec    mail.Security
	LocalSMTPHost   string
	LocalSMTPPort   int
	LocalSMTPSec    mail.Security
	CFClientFactory func(ctx context.Context) (CloudflareDNSClient, error)
	AptLock         func(ctx context.Context, fn func() error) error
	Now             func() time.Time
	MailLogPath     string
}

// Manager mengorkestrasi instalasi stack, manajemen domain, DKIM, Cloudflare DNS, mailbox, alias, DMARC, antrean, dan webmail SSO.
type Manager struct {
	cfg             Config
	hasCustomRunner bool
	installer       *installRegistry
	syncMu          sync.Mutex

	webmailHostMu  sync.RWMutex
	webmailHosts   map[string]bool
	webmailHostExp time.Time
}

// invalidateWebmailHostCache membersihkan cache hostname webmail setelah perubahan domain email.
func (m *Manager) invalidateWebmailHostCache() {
	m.webmailHostMu.Lock()
	m.webmailHosts = nil
	m.webmailHostExp = time.Time{}
	m.webmailHostMu.Unlock()
}

// IsWebmailHostname memeriksa apakah Host HTTP cocok dengan webmail_hostname domain email aktif.
func (m *Manager) IsWebmailHostname(ctx context.Context, rawHost string) bool {
	if m.cfg.Store == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host == "" {
		return false
	}

	now := time.Now()
	m.webmailHostMu.RLock()
	if m.webmailHosts != nil && now.Before(m.webmailHostExp) {
		ok := m.webmailHosts[host]
		m.webmailHostMu.RUnlock()
		return ok
	}
	m.webmailHostMu.RUnlock()

	domains, err := m.cfg.Store.ListMailDomains(ctx)
	if err != nil {
		return false
	}
	fresh := make(map[string]bool, len(domains))
	for _, d := range domains {
		if d.Active && d.WebmailEnabled && strings.TrimSpace(d.WebmailHostname) != "" {
			fresh[strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d.WebmailHostname), "."))] = true
		}
	}

	m.webmailHostMu.Lock()
	m.webmailHosts = fresh
	m.webmailHostExp = now.Add(5 * time.Second)
	m.webmailHostMu.Unlock()
	return fresh[host]
}

// fillDefaultOSPaths mengisi seluruh field OSPaths yang kosong memakai nilai produksi DefaultOSPaths().
func fillDefaultOSPaths(p OSPaths) OSPaths {
	def := DefaultOSPaths()
	if p.MailConfigDir == "" {
		p.MailConfigDir = def.MailConfigDir
	}
	if p.VmailRoot == "" {
		p.VmailRoot = def.VmailRoot
	}
	if p.PostfixDir == "" {
		p.PostfixDir = def.PostfixDir
	}
	if p.DovecotConfDir == "" {
		p.DovecotConfDir = def.DovecotConfDir
	}
	if p.RspamdLocalDir == "" {
		p.RspamdLocalDir = def.RspamdLocalDir
	}
	if p.RspamdDKIMDir == "" {
		p.RspamdDKIMDir = def.RspamdDKIMDir
	}
	if p.Fail2banDir == "" {
		p.Fail2banDir = def.Fail2banDir
	}
	if p.NginxAvailDir == "" {
		p.NginxAvailDir = def.NginxAvailDir
	}
	if p.NginxEnabDir == "" {
		p.NginxEnabDir = def.NginxEnabDir
	}
	if p.LetsEncryptDir == "" {
		p.LetsEncryptDir = def.LetsEncryptDir
	}
	return p
}

// NewManager membuat instance orkestrator mail server dengan nilai default aman untuk setiap opsi yang tidak diisi.
func NewManager(cfg Config) *Manager {
	cfg.Paths = fillDefaultOSPaths(cfg.Paths)
	hasCustomRunner := !isDefaultExecRunner(cfg.Runner)
	if cfg.Runner == nil && runtime.GOOS == "linux" {
		cfg.Runner = ExecCommandRunner{}
	}
	if cfg.Resolver == nil {
		cfg.Resolver = NewMiekgResolver(nil, defaultDNSTimeout)
	}
	if cfg.PanelPort <= 0 || cfg.PanelPort > 65535 {
		cfg.PanelPort = defaultPanelPort
	}
	if strings.TrimSpace(cfg.LocalIMAPHost) == "" {
		cfg.LocalIMAPHost = defaultLocalIMAPHost
	}
	if cfg.LocalIMAPPort <= 0 || cfg.LocalIMAPPort > 65535 {
		cfg.LocalIMAPPort = defaultLocalIMAPPort
	}
	if cfg.LocalIMAPSec == "" {
		cfg.LocalIMAPSec = mail.SecurityTLS
	}
	if strings.TrimSpace(cfg.LocalSMTPHost) == "" {
		cfg.LocalSMTPHost = defaultLocalSMTPHost
	}
	if cfg.LocalSMTPPort <= 0 || cfg.LocalSMTPPort > 65535 {
		cfg.LocalSMTPPort = defaultLocalSMTPPort
	}
	if cfg.LocalSMTPSec == "" {
		cfg.LocalSMTPSec = mail.SecurityStartTLS
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.MailLogPath == "" {
		cfg.MailLogPath = defaultMailLogPath
	}
	return &Manager{
		cfg:             cfg,
		hasCustomRunner: hasCustomRunner,
		installer:       newInstallRegistry(),
	}
}

// now mengembalikan waktu saat ini sesuai fungsi jam konfigurasi.
func (m *Manager) now() time.Time {
	return m.cfg.Now()
}

// requireStore memastikan dependensi database telah tersedia sebelum operasi dijalankan.
func (m *Manager) requireStore() error {
	if m.cfg.Store == nil {
		return errors.New("store database belum diinisialisasi")
	}
	return nil
}

// SyncMaps membaca ulang seluruh domain, mailbox, alias, relay, dan master secret lalu menulis ulang peta sistem secara atomik.
func (m *Manager) SyncMaps(ctx context.Context) error {
	if err := m.requireStore(); err != nil {
		return err
	}

	m.syncMu.Lock()
	defer m.syncMu.Unlock()

	domains, err := m.cfg.Store.ListMailDomains(ctx)
	if err != nil {
		return err
	}
	mailboxes, err := m.cfg.Store.ListMailMailboxes(ctx, 0)
	if err != nil {
		return err
	}
	aliases, err := m.cfg.Store.ListMailAliases(ctx, 0)
	if err != nil {
		return err
	}
	relay, relayPass, err := m.cfg.Store.GetMailRelayConfigWithSecret(ctx)
	if err != nil {
		return err
	}
	if relay != nil && relay.Host != "" {
		relay.Password = relayPass
	}

	masterSecret, err := m.cfg.Store.GetOrCreateMailMasterSecret(ctx)
	if err != nil {
		return err
	}
	masterHash, err := HashMailboxPassword(masterSecret)
	if err != nil {
		return fmt.Errorf("gagal melakukan hash master secret Dovecot: %w", err)
	}

	return SyncMailMaps(ctx, m.cfg.Paths, m.cfg.Runner, domains, mailboxes, aliases, relay, masterHash)
}

// GetStatus mengembalikan ringkasan status instalasi, layanan, port 25, relay, dan domain situs yang tersedia.
func (m *Manager) GetStatus(ctx context.Context, checkPort25 bool) StackStatus {
	return m.DetectStackStatus(ctx, checkPort25)
}

// SaveRelayConfig memvalidasi dan menyimpan konfigurasi smarthost SMTP relay lalu menyinkronkan peta Postfix.
func (m *Manager) SaveRelayConfig(ctx context.Context, cfg *store.MailRelayConfig, plainPassword string) error {
	if err := m.requireStore(); err != nil {
		return err
	}
	if cfg == nil {
		return errors.New("konfigurasi SMTP relay wajib diisi")
	}

	clean := *cfg
	clean.Host = strings.TrimSpace(clean.Host)
	clean.Username = strings.TrimSpace(clean.Username)
	cleanPass := strings.TrimSpace(plainPassword)

	if err := ValidateRelayHost(clean.Host, clean.Port); err != nil {
		return err
	}
	if clean.Host != "" {
		if strings.ContainsAny(clean.Username, "\x00\r\n:") || hasWhitespace(clean.Username) {
			return errors.New("username SMTP relay mengandung karakter tidak valid")
		}
		if cleanPass != "" && (strings.ContainsAny(cleanPass, "\x00\r\n") || hasWhitespace(cleanPass)) {
			return errors.New("password SMTP relay mengandung karakter tidak valid")
		}
	}

	if err := m.cfg.Store.SaveMailRelayConfig(ctx, &clean, cleanPass); err != nil {
		return err
	}

	// Perbarui berkas drop-in Postfix dan main.cf lebih dulu sebelum SyncMaps me-reload Postfix.
	dropInPath := filepath.Join(m.cfg.Paths.PostfixDir, "fikpanel-mail.cf")
	if isReadableFile(dropInPath) {
		saved, savedPass, err := m.cfg.Store.GetMailRelayConfigWithSecret(ctx)
		if err != nil {
			return fmt.Errorf("gagal membaca ulang konfigurasi SMTP relay: %w", err)
		}
		if saved != nil && saved.Host != "" {
			saved.Password = savedPass
		}
		content, rerr := RenderPostfixDropIn(m.resolveMailHostname(ctx), m.cfg.Paths, saved)
		if rerr != nil {
			return fmt.Errorf("gagal menyusun drop-in Postfix relay: %w", rerr)
		}
		if err := WriteFileAtomic(dropInPath, []byte(content), 0644); err != nil {
			return fmt.Errorf("gagal memperbarui drop-in Postfix relay: %w", err)
		}
		if err := upsertManagedBlock(filepath.Join(m.cfg.Paths.PostfixDir, "main.cf"), postfixMainBeginMarker, postfixMainEndMarker, content); err != nil {
			return fmt.Errorf("gagal memperbarui blok terkelola main.cf Postfix: %w", err)
		}
	}

	return m.SyncMaps(ctx)
}

// ListDomains mengembalikan seluruh domain email terdaftar beserta jumlah mailbox dan alias.
func (m *Manager) ListDomains(ctx context.Context) ([]store.MailDomain, error) {
	if err := m.requireStore(); err != nil {
		return nil, err
	}
	return m.cfg.Store.ListMailDomains(ctx)
}

// GetDomain mengambil satu domain email berdasarkan ID.
func (m *Manager) GetDomain(ctx context.Context, id int64) (*store.MailDomain, error) {
	if err := m.requireStore(); err != nil {
		return nil, err
	}
	return m.cfg.Store.GetMailDomain(ctx, id)
}

// policyInputFromDomain mengonversi kolom kebijakan SPF/DMARC domain menjadi DMARCPolicyInput.
func policyInputFromDomain(dom *store.MailDomain) DMARCPolicyInput {
	var includes []string
	if dom.SPFIncludes != "" {
		for _, part := range strings.Split(dom.SPFIncludes, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				includes = append(includes, trimmed)
			}
		}
	}
	webmailEnabled := dom.WebmailEnabled
	return DMARCPolicyInput{
		SPFPolicy:      dom.SPFPolicy,
		SPFIncludes:    includes,
		DMARCPolicy:    dom.DMARCPolicy,
		DMARCPct:       dom.DMARCPct,
		DMARCAdkim:     dom.DMARCADKIM,
		DMARCAspf:      dom.DMARCASPF,
		DMARCRua:       dom.DMARCRUA,
		DMARCRuf:       dom.DMARCRUF,
		CatchAllTarget: dom.CatchAllTarget,
		WebmailEnabled: &webmailEnabled,
	}
}

// buildDomainRecords menyusun daftar record DNS rekomendasi untuk satu domain email.
func (m *Manager) buildDomainRecords(dom *store.MailDomain, serverIP string) []DNSRecordSpec {
	return BuildDomainDNSRecords(
		dom.Domain,
		dom.MailHostname,
		dom.WebmailHostname,
		serverIP,
		dom.DKIMSelector,
		dom.DKIMPublicTXT,
		policyInputFromDomain(dom),
		dom.WebmailEnabled,
	)
}

// CreateDomain mendaftarkan domain email baru, membangkitkan kunci DKIM 2048-bit, menyinkronkan peta, dan membuat vhost webmail opsional.
func (m *Manager) CreateDomain(ctx context.Context, domain, mailHostname, webmailHostname string, webmailEnabled bool) (*store.MailDomain, []DNSRecordSpec, error) {
	if err := m.requireStore(); err != nil {
		return nil, nil, err
	}

	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		return nil, nil, err
	}

	if strings.TrimSpace(mailHostname) == "" {
		mailHostname = "mail." + normDomain
	}
	normMailHost, err := NormalizeDomain(mailHostname)
	if err != nil {
		return nil, nil, fmt.Errorf("mail hostname tidak valid: %w", err)
	}

	if strings.TrimSpace(webmailHostname) == "" {
		webmailHostname = "webmail." + normDomain
	}
	normWebmailHost, err := NormalizeDomain(webmailHostname)
	if err != nil {
		return nil, nil, fmt.Errorf("webmail hostname tidak valid: %w", err)
	}

	if _, err := m.cfg.Store.GetMailDomainByName(ctx, normDomain); err == nil {
		return nil, nil, store.ErrMailDomainExists
	} else if !errors.Is(err, store.ErrMailDomainNotFound) {
		return nil, nil, err
	}

	selector := DefaultSelector(m.now())
	privPEM, _, txtValue, err := GenerateDKIMKey(selector)
	if err != nil {
		return nil, nil, err
	}

	keyPath := filepath.Join(m.cfg.Paths.RspamdDKIMDir, normDomain+"."+selector+".key")
	dom := &store.MailDomain{
		Domain:          normDomain,
		MailHostname:    normMailHost,
		WebmailHostname: normWebmailHost,
		WebmailEnabled:  webmailEnabled,
		Active:          true,
		DKIMSelector:    selector,
		DKIMPublicTXT:   txtValue,
		DKIMKeyPath:     filepath.ToSlash(keyPath),
		SPFPolicy:       "~all",
		DMARCPolicy:     "none",
		DMARCPct:        100,
		DMARCADKIM:      "r",
		DMARCASPF:       "r",
		DMARCRUA:        "mailto:dmarc@" + normDomain,
	}

	// Sisipkan baris domain terlebih dulu agar kendala UNIQUE(domain) SQLite mengunci pemenang balapan sebelum kunci DKIM ditulis.
	if _, err := m.cfg.Store.CreateMailDomain(ctx, dom); err != nil {
		return nil, nil, err
	}
	m.invalidateWebmailHostCache()
	if err := WriteDKIMPrivateKey(keyPath, privPEM); err != nil {
		_ = m.cfg.Store.DeleteMailDomain(ctx, dom.ID)
		m.invalidateWebmailHostCache()
		return nil, nil, err
	}

	if err := m.SyncMaps(ctx); err != nil {
		return nil, nil, err
	}

	if webmailEnabled {
		// Kegagalan reload Nginx pada lingkungan dev tanpa Nginx bersifat non-fatal saat pembuatan domain.
		_, _ = WriteWebmailNginxVhost(ctx, m.cfg.Paths, m.cfg.Runner, normDomain, normMailHost, normWebmailHost, m.cfg.PanelPort)
	}

	records := m.buildDomainRecords(dom, m.resolveServerIP(ctx))
	return dom, records, nil
}

// safeSubdirPath memastikan gabungan path anak berada strictly di dalam root tanpa traversal maupun symlink keluar.
func safeSubdirPath(root string, parts ...string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", errors.New("direktori root tidak boleh kosong")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("gagal menyelesaikan path root: %w", err)
	}

	all := make([]string, 0, len(parts)+1)
	all = append(all, absRoot)
	for _, p := range parts {
		if p == "" || strings.ContainsAny(p, "\x00\r\n/\\") || p == "." || p == ".." {
			return "", errors.New("komponen path tidak valid")
		}
		all = append(all, p)
	}
	target := filepath.Join(all...)
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("gagal menyelesaikan path tujuan: %w", err)
	}

	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("path berada di luar direktori yang diizinkan")
	}

	// Tolak bila target atau induk terdekat yang sudah ada adalah symlink yang keluar dari root.
	if realRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		if realTarget, err := filepath.EvalSymlinks(absTarget); err == nil {
			realRel, rerr := filepath.Rel(realRoot, realTarget)
			if rerr != nil || realRel == "." || realRel == ".." || strings.HasPrefix(realRel, ".."+string(filepath.Separator)) {
				return "", errors.New("path symlink keluar dari direktori yang diizinkan")
			}
		}
	}

	return absTarget, nil
}

// removeDomainDKIMKeys menghapus kunci privat DKIM aktif serta sisa kunci hasil rotasi milik domain di dalam RspamdDKIMDir.
func (m *Manager) removeDomainDKIMKeys(dom *store.MailDomain) {
	prefix := dom.Domain + "."
	isOwnedKeyName := func(name string) bool {
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".key") {
			return false
		}
		middle := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".key")
		// ValidateSelector menolak titik sehingga kunci domain berprefiks serupa (mis. example.com.au) tidak pernah ikut terhapus.
		_, err := ValidateSelector(middle)
		return err == nil
	}

	if dom.DKIMKeyPath != "" {
		base := filepath.Base(filepath.FromSlash(dom.DKIMKeyPath))
		if isOwnedKeyName(base) {
			if safeKey, err := safeSubdirPath(m.cfg.Paths.RspamdDKIMDir, base); err == nil {
				_ = os.Remove(safeKey)
			}
		}
	}

	entries, err := os.ReadDir(m.cfg.Paths.RspamdDKIMDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := e.Name()
		if !isOwnedKeyName(name) {
			continue
		}
		if safeKey, err := safeSubdirPath(m.cfg.Paths.RspamdDKIMDir, name); err == nil {
			_ = os.Remove(safeKey)
		}
	}
}

// DeleteDomain menghapus domain email, kunci DKIM, vhost webmail, serta Maildir bila purgeMaildir bernilai true.
func (m *Manager) DeleteDomain(ctx context.Context, id int64, purgeMaildir bool) error {
	if err := m.requireStore(); err != nil {
		return err
	}

	dom, err := m.cfg.Store.GetMailDomain(ctx, id)
	if err != nil {
		return err
	}

	mailboxes, _ := m.cfg.Store.ListMailMailboxes(ctx, id)
	if err := m.cfg.Store.DeleteMailDomain(ctx, id); err != nil {
		return err
	}
	m.invalidateWebmailHostCache()

	if m.cfg.MailSvc != nil {
		for _, mb := range mailboxes {
			m.cfg.MailSvc.Forget(-mb.ID)
		}
	}

	m.removeDomainDKIMKeys(dom)
	_ = RemoveWebmailNginxVhost(ctx, m.cfg.Paths, m.cfg.Runner, dom.Domain)

	if purgeMaildir {
		normDomain, derr := NormalizeDomain(dom.Domain)
		if derr == nil {
			safeDir, serr := safeSubdirPath(m.cfg.Paths.VmailRoot, normDomain)
			if serr != nil {
				return serr
			}
			if err := os.RemoveAll(safeDir); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("gagal menghapus direktori Maildir domain %s: %w", normDomain, err)
			}
		}
	}

	return m.SyncMaps(ctx)
}

// GetDomainDNSAndHealth mengembalikan spesifikasi DNS rekomendasi sekaligus hasil audit deliverability langsung.
func (m *Manager) GetDomainDNSAndHealth(ctx context.Context, id int64, checkPort25 bool) ([]DNSRecordSpec, HealthReport, error) {
	if err := m.requireStore(); err != nil {
		return nil, HealthReport{}, err
	}

	dom, err := m.cfg.Store.GetMailDomain(ctx, id)
	if err != nil {
		return nil, HealthReport{}, err
	}

	serverIP := m.resolveServerIP(ctx)
	records := m.buildDomainRecords(dom, serverIP)
	hostname, _ := os.Hostname()

	report := CheckDomainHealth(ctx, HealthCheckOptions{
		Domain:         dom.Domain,
		MailHost:       dom.MailHostname,
		WebmailHost:    dom.WebmailHostname,
		ServerIP:       serverIP,
		ServerHostname: strings.ToLower(strings.TrimSpace(hostname)),
		DKIMSelector:   dom.DKIMSelector,
		DKIMPublicKey:  dom.DKIMPublicTXT,
		WebmailEnabled: dom.WebmailEnabled,
		CheckPort25:    checkPort25,
		Resolver:       m.cfg.Resolver,
		Port25Probe:    m.cfg.Port25Probe,
		Now:            m.cfg.Now,
	})
	return records, report, nil
}

// UpdateDomainPolicy memvalidasi dan memperbarui kebijakan SPF, DMARC, catch-all, dan status webmail domain.
func (m *Manager) UpdateDomainPolicy(ctx context.Context, id int64, in DMARCPolicyInput) (*store.MailDomain, []DNSRecordSpec, error) {
	if err := m.requireStore(); err != nil {
		return nil, nil, err
	}

	dom, err := m.cfg.Store.GetMailDomain(ctx, id)
	if err != nil {
		return nil, nil, err
	}

	// Terapkan nilai lama bila field opsional tidak diisi agar pembaruan parsial tetap aman.
	if in.SPFPolicy == "" {
		in.SPFPolicy = dom.SPFPolicy
	}
	if in.DMARCPolicy == "" {
		in.DMARCPolicy = dom.DMARCPolicy
	}
	if in.DMARCPct == 0 {
		in.DMARCPct = dom.DMARCPct
	}
	if in.DMARCAdkim == "" {
		in.DMARCAdkim = dom.DMARCADKIM
	}
	if in.DMARCAspf == "" {
		in.DMARCAspf = dom.DMARCASPF
	}

	trimmedIncludes := make([]string, 0, len(in.SPFIncludes))
	seenInc := make(map[string]struct{}, len(in.SPFIncludes))
	for _, raw := range in.SPFIncludes {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		normInc, err := ValidateSPFInclude(trimmed)
		if err != nil {
			return nil, nil, fmt.Errorf("include SPF tidak valid: %w", err)
		}
		if _, dup := seenInc[normInc]; !dup {
			seenInc[normInc] = struct{}{}
			trimmedIncludes = append(trimmedIncludes, normInc)
		}
	}
	in.SPFIncludes = trimmedIncludes
	in.DMARCRua = strings.TrimSpace(in.DMARCRua)
	in.DMARCRuf = strings.TrimSpace(in.DMARCRuf)
	in.CatchAllTarget = strings.TrimSpace(in.CatchAllTarget)

	if err := ValidateDMARCPolicy(in); err != nil {
		return nil, nil, err
	}

	rua, err := normalizeDMARCMailto(in.DMARCRua)
	if err != nil {
		return nil, nil, err
	}
	ruf, err := normalizeDMARCMailto(in.DMARCRuf)
	if err != nil {
		return nil, nil, err
	}
	catchAll := ""
	if in.CatchAllTarget != "" {
		_, _, normTarget, err := NormalizeEmail(in.CatchAllTarget)
		if err != nil {
			return nil, nil, err
		}
		catchAll = normTarget
	}

	prevWebmail := dom.WebmailEnabled
	dom.SPFPolicy = in.SPFPolicy
	dom.SPFIncludes = strings.Join(in.SPFIncludes, ",")
	dom.DMARCPolicy = in.DMARCPolicy
	dom.DMARCPct = in.DMARCPct
	dom.DMARCADKIM = in.DMARCAdkim
	dom.DMARCASPF = in.DMARCAspf
	dom.DMARCRUA = rua
	dom.DMARCRUF = ruf
	dom.CatchAllTarget = catchAll
	if in.WebmailEnabled != nil {
		dom.WebmailEnabled = *in.WebmailEnabled
	}

	if err := m.cfg.Store.UpdateMailDomainPolicy(ctx, dom); err != nil {
		return nil, nil, err
	}
	m.invalidateWebmailHostCache()
	if err := m.SyncMaps(ctx); err != nil {
		return nil, nil, err
	}

	if dom.WebmailEnabled != prevWebmail {
		if dom.WebmailEnabled {
			_, _ = WriteWebmailNginxVhost(ctx, m.cfg.Paths, m.cfg.Runner, dom.Domain, dom.MailHostname, dom.WebmailHostname, m.cfg.PanelPort)
		} else {
			_ = RemoveWebmailNginxVhost(ctx, m.cfg.Paths, m.cfg.Runner, dom.Domain)
		}
	}

	records := m.buildDomainRecords(dom, m.resolveServerIP(ctx))
	return dom, records, nil
}

// nextDKIMSelector memilih selector DKIM baru yang tidak bentrok dengan selector aktif maupun berkas kunci yang sudah ada.
func (m *Manager) nextDKIMSelector(domain, currentSelector string) string {
	now := m.now().UTC()
	base := DefaultSelector(now)
	keyExists := func(sel string) bool {
		_, err := os.Stat(filepath.Join(m.cfg.Paths.RspamdDKIMDir, domain+"."+sel+".key"))
		return err == nil
	}

	if base != currentSelector && !keyExists(base) {
		return base
	}
	for ch := 'b'; ch <= 'z'; ch++ {
		cand := base + string(ch)
		if cand != currentSelector && !keyExists(cand) {
			return cand
		}
	}
	dayBase := base + now.Format("02")
	for ch := 'a'; ch <= 'z'; ch++ {
		cand := dayBase + string(ch)
		if cand != currentSelector && !keyExists(cand) {
			return cand
		}
	}
	return base + "x" + now.Format("150405")
}

// RotateDKIM membangkitkan selector dan pasangan kunci RSA 2048-bit baru lalu menyinkronkan peta Rspamd.
func (m *Manager) RotateDKIM(ctx context.Context, id int64) (*store.MailDomain, DNSRecordSpec, error) {
	if err := m.requireStore(); err != nil {
		return nil, DNSRecordSpec{}, err
	}

	dom, err := m.cfg.Store.GetMailDomain(ctx, id)
	if err != nil {
		return nil, DNSRecordSpec{}, err
	}

	newSelector := m.nextDKIMSelector(dom.Domain, dom.DKIMSelector)
	privPEM, _, txtValue, err := GenerateDKIMKey(newSelector)
	if err != nil {
		return nil, DNSRecordSpec{}, err
	}

	keyPath := filepath.Join(m.cfg.Paths.RspamdDKIMDir, dom.Domain+"."+newSelector+".key")
	if err := WriteDKIMPrivateKey(keyPath, privPEM); err != nil {
		return nil, DNSRecordSpec{}, err
	}

	if err := m.cfg.Store.UpdateMailDomainDKIM(ctx, id, newSelector, txtValue, filepath.ToSlash(keyPath)); err != nil {
		_ = os.Remove(keyPath)
		return nil, DNSRecordSpec{}, err
	}

	updated, err := m.cfg.Store.GetMailDomain(ctx, id)
	if err != nil {
		return nil, DNSRecordSpec{}, err
	}
	if err := m.SyncMaps(ctx); err != nil {
		return nil, DNSRecordSpec{}, err
	}

	dkimFQDN := updated.DKIMSelector + "._domainkey." + updated.Domain
	spec := DNSRecordSpec{
		Type:     "TXT",
		Name:     dnsHostLabel(dkimFQDN, updated.Domain),
		FQDN:     dkimFQDN,
		Value:    updated.DKIMPublicTXT,
		Proxied:  false,
		Purpose:  "Menyimpan kunci publik tanda tangan kriptografi email keluar (DKIM)",
		Required: true,
		Chunks:   SplitTXTRecordChunks(updated.DKIMPublicTXT),
	}
	return updated, spec, nil
}

// matchCloudflareRecord mencari record Cloudflare yang cocok tanpa pernah menimpa record TXT apex non-SPF.
func matchCloudflareRecord(existing []cloudflare.DNSRecord, domain string, spec DNSRecordSpec) (cloudflare.DNSRecord, bool) {
	targetType := strings.ToUpper(spec.Type)
	targetFQDN := strings.ToLower(strings.TrimSuffix(spec.FQDN, "."))
	targetLabel := strings.ToLower(spec.Name)
	isApexTXT := targetType == "TXT" && strings.EqualFold(targetFQDN, domain)

	for _, rec := range existing {
		if !strings.EqualFold(rec.Type, targetType) {
			continue
		}
		recName := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rec.Name), "."))
		nameMatch := recName == targetFQDN || (targetFQDN == domain && recName == "@") || recName == targetLabel
		if !nameMatch {
			continue
		}
		if isApexTXT {
			// Hanya perbarui record TXT v=spf1 agar record verifikasi Google/lainnya tidak pernah tertimpa.
			cleanContent := strings.ToLower(strings.TrimSpace(strings.Trim(rec.Content, "\"")))
			if !strings.HasPrefix(cleanContent, "v=spf1") {
				continue
			}
		}
		return rec, true
	}
	return cloudflare.DNSRecord{}, false
}

// isPublicRoutableIP memeriksa apakah string alamat IP adalah IP publik non-privat yang layak dipublikasikan ke DNS.
func isPublicRoutableIP(raw string) bool {
	ip := net.ParseIP(strings.TrimSpace(raw))
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
		return false
	}
	return true
}

// detectCloudflareTunnelTarget mencari target CNAME Cloudflare Tunnel (*.cfargotunnel.com) pada record zona yang sudah ada.
func detectCloudflareTunnelTarget(existing []cloudflare.DNSRecord, domain string) string {
	apex := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	var fallback string
	for _, rec := range existing {
		if !strings.EqualFold(strings.TrimSpace(rec.Type), "CNAME") {
			continue
		}
		target := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rec.Content), "."))
		if !strings.HasSuffix(target, ".cfargotunnel.com") {
			continue
		}
		recName := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rec.Name), "."))
		if recName == apex || recName == "@" {
			return target
		}
		if fallback == "" {
			fallback = target
		}
	}
	return fallback
}

// formatCloudflareTXTContent memecah nilai TXT > 255 byte menjadi potongan ber-kutip ganda sesuai spesifikasi Cloudflare API v4.
func formatCloudflareTXTContent(val string) string {
	trimmed := strings.TrimSpace(val)
	if len(trimmed) <= 255 {
		return trimmed
	}
	chunks := SplitTXTRecordChunks(trimmed)
	quoted := make([]string, 0, len(chunks))
	for _, ch := range chunks {
		escaped := strings.ReplaceAll(ch, "\\", "\\\\")
		escaped = strings.ReplaceAll(escaped, "\"", "\\\"")
		quoted = append(quoted, `"`+escaped+`"`)
	}
	return strings.Join(quoted, " ")
}

// normalizeTXTForCompare menyatukan kembali potongan TXT ber-kutip ganda agar perbandingan konten Cloudflare konsisten.
func normalizeTXTForCompare(val string) string {
	s := strings.TrimSpace(val)
	if !strings.Contains(s, `"`) {
		return s
	}
	var b strings.Builder
	inQuote := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			b.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if inQuote {
			b.WriteByte(c)
		}
	}
	if b.Len() > 0 {
		return strings.TrimSpace(b.String())
	}
	return strings.Trim(s, `"`)
}

// SyncDomainToCloudflare melakukan upsert seluruh record DNS email domain ke Cloudflare (termasuk dukungan CNAME & ingress Cloudflare Tunnel untuk webmail).
func (m *Manager) SyncDomainToCloudflare(ctx context.Context, id int64) (CloudflareSyncResult, error) {
	var result CloudflareSyncResult
	if err := m.requireStore(); err != nil {
		return result, err
	}
	if m.cfg.CFClientFactory == nil {
		return result, errors.New("integrasi Cloudflare belum dikonfigurasi")
	}

	dom, err := m.cfg.Store.GetMailDomain(ctx, id)
	if err != nil {
		return result, err
	}

	serverIP := m.resolveServerIP(ctx)
	publicIPOK := isPublicRoutableIP(serverIP)

	cf, err := m.cfg.CFClientFactory(ctx)
	if err != nil {
		return result, fmt.Errorf("gagal menginisialisasi klien Cloudflare: %w", err)
	}

	var matchedZone *cloudflare.Zone
	if finder, ok := cf.(cloudflareZoneFinder); ok {
		z, zErr := finder.FindZoneByName(ctx, dom.Domain)
		if zErr != nil {
			return result, fmt.Errorf("gagal mencari zona Cloudflare untuk %s: %w", dom.Domain, zErr)
		}
		matchedZone = z
	} else {
		zones, zErr := cf.ListZones(ctx, serverIP)
		if zErr != nil {
			return result, fmt.Errorf("gagal membaca daftar zona Cloudflare: %w", zErr)
		}
		for i := range zones {
			if strings.EqualFold(strings.TrimSuffix(zones[i].Name, "."), dom.Domain) {
				matchedZone = &zones[i]
				break
			}
		}
	}
	if matchedZone == nil {
		return result, fmt.Errorf("zona Cloudflare untuk domain %s tidak ditemukan", dom.Domain)
	}
	if strings.HasPrefix(matchedZone.ID, "local-") {
		return result, errors.New("API Token Cloudflare belum memiliki izin Zone:Read dan DNS:Edit untuk menulis record")
	}

	existing, err := cf.ListDNSRecords(ctx, matchedZone.ID, serverIP)
	if err != nil {
		return result, fmt.Errorf("gagal membaca record DNS Cloudflare untuk %s: %w", dom.Domain, err)
	}

	tunnelTarget := detectCloudflareTunnelTarget(existing, dom.Domain)
	if !publicIPOK && tunnelTarget == "" {
		if serverIP == "" {
			return result, errors.New("IP publik server belum terdeteksi untuk sinkronisasi DNS Cloudflare; atur FIKPANEL_PUBLIC_IP atau hubungkan Cloudflare Tunnel")
		}
		return result, fmt.Errorf("IP publik server belum terdeteksi (terdeteksi IP lokal/NAT %s); atur FIKPANEL_PUBLIC_IP atau gunakan Cloudflare Tunnel", serverIP)
	}

	effectiveIP := ""
	if publicIPOK {
		effectiveIP = serverIP
	}

	specs := m.buildDomainRecords(dom, effectiveIP)
	result.ZoneID = matchedZone.ID
	result.ZoneName = matchedZone.Name
	result.TunnelTarget = tunnelTarget
	result.Items = make([]CloudflareSyncItem, 0, len(specs))

	webmailFQDN := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(dom.WebmailHostname), "."))
	tunnelIngressAutoReady := false

	for _, spec := range specs {
		targetType := strings.ToUpper(spec.Type)
		recName := strings.ToLower(strings.TrimSuffix(spec.FQDN, "."))
		content := spec.Value
		// Seluruh record A email/webmail non-tunnel wajib DNS Only (non-proxied) agar SMTP/IMAP/certbot tidak terganggu.
		proxied := false

		// Bila Cloudflare Tunnel terdeteksi, arahkan subdomain webmail sebagai CNAME Proxied ke target tunnel.
		if tunnelTarget != "" && dom.WebmailEnabled && targetType == "A" && strings.EqualFold(recName, webmailFQDN) {
			targetType = "CNAME"
			content = tunnelTarget
			proxied = true
			spec.Type = "CNAME"
			spec.Value = tunnelTarget

			// Hapus record A/AAAA lama pada webmail.<domain> bila ada agar Cloudflare tidak menolak CNAME (error 81053).
			if deleter, ok := cf.(cloudflareDNSDeleter); ok {
				for _, ex := range existing {
					exName := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(ex.Name), "."))
					if exName == recName && (strings.EqualFold(ex.Type, "A") || strings.EqualFold(ex.Type, "AAAA")) && ex.ID != "" {
						_ = deleter.DeleteDNSRecord(ctx, matchedZone.ID, ex.ID)
					}
				}
			}
		} else if targetType == "A" && !publicIPOK {
			// Jangan menuliskan IP LAN/NAT privat ke DNS publik.
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"Record A %s dilewati karena server berada di balik NAT/IP lokal (%s); gunakan IP publik VPS atau SMTP Relay Host untuk email keluar.",
				recName, serverIP,
			))
			continue
		}

		// Record TXT > 255 byte (seperti kunci DKIM 2048-bit) wajib dikirim dalam potongan ber-kutip ganda untuk Cloudflare API v4.
		saveContent := content
		if targetType == "TXT" {
			saveContent = formatCloudflareTXTContent(content)
		}

		match, found := matchCloudflareRecord(existing, dom.Domain, spec)
		item := CloudflareSyncItem{
			Type:    targetType,
			Name:    recName,
			Content: content,
			Proxied: proxied,
		}

		if found {
			sameContent := strings.Trim(strings.TrimSpace(match.Content), "\"") == strings.Trim(strings.TrimSpace(content), "\"")
			if targetType == "TXT" {
				sameContent = normalizeTXTForCompare(match.Content) == normalizeTXTForCompare(content)
			}
			sameProxied := (targetType != "A" && targetType != "AAAA" && targetType != "CNAME") || match.Proxied == proxied
			samePriority := targetType != "MX" || match.Priority == spec.Priority
			if sameContent && sameProxied && samePriority {
				item.Action = "unchanged"
				result.Items = append(result.Items, item)
				continue
			}
		}

		input := cloudflare.DNSRecordInput{
			Type:     targetType,
			Name:     recName,
			Content:  saveContent,
			Proxied:  proxied,
			TTL:      1,
			Priority: spec.Priority,
		}
		if found {
			input.ID = match.ID
		}

		if _, err := cf.SaveDNSRecord(ctx, matchedZone.ID, input); err != nil {
			return result, fmt.Errorf("gagal menyimpan record %s %s di Cloudflare: %w", targetType, recName, err)
		}

		if found {
			item.Action = "updated"
			result.Updated++
		} else {
			item.Action = "created"
			result.Created++
		}
		result.Items = append(result.Items, item)
	}

	// Bila Cloudflare Tunnel terdeteksi untuk webmail, upayakan penambahan Public Hostname otomatis via API Tunnel.
	if tunnelTarget != "" && dom.WebmailEnabled && webmailFQDN != "" {
		tunnelID := strings.TrimSuffix(tunnelTarget, ".cfargotunnel.com")
		serviceURL := fmt.Sprintf("http://127.0.0.1:%d", m.cfg.PanelPort)
		if cfgClient, ok := cf.(cloudflareTunnelConfigurator); ok && matchedZone.AccountID != "" && tunnelID != "" {
			if _, tunErr := cfgClient.EnsureTunnelPublicHostname(ctx, matchedZone.AccountID, tunnelID, webmailFQDN, serviceURL); tunErr == nil {
				tunnelIngressAutoReady = true
				_ = m.cfg.Store.UpdateMailDomainTLS(ctx, dom.ID, true)
			} else {
				result.Warnings = append(result.Warnings, fmt.Sprintf(
					"CNAME %s -> %s berhasil dibuat, namun Public Hostname Tunnel belum bisa ditambahkan otomatis (%s). Tambahkan di Cloudflare Zero Trust -> Tunnel -> Public Hostname: %s -> %s.",
					webmailFQDN, tunnelTarget, tunErr.Error(), webmailFQDN, serviceURL,
				))
			}
		} else {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"Cloudflare Tunnel terdeteksi (%s): CNAME %s (Proxied) telah dibuat. Tambahkan Public Hostname %s -> %s di Cloudflare Zero Trust Tunnel jika belum terdaftar.",
				tunnelTarget, webmailFQDN, webmailFQDN, serviceURL,
			))
		}
		if tunnelIngressAutoReady {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"Cloudflare Tunnel Public Hostname %s -> %s aktif otomatis dengan HTTPS Cloudflare Edge.",
				webmailFQDN, serviceURL,
			))
		}
	}

	return result, nil
}

// SyncWebmailVhost menulis dan memuat ulang konfigurasi virtual host Nginx terisolasi untuk portal webmail domain.
func (m *Manager) SyncWebmailVhost(ctx context.Context, id int64) (string, error) {
	if err := m.requireStore(); err != nil {
		return "", err
	}
	dom, err := m.cfg.Store.GetMailDomain(ctx, id)
	if err != nil {
		return "", err
	}
	if !dom.WebmailEnabled {
		if err := RemoveWebmailNginxVhost(ctx, m.cfg.Paths, m.cfg.Runner, dom.Domain); err != nil {
			return "", err
		}
		return "", nil
	}
	return WriteWebmailNginxVhost(ctx, m.cfg.Paths, m.cfg.Runner, dom.Domain, dom.MailHostname, dom.WebmailHostname, m.cfg.PanelPort)
}

// readCertNotAfter membaca waktu kedaluwarsa sertifikat leaf pertama dari berkas PEM fullchain.
func readCertNotAfter(certPath string) (time.Time, error) {
	raw, err := os.ReadFile(certPath)
	if err != nil {
		return time.Time{}, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return time.Time{}, errors.New("berkas sertifikat PEM tidak valid")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return time.Time{}, err
	}
	return cert.NotAfter.UTC(), nil
}

// IssueDomainTLS memeriksa sertifikat Let's Encrypt yang ada atau memicu certbot lalu menyinkronkan SNI map dan vhost webmail.
func (m *Manager) IssueDomainTLS(ctx context.Context, id int64) (time.Time, error) {
	if err := m.requireStore(); err != nil {
		return time.Time{}, err
	}
	dom, err := m.cfg.Store.GetMailDomain(ctx, id)
	if err != nil {
		return time.Time{}, err
	}

	mailHost, err := NormalizeDomain(dom.MailHostname)
	if err != nil {
		return time.Time{}, fmt.Errorf("mail hostname tidak valid: %w", err)
	}
	certPath := filepath.Join(m.cfg.Paths.LetsEncryptDir, mailHost, "fullchain.pem")
	keyPath := filepath.Join(m.cfg.Paths.LetsEncryptDir, mailHost, "privkey.pem")

	var expiresAt time.Time
	needIssue := true
	if isReadableFile(certPath) && isReadableFile(keyPath) {
		if notAfter, err := readCertNotAfter(certPath); err == nil && notAfter.After(m.now().Add(certRenewThresholdWindow)) {
			expiresAt = notAfter
			needIssue = false
		}
	}

	if needIssue {
		if runtime.GOOS != "linux" && !m.hasCustomRunner {
			return time.Time{}, errors.New("penerbitan sertifikat TLS certbot hanya tersedia pada server Linux")
		}
		runner := m.cfg.Runner
		if runner == nil {
			runner = ExecCommandRunner{}
		}

		args := []string{"certonly", "--cert-name", mailHost}
		if fi, err := os.Stat("/var/www/html"); err == nil && fi.IsDir() {
			args = append(args, "--webroot", "-w", "/var/www/html")
		} else {
			args = append(args, "--standalone")
		}
		args = append(args, "-d", mailHost)
		if dom.WebmailEnabled && dom.WebmailHostname != "" {
			webHost, werr := NormalizeDomain(dom.WebmailHostname)
			if werr != nil {
				return time.Time{}, fmt.Errorf("webmail hostname tidak valid: %w", werr)
			}
			if webHost != mailHost {
				args = append(args, "-d", webHost)
			}
		}
		args = append(args, "--non-interactive", "--agree-tos", "--register-unsafely-without-email", "--keep-until-expiring")

		if out, err := runner.Run(ctx, "certbot", args...); err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return time.Time{}, fmt.Errorf("penerbitan sertifikat certbot gagal: %s: %w", msg, err)
			}
			return time.Time{}, fmt.Errorf("penerbitan sertifikat certbot gagal: %w", err)
		}

		notAfter, err := readCertNotAfter(certPath)
		if err != nil {
			if m.hasCustomRunner {
				// Izinkan runner pengujian tiruan menyelesaikan alur tanpa menulis sertifikat riil ke disk.
				expiresAt = m.now().UTC().Add(defaultMockCertLifetime)
			} else {
				return time.Time{}, fmt.Errorf("gagal membaca sertifikat TLS hasil certbot di %s: %w", certPath, err)
			}
		} else {
			expiresAt = notAfter
		}
	}

	if err := m.cfg.Store.UpdateMailDomainTLS(ctx, id, true); err != nil {
		return time.Time{}, err
	}
	if err := m.SyncMaps(ctx); err != nil {
		return time.Time{}, err
	}
	if dom.WebmailEnabled {
		_, _ = WriteWebmailNginxVhost(ctx, m.cfg.Paths, m.cfg.Runner, dom.Domain, dom.MailHostname, dom.WebmailHostname, m.cfg.PanelPort)
	}
	return expiresAt, nil
}

// MeasureMailboxUsage menghitung total ukuran berkas reguler pada direktori Maildir mailbox dalam byte.
func (m *Manager) MeasureMailboxUsage(domain, localPart string) int64 {
	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		return 0
	}
	normLocal, err := NormalizeLocalPart(localPart)
	if err != nil {
		return 0
	}
	dir, err := safeSubdirPath(m.cfg.Paths.VmailRoot, normDomain, normLocal)
	if err != nil {
		return 0
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return 0
	}

	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// ListMailboxes mengembalikan seluruh mailbox beserta pemakaian disk aktual dan daftar alias domain terkait.
func (m *Manager) ListMailboxes(ctx context.Context, domainID int64) ([]MailboxWithUsage, []store.MailAlias, error) {
	if err := m.requireStore(); err != nil {
		return nil, nil, err
	}

	dom, err := m.cfg.Store.GetMailDomain(ctx, domainID)
	if err != nil {
		return nil, nil, err
	}
	mailboxes, err := m.cfg.Store.ListMailMailboxes(ctx, domainID)
	if err != nil {
		return nil, nil, err
	}
	aliases, err := m.cfg.Store.ListMailAliases(ctx, domainID)
	if err != nil {
		return nil, nil, err
	}

	out := make([]MailboxWithUsage, 0, len(mailboxes))
	for _, mb := range mailboxes {
		out = append(out, MailboxWithUsage{
			MailMailbox: mb,
			UsedBytes:   m.MeasureMailboxUsage(dom.Domain, mb.LocalPart),
		})
	}
	return out, aliases, nil
}

// createMaildirSkeleton menyiapkan struktur folder Maildir cur/new/tmp dengan izin 0750 serta kepemilikan vmail (5000:5000).
func (m *Manager) createMaildirSkeleton(domain, localPart string) error {
	domainDir, err := safeSubdirPath(m.cfg.Paths.VmailRoot, domain)
	if err != nil {
		return err
	}
	base, err := safeSubdirPath(m.cfg.Paths.VmailRoot, domain, localPart)
	if err != nil {
		return err
	}
	for _, sub := range []string{"cur", "new", "tmp"} {
		if err := os.MkdirAll(filepath.Join(base, sub), 0750); err != nil {
			return fmt.Errorf("gagal membuat struktur Maildir (%s): %w", sub, err)
		}
	}
	// Pastikan direktori induk /var/vmail dan /var/vmail/<domain> juga dimiliki 5000:5000 agar Dovecot tidak mendapat Permission denied.
	chownVmailPath(m.cfg.Paths.VmailRoot)
	chownVmailPath(domainDir)
	chownVmailRecursive(base)
	if m.cfg.Runner != nil && runtime.GOOS == "linux" {
		_, _ = m.cfg.Runner.Run(context.Background(), "chown", "5000:5000", domainDir)
		_, _ = m.cfg.Runner.Run(context.Background(), "chown", "-R", "5000:5000", base)
	}
	return nil
}

// CreateMailbox memvalidasi parameter, melakukan hash bcrypt {BLF-CRYPT}, membuat Maildir, dan menyinkronkan peta sistem.
func (m *Manager) CreateMailbox(ctx context.Context, domainID int64, localPart, password, displayName string, quotaMB int) (*store.MailMailbox, error) {
	if err := m.requireStore(); err != nil {
		return nil, err
	}

	dom, err := m.cfg.Store.GetMailDomain(ctx, domainID)
	if err != nil {
		return nil, err
	}
	normLocal, err := NormalizeLocalPart(localPart)
	if err != nil {
		return nil, err
	}
	if err := ValidateQuotaMB(quotaMB); err != nil {
		return nil, err
	}
	if strings.ContainsAny(displayName, "\x00\r\n") {
		return nil, errors.New("nama tampilan mengandung karakter kontrol yang tidak diizinkan")
	}
	cleanName := strings.TrimSpace(displayName)
	if len(cleanName) > maxDisplayNameLen {
		return nil, fmt.Errorf("nama tampilan maksimal %d karakter", maxDisplayNameLen)
	}

	pwHash, err := HashMailboxPassword(password)
	if err != nil {
		return nil, err
	}

	mb := &store.MailMailbox{
		DomainID:             domainID,
		LocalPart:            normLocal,
		Email:                normLocal + "@" + dom.Domain,
		DisplayName:          cleanName,
		PasswordHash:         pwHash,
		QuotaMB:              quotaMB,
		ExternalImagesPolicy: "ask",
		Active:               true,
	}
	if _, err := m.cfg.Store.CreateMailMailbox(ctx, mb); err != nil {
		return nil, err
	}
	if err := m.createMaildirSkeleton(dom.Domain, normLocal); err != nil {
		_ = m.cfg.Store.DeleteMailMailbox(ctx, mb.ID)
		return nil, err
	}
	if err := m.SyncMaps(ctx); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMapSyncFailed, err)
	}
	return mb, nil
}

// UpdateMailbox memperbarui atribut mailbox, opsional mengganti password (mencabut sesi webmail), membuang pool koneksi, dan menyinkronkan peta.
func (m *Manager) UpdateMailbox(ctx context.Context, id int64, displayName string, quotaMB int, active bool, newPassword string) (*store.MailMailbox, error) {
	if err := m.requireStore(); err != nil {
		return nil, err
	}
	if err := ValidateQuotaMB(quotaMB); err != nil {
		return nil, err
	}
	if strings.ContainsAny(displayName, "\x00\r\n") {
		return nil, errors.New("nama tampilan mengandung karakter kontrol yang tidak diizinkan")
	}
	cleanName := strings.TrimSpace(displayName)
	if len(cleanName) > maxDisplayNameLen {
		return nil, fmt.Errorf("nama tampilan maksimal %d karakter", maxDisplayNameLen)
	}

	var newHash string
	if newPassword != "" {
		var err error
		newHash, err = HashMailboxPassword(newPassword)
		if err != nil {
			return nil, err
		}
	}

	if err := m.cfg.Store.UpdateMailMailbox(ctx, id, cleanName, quotaMB, active, newHash); err != nil {
		return nil, err
	}
	if m.cfg.MailSvc != nil && (!active || newHash != "") {
		m.cfg.MailSvc.Forget(-id)
	}
	if err := m.SyncMaps(ctx); err != nil {
		return nil, err
	}
	return m.cfg.Store.GetMailMailbox(ctx, id)
}

// DeleteMailbox menghapus mailbox dari database, membersihkan pool koneksi, opsional menghapus Maildir, dan menyinkronkan peta.
func (m *Manager) DeleteMailbox(ctx context.Context, id int64, purgeFiles bool) error {
	if err := m.requireStore(); err != nil {
		return err
	}
	mb, err := m.cfg.Store.GetMailMailbox(ctx, id)
	if err != nil {
		return err
	}
	dom, err := m.cfg.Store.GetMailDomain(ctx, mb.DomainID)
	if err != nil {
		return err
	}

	if err := m.cfg.Store.DeleteMailMailbox(ctx, id); err != nil {
		return err
	}
	if m.cfg.MailSvc != nil {
		m.cfg.MailSvc.Forget(-id)
	}

	if purgeFiles {
		safeDir, serr := safeSubdirPath(m.cfg.Paths.VmailRoot, dom.Domain, mb.LocalPart)
		if serr != nil {
			return serr
		}
		if err := os.RemoveAll(safeDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("gagal menghapus direktori Maildir mailbox %s: %w", mb.Email, err)
		}
	}
	return m.SyncMaps(ctx)
}

// CreateAlias menambahkan pemetaan alias email pada domain terkait dan menyinkronkan peta Postfix.
func (m *Manager) CreateAlias(ctx context.Context, domainID int64, sourceEmail, destinationEmail string) (*store.MailAlias, error) {
	if err := m.requireStore(); err != nil {
		return nil, err
	}
	dom, err := m.cfg.Store.GetMailDomain(ctx, domainID)
	if err != nil {
		return nil, err
	}
	_, srcDomain, normSrc, err := NormalizeEmail(sourceEmail)
	if err != nil {
		return nil, fmt.Errorf("alamat sumber alias tidak valid: %w", err)
	}
	if srcDomain != dom.Domain {
		return nil, fmt.Errorf("alamat sumber alias harus berada pada domain %s", dom.Domain)
	}
	_, _, normDst, err := NormalizeEmail(destinationEmail)
	if err != nil {
		return nil, fmt.Errorf("alamat tujuan alias tidak valid: %w", err)
	}

	alias := &store.MailAlias{
		DomainID:         domainID,
		SourceEmail:      normSrc,
		DestinationEmail: normDst,
		Active:           true,
	}
	if _, err := m.cfg.Store.CreateMailAlias(ctx, alias); err != nil {
		return nil, err
	}
	if err := m.SyncMaps(ctx); err != nil {
		return nil, err
	}
	return alias, nil
}

// DeleteAlias menghapus satu alias email berdasarkan ID lalu menyinkronkan peta Postfix.
func (m *Manager) DeleteAlias(ctx context.Context, id int64) error {
	if err := m.requireStore(); err != nil {
		return err
	}
	if err := m.cfg.Store.DeleteMailAlias(ctx, id); err != nil {
		return err
	}
	return m.SyncMaps(ctx)
}

// upsertParsedDMARCReports menyimpan daftar laporan DMARC hasil parsing sambil menghitung laporan baru dan duplikat.
func (m *Manager) upsertParsedDMARCReports(ctx context.Context, domainID int64, parsed []DMARCAggregateParsed) (imported, skipped int, err error) {
	for _, rep := range parsed {
		recsJSON, jerr := json.Marshal(rep.Records)
		if jerr != nil {
			skipped++
			continue
		}
		row := &store.DMARCReport{
			DomainID:    domainID,
			ReportID:    rep.ReportID,
			OrgName:     rep.OrgName,
			BeginTS:     rep.BeginTS,
			EndTS:       rep.EndTS,
			PolicyP:     rep.PolicyP,
			TotalCount:  rep.TotalCount,
			PassCount:   rep.PassCount,
			FailCount:   rep.FailCount,
			RecordsJSON: string(recsJSON),
		}
		inserted, uerr := m.cfg.Store.UpsertDMARCReport(ctx, row)
		if uerr != nil {
			return imported, skipped, uerr
		}
		if inserted {
			imported++
		} else {
			skipped++
		}
	}
	return imported, skipped, nil
}

// GetDMARCAnalytics mengembalikan ringkasan analitik dan daftar laporan agregat DMARC untuk rentang hari tertentu.
func (m *Manager) GetDMARCAnalytics(ctx context.Context, domainID int64, days int) (DMARCAnalyticsSummary, []store.DMARCReport, error) {
	if err := m.requireStore(); err != nil {
		return DMARCAnalyticsSummary{}, nil, err
	}
	if _, err := m.cfg.Store.GetMailDomain(ctx, domainID); err != nil {
		return DMARCAnalyticsSummary{}, nil, err
	}
	if days <= 0 {
		days = defaultDMARCWindowDays
	}
	if days > maxDMARCWindowDays {
		days = maxDMARCWindowDays
	}

	sinceTS := m.now().UTC().AddDate(0, 0, -days).Unix()
	reports, err := m.cfg.Store.ListDMARCReports(ctx, domainID, sinceTS, 0)
	if err != nil {
		return DMARCAnalyticsSummary{}, nil, err
	}
	return AggregateDMARCSummary(reports), reports, nil
}

// ImportDMARCBytes mem-parse berkas XML/GZIP/ZIP laporan agregat DMARC lalu menyimpannya dengan deduplikasi.
func (m *Manager) ImportDMARCBytes(ctx context.Context, domainID int64, filename string, raw []byte) (imported, skipped int, err error) {
	if err := m.requireStore(); err != nil {
		return 0, 0, err
	}
	if _, err := m.cfg.Store.GetMailDomain(ctx, domainID); err != nil {
		return 0, 0, err
	}

	parsed, err := ParseDMARCReportBytes(filename, raw)
	if err != nil {
		return 0, 0, err
	}
	return m.upsertParsedDMARCReports(ctx, domainID, parsed)
}

// ImportDMARCFromMailbox mengambil lampiran laporan DMARC dari mailbox dmarc@<domain> melalui master-user loopback.
func (m *Manager) ImportDMARCFromMailbox(ctx context.Context, domainID int64) (imported, skipped int, err error) {
	if err := m.requireStore(); err != nil {
		return 0, 0, err
	}
	if m.cfg.MailSvc == nil {
		return 0, 0, errors.New("layanan IMAP internal belum diinisialisasi")
	}

	dom, err := m.cfg.Store.GetMailDomain(ctx, domainID)
	if err != nil {
		return 0, 0, err
	}

	mb, err := m.cfg.Store.GetMailMailboxByEmail(ctx, "dmarc@"+dom.Domain)
	if errors.Is(err, store.ErrMailMailboxNotFound) && dom.DMARCRUA != "" {
		addr := dom.DMARCRUA
		if len(addr) >= 7 && strings.EqualFold(addr[:7], "mailto:") {
			addr = addr[7:]
		}
		if _, ruaDomain, normRUA, nerr := NormalizeEmail(addr); nerr == nil && ruaDomain == dom.Domain {
			mb, err = m.cfg.Store.GetMailMailboxByEmail(ctx, normRUA)
		}
	}
	if err != nil {
		if errors.Is(err, store.ErrMailMailboxNotFound) {
			return 0, 0, fmt.Errorf("mailbox laporan DMARC tidak ditemukan untuk domain %s", dom.Domain)
		}
		return 0, 0, err
	}
	if !mb.Active {
		return 0, 0, errors.New("mailbox laporan DMARC sedang dinonaktifkan")
	}

	masterSecret, err := m.cfg.Store.GetOrCreateMailMasterSecret(ctx)
	if err != nil {
		return 0, 0, err
	}
	acct := m.BuildLocalMailAccount(mb, mb.Email+"*"+MasterUserName, masterSecret)

	parsed, fetchSkipped, err := ImportDMARCFromMailbox(ctx, m.cfg.MailSvc, acct, 0)
	if err != nil {
		return 0, fetchSkipped, err
	}
	imported, upsertSkipped, err := m.upsertParsedDMARCReports(ctx, domainID, parsed)
	return imported, fetchSkipped + upsertSkipped, err
}

// AuthenticateMailbox memverifikasi kredensial mailbox sekaligus memastikan mailbox, domain, dan portal webmail aktif.
func (m *Manager) AuthenticateMailbox(ctx context.Context, email, password string) (*store.MailMailbox, *store.MailDomain, error) {
	if err := m.requireStore(); err != nil {
		return nil, nil, err
	}
	_, _, normEmail, err := NormalizeEmail(email)
	if err != nil {
		return nil, nil, ErrInvalidCredentials
	}

	mb, err := m.cfg.Store.GetMailMailboxByEmail(ctx, normEmail)
	if err != nil {
		if errors.Is(err, store.ErrMailMailboxNotFound) {
			return nil, nil, ErrInvalidCredentials
		}
		return nil, nil, err
	}
	// Verifikasi password lebih dulu agar tidak membocorkan status aktif akun tanpa kredensial sah.
	if !VerifyMailboxPassword(mb.PasswordHash, password) {
		return nil, nil, ErrInvalidCredentials
	}
	if !mb.Active {
		return nil, nil, fmt.Errorf("%w: mailbox sedang dinonaktifkan", ErrMailboxDisabled)
	}

	dom, err := m.cfg.Store.GetMailDomain(ctx, mb.DomainID)
	if err != nil {
		return nil, nil, err
	}
	if !dom.Active {
		return nil, nil, fmt.Errorf("%w: domain email sedang dinonaktifkan", ErrMailboxDisabled)
	}
	if !dom.WebmailEnabled {
		return nil, nil, fmt.Errorf("%w: portal webmail tidak diaktifkan untuk domain ini", ErrMailboxDisabled)
	}
	return mb, dom, nil
}

// CreateMailboxSSOToken menerbitkan token SSO sekali pakai berumur 30 detik untuk masuk ke portal webmail dari panel admin.
func (m *Manager) CreateMailboxSSOToken(ctx context.Context, mailboxID, adminUserID int64) (rawToken, webmailHost string, webmailEnabled bool, err error) {
	if err := m.requireStore(); err != nil {
		return "", "", false, err
	}

	mb, err := m.cfg.Store.GetMailMailbox(ctx, mailboxID)
	if err != nil {
		return "", "", false, err
	}
	if !mb.Active {
		return "", "", false, errors.New("mailbox sedang dinonaktifkan")
	}

	dom, err := m.cfg.Store.GetMailDomain(ctx, mb.DomainID)
	if err != nil {
		return "", "", false, err
	}
	if !dom.Active {
		return "", "", false, errors.New("domain email sedang dinonaktifkan")
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", false, fmt.Errorf("gagal membangkitkan token SSO webmail: %w", err)
	}
	rawToken = base64.RawURLEncoding.EncodeToString(buf)

	if err := m.cfg.Store.CreateWebmailSSOToken(ctx, rawToken, mb.ID, adminUserID, defaultSSOTokenTTL); err != nil {
		return "", "", false, err
	}
	return rawToken, dom.WebmailHostname, dom.WebmailEnabled, nil
}

// ConsumeMailboxSSOToken menukar token SSO secara atomik dan mengembalikan kredensial master-user loopback untuk pembuatan sesi webmail.
func (m *Manager) ConsumeMailboxSSOToken(ctx context.Context, rawToken string) (*store.MailMailbox, *store.MailDomain, string, error) {
	if err := m.requireStore(); err != nil {
		return nil, nil, "", err
	}

	mailboxID, err := m.cfg.Store.ConsumeWebmailSSOToken(ctx, rawToken)
	if err != nil {
		return nil, nil, "", err
	}

	mb, err := m.cfg.Store.GetMailMailbox(ctx, mailboxID)
	if err != nil {
		return nil, nil, "", err
	}
	if !mb.Active {
		return nil, nil, "", fmt.Errorf("%w: mailbox sedang dinonaktifkan", ErrMailboxDisabled)
	}

	dom, err := m.cfg.Store.GetMailDomain(ctx, mb.DomainID)
	if err != nil {
		return nil, nil, "", err
	}
	if !dom.Active {
		return nil, nil, "", fmt.Errorf("%w: domain email sedang dinonaktifkan", ErrMailboxDisabled)
	}
	if !dom.WebmailEnabled {
		return nil, nil, "", fmt.Errorf("%w: portal webmail tidak diaktifkan untuk domain ini", ErrMailboxDisabled)
	}

	masterSecret, err := m.cfg.Store.GetOrCreateMailMasterSecret(ctx)
	if err != nil {
		return nil, nil, "", err
	}
	return mb, dom, masterSecret, nil
}

// UpdateOwnMailboxProfile memperbarui profil webmail pengguna sendiri dengan verifikasi password lama bila ingin mengganti password.
// Bila password sudah ter-commit ke database namun sinkronisasi peta gagal, fungsi tetap mengembalikan mailbox terbaru beserta ErrMapSyncFailed.
func (m *Manager) UpdateOwnMailboxProfile(ctx context.Context, mailboxID int64, displayName, signatureHTML, extImgPolicy, currentPassword, newPassword string) (*store.MailMailbox, error) {
	if err := m.requireStore(); err != nil {
		return nil, err
	}

	mb, err := m.cfg.Store.GetMailMailbox(ctx, mailboxID)
	if err != nil {
		return nil, err
	}

	if strings.ContainsAny(displayName, "\x00\r\n") {
		return nil, fmt.Errorf("%w: nama tampilan mengandung karakter kontrol yang tidak diizinkan", ErrValidation)
	}
	cleanName := strings.TrimSpace(displayName)
	if len(cleanName) > maxDisplayNameLen {
		return nil, fmt.Errorf("%w: nama tampilan maksimal %d karakter", ErrValidation, maxDisplayNameLen)
	}
	if strings.ContainsRune(signatureHTML, 0) {
		return nil, fmt.Errorf("%w: tanda tangan email mengandung karakter NUL yang tidak diizinkan", ErrValidation)
	}
	if len(signatureHTML) > maxSignatureHTMLLen {
		return nil, fmt.Errorf("%w: tanda tangan email maksimal %d byte", ErrValidation, maxSignatureHTMLLen)
	}

	policy := strings.ToLower(strings.TrimSpace(extImgPolicy))
	if policy == "" {
		policy = mb.ExternalImagesPolicy
		if policy == "" {
			policy = "ask"
		}
	}
	switch policy {
	case "ask":
		policy = "ask"
	case "block", "never":
		policy = "block"
	case "allow", "always":
		policy = "allow"
	default:
		return nil, fmt.Errorf("%w: kebijakan gambar eksternal harus 'ask', 'block'/'never', atau 'allow'/'always'", ErrValidation)
	}

	var newHash string
	if newPassword != "" {
		if currentPassword == "" || !VerifyMailboxPassword(mb.PasswordHash, currentPassword) {
			return nil, fmt.Errorf("%w: password saat ini tidak cocok", ErrInvalidCredentials)
		}
		newHash, err = HashMailboxPassword(newPassword)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrValidation, err)
		}
	}

	if err := m.cfg.Store.UpdateMailMailboxProfile(ctx, mailboxID, cleanName, signatureHTML, policy, newHash); err != nil {
		return nil, err
	}
	if newHash != "" {
		if m.cfg.MailSvc != nil {
			m.cfg.MailSvc.Forget(-mailboxID)
		}
		updated, gerr := m.cfg.Store.GetMailMailbox(ctx, mailboxID)
		if gerr != nil {
			return nil, gerr
		}
		if err := m.SyncMaps(ctx); err != nil {
			return updated, fmt.Errorf("%w: %v", ErrMapSyncFailed, err)
		}
		return updated, nil
	}
	return m.cfg.Store.GetMailMailbox(ctx, mailboxID)
}

// DiagnoseLocalIMAP memeriksa status layanan Dovecot lokal untuk memberikan pesan diagnostik yang jelas saat koneksi IMAP gagal.
func (m *Manager) DiagnoseLocalIMAP(ctx context.Context) (code, message string) {
	st := m.detectServiceStatus(ctx, "dovecot")
	switch {
	case !st.Installed:
		return "imap_not_installed", "Server IMAP lokal (Dovecot) belum terpasang. Buka FikPanel -> Mail Server -> Ringkasan & Stack lalu klik Pasang Stack Mail Server."
	case !st.Active:
		return "imap_stopped", "Layanan Dovecot IMAP sedang tidak aktif di server. Aktifkan layanan dovecot melalui FikPanel -> Mail Server atau menu Services."
	default:
		return "imap_unavailable", "Server IMAP lokal tidak merespons. Periksa konfigurasi atau log Dovecot di FikPanel -> Mail Server -> Antrean & Log."
	}
}

// BuildLocalMailAccount membentuk mail.Account lokal ber-ID negatif (-mb.ID) agar terisolasi dari akun IMAP admin.
func (m *Manager) BuildLocalMailAccount(mb *store.MailMailbox, imapUsername, secret string) mail.Account {
	return mail.Account{
		ID:          -mb.ID,
		Email:       mb.Email,
		DisplayName: mb.DisplayName,
		Username:    imapUsername,
		Password:    secret,
		IMAP: mail.Endpoint{
			Host:     m.cfg.LocalIMAPHost,
			Port:     m.cfg.LocalIMAPPort,
			Security: m.cfg.LocalIMAPSec,
		},
		SMTP: mail.Endpoint{
			Host:     m.cfg.LocalSMTPHost,
			Port:     m.cfg.LocalSMTPPort,
			Security: m.cfg.LocalSMTPSec,
		},
	}
}

// ListQueue mengambil daftar pesan yang sedang berada di antrean Postfix.
func (m *Manager) ListQueue(ctx context.Context) ([]QueueItem, error) {
	return ListQueue(ctx, m.cfg.Runner)
}

// FlushQueue memaksa Postfix mengirim ulang seluruh pesan di dalam antrean.
func (m *Manager) FlushQueue(ctx context.Context) error {
	return FlushQueue(ctx, m.cfg.Runner)
}

// DeleteQueueItem menghapus satu pesan dari antrean Postfix setelah validasi ID ketat.
func (m *Manager) DeleteQueueItem(ctx context.Context, queueID string) error {
	return DeleteQueueItem(ctx, m.cfg.Runner, queueID)
}

// DeleteAllQueue menghapus seluruh pesan dalam antrean Postfix.
func (m *Manager) DeleteAllQueue(ctx context.Context) error {
	return DeleteAllQueue(ctx, m.cfg.Runner)
}

// ReadMailLogs membaca baris log terbaru dari layanan Postfix, Dovecot, dan Rspamd.
func (m *Manager) ReadMailLogs(ctx context.Context, lines int) ([]string, error) {
	return readMailLogsWithPath(ctx, m.cfg.Runner, lines, m.cfg.MailLogPath)
}
