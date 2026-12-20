package mailserver

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
)

const (
	// Batas waktu default untuk satu permintaan resolusi DNS
	defaultDNSTimeout = 4 * time.Second
	// Batas waktu default per pemeriksaan pada audit kesehatan domain
	defaultHealthCheckTimeout = 8 * time.Second
	// Batas atas pencarian DNS SPF rekursif untuk mencegah DoS akibat rantai atau siklus DNS
	maxSPFLookupCap = 20
	// Batas maksimum pencarian DNS SPF sesuai RFC 7208 §4.6.4
	maxSPFLookupsRFC = 10
	// Batas kedalaman rekursi SPF untuk mencegah stack overflow
	maxSPFDepth = 20
	// Penalti skor apabila IP server terdaftar pada daftar hitam DNSBL
	dnsblPenaltyPoints = 25
	// Batas waktu koneksi TCP untuk pemeriksaan port 25 keluar
	port25DialTimeout = 2500 * time.Millisecond
)

var (
	// Daftar sentinel error untuk kondisi kesalahan SPF yang spesifik
	errSPFNotFound = errors.New("record TXT SPF (v=spf1) tidak ditemukan")
	errMultipleSPF = errors.New("ditemukan lebih dari satu record TXT v=spf1 (melanggar RFC 7208)")
	errSPFCycle    = errors.New("terdeteksi siklus rekursif include/redirect SPF")

	// Server DNS cadangan apabila /etc/resolv.conf tidak tersedia atau kosong
	fallbackDNSServers = []string{"1.1.1.1:53", "8.8.8.8:53"}

	// Daftar blacklist DNSBL utama yang diperiksa untuk reputasi IPv4 pengirim
	dnsblZones = []string{
		"zen.spamhaus.org",
		"bl.spamcop.net",
		"b.barracudacentral.org",
	}

	// Rentang CIDR Anycast resmi Cloudflare IPv4 dan IPv6 untuk mendeteksi status proxy (Orange Cloud)
	cloudflareAnycastCIDRs = []string{
		"173.245.48.0/20",
		"103.21.244.0/22",
		"103.22.200.0/22",
		"103.31.4.0/22",
		"141.101.64.0/18",
		"108.162.192.0/18",
		"190.93.240.0/20",
		"188.114.96.0/20",
		"197.234.240.0/22",
		"198.41.128.0/17",
		"162.158.0.0/15",
		"104.16.0.0/13",
		"104.24.0.0/14",
		"172.64.0.0/13",
		"131.0.72.0/22",
		"2400:cb00::/32",
		"2606:4700::/32",
		"2803:f800::/32",
		"2405:b500::/32",
		"2405:8100::/32",
		"2a06:98c0::/29",
		"2c0f:f248::/32",
	}

	parsedCloudflareCIDRs []*net.IPNet
)

func init() {
	parsedCloudflareCIDRs = make([]*net.IPNet, 0, len(cloudflareAnycastCIDRs))
	for _, cidr := range cloudflareAnycastCIDRs {
		if _, ipNet, err := net.ParseCIDR(cidr); err == nil {
			parsedCloudflareCIDRs = append(parsedCloudflareCIDRs, ipNet)
		}
	}
}

// MXRecord merepresentasikan satu entri record MX hasil resolusi DNS.
type MXRecord struct {
	Host     string `json:"host"`
	Priority uint16 `json:"priority"`
}

// DNSResolver menyediakan abstraksi resolusi DNS agar pengujian dapat dijalankan secara lokal tanpa jaringan eksternal.
type DNSResolver interface {
	LookupA(ctx context.Context, host string) ([]net.IP, error)
	LookupMX(ctx context.Context, domain string) ([]MXRecord, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupPTR(ctx context.Context, ip string) ([]string, error)
}

// Port25Prober memeriksa apakah koneksi TCP keluar ke port 25 diizinkan oleh jaringan server.
type Port25Prober func(ctx context.Context) (bool, string)

// HealthCheckOptions menyimpan parameter konfigurasi untuk audit kesehatan DNS dan deliverability domain.
type HealthCheckOptions struct {
	Domain         string
	MailHost       string
	WebmailHost    string
	ServerIP       string
	ServerHostname string
	DKIMSelector   string
	DKIMPublicKey  string
	WebmailEnabled bool
	CheckPort25    bool
	Resolver       DNSResolver
	Port25Probe    Port25Prober
	Timeout        time.Duration
	Now            func() time.Time
}

// MiekgResolver adalah implementasi produksi DNSResolver berbasis github.com/miekg/dns.
type MiekgResolver struct {
	servers []string
	timeout time.Duration
}

// NewMiekgResolver membuat resolver DNS berbasis miekg/dns dengan fallback TCP saat respons UDP terpotong.
func NewMiekgResolver(servers []string, timeout time.Duration) *MiekgResolver {
	if timeout <= 0 {
		timeout = defaultDNSTimeout
	}

	resolved := make([]string, 0, len(servers))
	for _, s := range servers {
		if addr := normalizeDNSServerAddr(s, "53"); addr != "" {
			resolved = append(resolved, addr)
		}
	}

	if len(resolved) == 0 {
		if cfg, err := dns.ClientConfigFromFile("/etc/resolv.conf"); err == nil && cfg != nil {
			port := strings.TrimSpace(cfg.Port)
			if port == "" {
				port = "53"
			}
			for _, s := range cfg.Servers {
				if addr := normalizeDNSServerAddr(s, port); addr != "" {
					resolved = append(resolved, addr)
				}
			}
		}
	}

	if len(resolved) == 0 {
		resolved = append(resolved, fallbackDNSServers...)
	}

	return &MiekgResolver{
		servers: resolved,
		timeout: timeout,
	}
}

// normalizeDNSServerAddr memastikan alamat nameserver memiliki format host:port yang valid termasuk untuk IPv6.
func normalizeDNSServerAddr(raw, defaultPort string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(trimmed); err == nil {
		return trimmed
	}
	host := strings.Trim(trimmed, "[]")
	if host == "" {
		return ""
	}
	return net.JoinHostPort(host, defaultPort)
}

// exchange mengirim kueri DNS via UDP ke daftar nameserver dan mengulang lewat TCP jika respons terpotong (TC=1).
func (r *MiekgResolver) exchange(ctx context.Context, name string, qtype uint16) (*dns.Msg, error) {
	msg := new(dns.Msg)
	msg.SetQuestion(dns.Fqdn(name), qtype)
	msg.RecursionDesired = true

	udpClient := &dns.Client{Net: "udp", Timeout: r.timeout}
	tcpClient := &dns.Client{Net: "tcp", Timeout: r.timeout}

	var lastErr error
	for _, server := range r.servers {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		resp, _, err := udpClient.ExchangeContext(ctx, msg, server)
		if err == nil && resp != nil && resp.Truncated {
			resp, _, err = tcpClient.ExchangeContext(ctx, msg, server)
		}
		if err != nil {
			lastErr = err
			continue
		}
		if resp == nil {
			lastErr = fmt.Errorf("respons DNS kosong dari %s", server)
			continue
		}

		switch resp.Rcode {
		case dns.RcodeSuccess, dns.RcodeNameError:
			return resp, nil
		default:
			lastErr = fmt.Errorf("server DNS %s mengembalikan kode error %s", server, dns.RcodeToString[resp.Rcode])
		}
	}

	if lastErr == nil {
		lastErr = errors.New("tidak ada server DNS yang dapat dihubungi")
	}
	return nil, fmt.Errorf("kueri DNS gagal untuk %s: %w", name, lastErr)
}

// LookupA mencari seluruh record IPv4 (A) untuk hostname yang diberikan.
func (r *MiekgResolver) LookupA(ctx context.Context, host string) ([]net.IP, error) {
	clean := strings.TrimSpace(host)
	if clean == "" {
		return nil, errors.New("hostname untuk lookup A tidak boleh kosong")
	}

	resp, err := r.exchange(ctx, clean, dns.TypeA)
	if err != nil {
		return nil, err
	}

	ips := make([]net.IP, 0, len(resp.Answer))
	for _, ans := range resp.Answer {
		if rec, ok := ans.(*dns.A); ok && rec.A != nil {
			ipCopy := make(net.IP, len(rec.A))
			copy(ipCopy, rec.A)
			ips = append(ips, ipCopy)
		}
	}
	return ips, nil
}

// LookupMX mencari record MX domain, menghapus titik akhir, dan mengurutkannya berdasarkan prioritas.
func (r *MiekgResolver) LookupMX(ctx context.Context, domain string) ([]MXRecord, error) {
	clean := strings.TrimSpace(domain)
	if clean == "" {
		return nil, errors.New("domain untuk lookup MX tidak boleh kosong")
	}

	resp, err := r.exchange(ctx, clean, dns.TypeMX)
	if err != nil {
		return nil, err
	}

	records := make([]MXRecord, 0, len(resp.Answer))
	for _, ans := range resp.Answer {
		if rec, ok := ans.(*dns.MX); ok {
			records = append(records, MXRecord{
				Host:     strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rec.Mx)), "."),
				Priority: rec.Preference,
			})
		}
	}

	sort.Slice(records, func(i, j int) bool {
		if records[i].Priority != records[j].Priority {
			return records[i].Priority < records[j].Priority
		}
		return records[i].Host < records[j].Host
	})
	return records, nil
}

// LookupTXT mencari record TXT dan menggabungkan potongan multi-string dalam satu record sesuai RFC 1035.
func (r *MiekgResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return nil, errors.New("nama record untuk lookup TXT tidak boleh kosong")
	}

	resp, err := r.exchange(ctx, clean, dns.TypeTXT)
	if err != nil {
		return nil, err
	}

	records := make([]string, 0, len(resp.Answer))
	for _, ans := range resp.Answer {
		if rec, ok := ans.(*dns.TXT); ok {
			records = append(records, strings.Join(rec.Txt, ""))
		}
	}
	return records, nil
}

// LookupPTR mencari record reverse DNS (PTR) untuk alamat IP dan menghapus titik akhir FQDN.
func (r *MiekgResolver) LookupPTR(ctx context.Context, ip string) ([]string, error) {
	arpa, err := dns.ReverseAddr(strings.TrimSpace(ip))
	if err != nil {
		return nil, fmt.Errorf("alamat IP tidak valid untuk lookup PTR: %w", err)
	}

	resp, err := r.exchange(ctx, arpa, dns.TypePTR)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(resp.Answer))
	for _, ans := range resp.Answer {
		if rec, ok := ans.(*dns.PTR); ok {
			names = append(names, strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rec.Ptr)), "."))
		}
	}
	return names, nil
}

// DefaultPort25Probe menguji konektivitas TCP keluar ke port 25 memakai tujuan konstan agar bebas SSRF.
func DefaultPort25Probe(ctx context.Context) (bool, string) {
	dialer := net.Dialer{Timeout: port25DialTimeout}
	var lastErr error

	// Target fixed konstan agar tidak pernah menerima input pengguna
	for _, target := range [2]string{"aspmx.l.google.com:25", "mx1.cloudflare.net:25"} {
		dialCtx, cancel := context.WithTimeout(ctx, port25DialTimeout)
		conn, err := dialer.DialContext(dialCtx, "tcp", target)
		cancel()
		if err == nil {
			_ = conn.Close()
			return true, fmt.Sprintf("Port 25 keluar terbuka (berhasil terhubung ke %s)", target)
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}

	if lastErr != nil {
		return false, fmt.Sprintf("Port 25 keluar tampak terblokir atau tidak terjangkau: %v", lastErr)
	}
	return false, "Port 25 keluar tidak dapat diuji"
}

// isCloudflareAnycastIP memeriksa apakah alamat IP berada pada rentang Anycast proxy Cloudflare (IPv4/IPv6).
func isCloudflareAnycastIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, ipNet := range parsedCloudflareCIDRs {
		if ipNet.Contains(ip) {
			return true
		}
	}
	return false
}

// findSPFRecords menyaring seluruh record TXT yang diawali token versi v=spf1.
func findSPFRecords(txtRecords []string) []string {
	matches := make([]string, 0, 1)
	for _, raw := range txtRecords {
		trimmed := strings.TrimSpace(raw)
		lower := strings.ToLower(trimmed)
		if lower == "v=spf1" || strings.HasPrefix(lower, "v=spf1 ") || strings.HasPrefix(lower, "v=spf1\t") {
			matches = append(matches, trimmed)
		}
	}
	return matches
}

// spfTraversalResult menyimpan record SPF puncak, seluruh record hasil include/redirect, dan record terminal redirect.
type spfTraversalResult struct {
	apexRecord     string
	terminalRecord string
	allRecords     []string
	lookups        int
}

// hasAllMechanism memeriksa apakah satu record SPF memuat mekanisme 'all' dengan atau tanpa qualifier.
func hasAllMechanism(record string) bool {
	for _, field := range strings.Fields(record) {
		tok := strings.ToLower(field)
		if len(tok) == 4 && (tok[0] == '+' || tok[0] == '-' || tok[0] == '~' || tok[0] == '?') {
			tok = tok[1:]
		}
		if tok == "all" {
			return true
		}
	}
	return false
}

// inspectSPFLive menelusuri seluruh pohon include/redirect SPF dan mengembalikan ringkasan record serta total lookup.
func inspectSPFLive(ctx context.Context, resolver DNSResolver, domain string) (spfTraversalResult, error) {
	var result spfTraversalResult
	if resolver == nil {
		return result, errors.New("resolver DNS tidak boleh nil")
	}

	root := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if root == "" {
		return result, errors.New("domain SPF tidak boleh kosong")
	}

	inStack := make(map[string]struct{}, 8)
	cycleFound := ""
	err := walkSPFLookups(ctx, resolver, root, &result, inStack, 0, true, &cycleFound)
	if err != nil {
		return result, err
	}
	if cycleFound != "" {
		return result, fmt.Errorf("%w pada domain %s", errSPFCycle, cycleFound)
	}
	return result, nil
}

// CountSPFLookupsLive menghitung total lookup DNS SPF secara rekursif mengikuti include dan redirect.
// Perhitungan dihentikan pada batas maxSPFLookupCap serta dilengkapi deteksi siklus untuk mencegah DoS.
func CountSPFLookupsLive(ctx context.Context, resolver DNSResolver, domain string) (spfRecord string, lookups int, err error) {
	result, err := inspectSPFLive(ctx, resolver, domain)
	return result.apexRecord, result.lookups, err
}

// walkSPFLookups menelusuri pohon include/redirect SPF dengan deteksi siklus aktif dan batas jumlah lookup.
func walkSPFLookups(
	ctx context.Context,
	resolver DNSResolver,
	domain string,
	result *spfTraversalResult,
	inStack map[string]struct{},
	depth int,
	isRedirectChain bool,
	cycleFound *string,
) error {
	if depth > maxSPFDepth || result.lookups >= maxSPFLookupCap {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	if _, active := inStack[domain]; active {
		if *cycleFound == "" {
			*cycleFound = domain
		}
		return nil
	}

	txts, err := resolver.LookupTXT(ctx, domain)
	if err != nil {
		return fmt.Errorf("gagal membaca record TXT SPF untuk %s: %w", domain, err)
	}

	matches := findSPFRecords(txts)
	if len(matches) == 0 {
		return fmt.Errorf("%w pada %s", errSPFNotFound, domain)
	}
	if len(matches) > 1 {
		if depth == 0 {
			result.apexRecord = matches[0]
			result.terminalRecord = matches[0]
		}
		return fmt.Errorf("%w pada %s", errMultipleSPF, domain)
	}

	record := matches[0]
	if depth == 0 {
		result.apexRecord = record
		result.terminalRecord = record
	} else if isRedirectChain {
		result.terminalRecord = record
	}
	result.allRecords = append(result.allRecords, record)

	inStack[domain] = struct{}{}
	defer delete(inStack, domain)

	recordHasAll := hasAllMechanism(record)

	for _, field := range strings.Fields(record) {
		if result.lookups >= maxSPFLookupCap {
			break
		}

		tok := strings.ToLower(field)
		if tok == "" || tok == "v=spf1" {
			continue
		}

		// Qualifier hanya berlaku pada mekanisme, bukan modifier redirect=
		isRedirect := strings.HasPrefix(tok, "redirect=")
		if !isRedirect && len(tok) > 1 {
			switch tok[0] {
			case '+', '-', '~', '?':
				tok = tok[1:]
			}
		}

		switch {
		case strings.HasPrefix(tok, "include:"):
			result.lookups++
			target := strings.TrimSuffix(strings.TrimPrefix(tok, "include:"), ".")
			if result.lookups >= maxSPFLookupCap || target == "" || strings.Contains(target, "%") {
				continue
			}
			if _, active := inStack[target]; active {
				if *cycleFound == "" {
					*cycleFound = target
				}
				continue
			}
			if err := walkSPFLookups(ctx, resolver, target, result, inStack, depth+1, false, cycleFound); err != nil {
				return err
			}

		case strings.HasPrefix(tok, "redirect="):
			result.lookups++
			target := strings.TrimSuffix(strings.TrimPrefix(tok, "redirect="), ".")
			if result.lookups >= maxSPFLookupCap || target == "" || strings.Contains(target, "%") {
				continue
			}
			if _, active := inStack[target]; active {
				if *cycleFound == "" {
					*cycleFound = target
				}
				continue
			}
			// Sesuai RFC 7208 §6.1, modifier redirect hanya menentukan kebijakan terminal bila record ini tidak memiliki 'all'
			followAsRedirect := isRedirectChain && !recordHasAll
			if err := walkSPFLookups(ctx, resolver, target, result, inStack, depth+1, followAsRedirect, cycleFound); err != nil {
				return err
			}

		case tok == "a", strings.HasPrefix(tok, "a:"), strings.HasPrefix(tok, "a/"),
			tok == "mx", strings.HasPrefix(tok, "mx:"), strings.HasPrefix(tok, "mx/"),
			tok == "ptr", strings.HasPrefix(tok, "ptr:"),
			strings.HasPrefix(tok, "exists:"):
			result.lookups++
		}
	}

	return nil
}

// anySPFRecordCoversServer memeriksa cakupan server di seluruh record SPF yang dilalui rantai include/redirect.
func anySPFRecordCoversServer(records []string, serverIP string) bool {
	for _, rec := range records {
		if spfCoversServer(rec, serverIP) {
			return true
		}
	}
	return false
}

// spfCoversServer memeriksa apakah record SPF mengizinkan server lewat mekanisme IP, mx, atau a.
func spfCoversServer(spfRecord, serverIP string) bool {
	targetIP := net.ParseIP(strings.TrimSpace(serverIP))
	for _, field := range strings.Fields(spfRecord) {
		tok := strings.ToLower(field)
		if len(tok) > 1 {
			switch tok[0] {
			case '+', '-', '~', '?':
				// Qualifier '-' atau '~' tidak boleh dianggap mengizinkan server
				if tok[0] != '+' {
					continue
				}
				tok = tok[1:]
			}
		}

		if tok == "mx" || strings.HasPrefix(tok, "mx:") || strings.HasPrefix(tok, "mx/") ||
			tok == "a" || strings.HasPrefix(tok, "a:") || strings.HasPrefix(tok, "a/") {
			return true
		}

		if strings.HasPrefix(tok, "ip4:") || strings.HasPrefix(tok, "ip6:") {
			rawVal := tok[4:]
			if targetIP == nil {
				return true
			}
			if strings.Contains(rawVal, "/") {
				if _, ipNet, err := net.ParseCIDR(rawVal); err == nil && ipNet.Contains(targetIP) {
					return true
				}
			} else if ip := net.ParseIP(rawVal); ip != nil && ip.Equal(targetIP) {
				return true
			}
		}
	}
	return false
}

// parseTagValueRecord mengurai record DNS berbentuk key=value yang dipisahkan tanda titik koma (;).
func parseTagValueRecord(raw string) map[string]string {
	tags := make(map[string]string)
	for _, part := range strings.Split(raw, ";") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		if key != "" {
			tags[key] = val
		}
	}
	return tags
}

// compactWhitespace menghapus seluruh karakter spasi, tab, CR, dan LF dari kunci publik Base64 DKIM.
func compactWhitespace(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// isDKIMTagRecord mendeteksi format record tag=value DKIM tanpa terkecoh padding '=' pada kunci Base64 mentah.
func isDKIMTagRecord(trimmed string) bool {
	if strings.Contains(trimmed, ";") {
		return true
	}
	for _, field := range strings.Fields(strings.ToLower(trimmed)) {
		if strings.HasPrefix(field, "v=") || strings.HasPrefix(field, "k=") || strings.HasPrefix(field, "p=") {
			return true
		}
	}
	return false
}

// extractExpectedDKIMKey menerima nilai kunci publik mentah maupun record DKIM penuh dan menormalkannya.
func extractExpectedDKIMKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if isDKIMTagRecord(trimmed) {
		tags := parseTagValueRecord(trimmed)
		return compactWhitespace(tags["p"])
	}
	return compactWhitespace(trimmed)
}

// isSpamhausErrorCode mendeteksi kode respons error/rate-limit Spamhaus (127.255.255.*) agar tidak dianggap listing.
func isSpamhausErrorCode(ip4 net.IP) bool {
	return ip4 != nil && ip4[0] == 127 && ip4[1] == 255 && ip4[2] == 255
}

// computeGrade mengonversi skor numerik 0..100 menjadi nilai huruf A..F.
func computeGrade(score int) string {
	switch {
	case score >= 90:
		return "A"
	case score >= 75:
		return "B"
	case score >= 60:
		return "C"
	case score >= 40:
		return "D"
	default:
		return "F"
	}
}

type checkSlotResult struct {
	item        HealthCheckItem
	suggestions []string
	spfLookups  int
	penalty     int
}

// CheckDomainHealth menjalankan seluruh pemeriksaan DNS, autentikasi email, reputasi IP, dan port 25 secara paralel.
func CheckDomainHealth(ctx context.Context, opts HealthCheckOptions) HealthReport {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	report := HealthReport{
		Domain:      strings.TrimSuffix(strings.ToLower(strings.TrimSpace(opts.Domain)), "."),
		ServerIP:    strings.TrimSpace(opts.ServerIP),
		Grade:       "F",
		Checks:      make([]HealthCheckItem, 0, 9),
		Suggestions: make([]string, 0),
		CheckedAt:   nowFn().UTC().Unix(),
	}

	domain, err := NormalizeDomain(opts.Domain)
	if err != nil {
		report.Checks = append(report.Checks, HealthCheckItem{
			Key:       "domain",
			Label:     "Validasi Domain",
			Status:    "fail",
			Detail:    fmt.Sprintf("Domain tidak valid: %v", err),
			Observed:  opts.Domain,
			Points:    0,
			MaxPoints: 100,
		})
		report.Suggestions = append(report.Suggestions, "Pastikan nama domain berformat FQDN valid tanpa spasi atau karakter khusus.")
		return report
	}
	report.Domain = domain

	resolver := opts.Resolver
	if resolver == nil {
		resolver = NewMiekgResolver(nil, defaultDNSTimeout)
	}

	mailHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(opts.MailHost)), ".")
	if mailHost == "" {
		mailHost = "mail." + domain
	}
	webmailHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(opts.WebmailHost)), ".")
	if webmailHost == "" {
		webmailHost = "webmail." + domain
	}
	serverHostname := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(opts.ServerHostname)), ".")
	selector := strings.ToLower(strings.TrimSpace(opts.DKIMSelector))
	serverIP := report.ServerIP
	expectedIP := net.ParseIP(serverIP)

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultHealthCheckTimeout
	}

	// Slot tetap menjamin urutan hasil deterministik tanpa mutex saat seluruh goroutine selesai
	const (
		slotAMail = iota
		slotAWebmail
		slotMX
		slotSPF
		slotDKIM
		slotDMARC
		slotPTR
		slotDNSBL
		slotPort25
		slotCount
	)
	slots := make([]checkSlotResult, slotCount)

	var wg sync.WaitGroup
	runCheck := func(idx int, fn func(checkCtx context.Context) checkSlotResult) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			checkCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			slots[idx] = fn(checkCtx)
		}()
	}

	runCheck(slotAMail, func(checkCtx context.Context) checkSlotResult {
		return checkAMail(checkCtx, resolver, mailHost, serverIP, expectedIP)
	})
	runCheck(slotAWebmail, func(checkCtx context.Context) checkSlotResult {
		return checkAWebmail(checkCtx, resolver, webmailHost, opts.WebmailEnabled)
	})
	runCheck(slotMX, func(checkCtx context.Context) checkSlotResult {
		return checkMX(checkCtx, resolver, domain, mailHost)
	})
	runCheck(slotSPF, func(checkCtx context.Context) checkSlotResult {
		return checkSPF(checkCtx, resolver, domain, serverIP)
	})
	runCheck(slotDKIM, func(checkCtx context.Context) checkSlotResult {
		return checkDKIM(checkCtx, resolver, domain, selector, opts.DKIMPublicKey)
	})
	runCheck(slotDMARC, func(checkCtx context.Context) checkSlotResult {
		return checkDMARC(checkCtx, resolver, domain)
	})
	runCheck(slotPTR, func(checkCtx context.Context) checkSlotResult {
		return checkPTR(checkCtx, resolver, serverIP, mailHost, serverHostname)
	})
	runCheck(slotDNSBL, func(checkCtx context.Context) checkSlotResult {
		return checkDNSBL(checkCtx, resolver, serverIP)
	})
	runCheck(slotPort25, func(checkCtx context.Context) checkSlotResult {
		return checkPort25(checkCtx, opts.CheckPort25, opts.Port25Probe)
	})

	wg.Wait()

	totalEarned := 0
	totalMax := 0
	totalPenalty := 0
	for _, s := range slots {
		report.Checks = append(report.Checks, s.item)
		report.Suggestions = append(report.Suggestions, s.suggestions...)
		if s.item.Status != "skip" && s.item.MaxPoints > 0 {
			totalEarned += s.item.Points
			totalMax += s.item.MaxPoints
		}
		if s.penalty > 0 {
			totalPenalty += s.penalty
		}
	}
	report.SPFLookups = slots[slotSPF].spfLookups

	score := 0
	if totalMax > 0 {
		score = int(math.Round(float64(totalEarned) * 100.0 / float64(totalMax)))
	}
	score -= totalPenalty
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}

	report.Score = score
	report.Grade = computeGrade(score)
	return report
}

// checkAMail memeriksa record A mail host, kesesuaian IP server, dan menolak IP proxy Cloudflare.
func checkAMail(ctx context.Context, resolver DNSResolver, mailHost, serverIP string, expectedIP net.IP) checkSlotResult {
	const maxPts = 15
	item := HealthCheckItem{
		Key:       "a_mail",
		Label:     "A Record Mail Server",
		Expected:  serverIP,
		MaxPoints: maxPts,
	}

	ips, err := resolver.LookupA(ctx, mailHost)
	if err != nil {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Gagal meresolusi record A untuk %s: %v", mailHost, err)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Tambahkan record A untuk %s yang mengarah langsung ke IP server (non-proxied / DNS Only).", mailHost)},
		}
	}
	if len(ips) == 0 {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Record A untuk %s tidak ditemukan", mailHost)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Buat record A untuk %s yang mengarah langsung ke IP server tanpa proxy Cloudflare.", mailHost)},
		}
	}

	observed := make([]string, 0, len(ips))
	proxied := false
	matched := expectedIP == nil
	for _, ip := range ips {
		observed = append(observed, ip.String())
		if isCloudflareAnycastIP(ip) {
			proxied = true
		}
		if expectedIP != nil && ip.Equal(expectedIP) {
			matched = true
		}
	}
	item.Observed = strings.Join(observed, ", ")

	if proxied {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("%s mengarah ke IP proxy Anycast Cloudflare (%s) sehingga trafik SMTP/IMAP akan terputus", mailHost, item.Observed)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Ubah status proxy record A %s di Cloudflare menjadi DNS Only (non-proxied / awan abu-abu) agar SMTP dan IMAP berjalan normal.", mailHost)},
		}
	}

	if !matched {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Record A %s mengarah ke %s, tidak cocok dengan IP server %s", mailHost, item.Observed, serverIP)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Perbarui record A %s agar mengarah ke %s (non-proxied).", mailHost, serverIP)},
		}
	}

	item.Status = "pass"
	item.Points = maxPts
	if expectedIP != nil {
		item.Detail = fmt.Sprintf("%s mengarah langsung ke IP server %s tanpa proxy Cloudflare", mailHost, serverIP)
	} else {
		item.Detail = fmt.Sprintf("%s teresolusi ke %s tanpa proxy Cloudflare", mailHost, item.Observed)
	}
	return checkSlotResult{item: item}
}

// checkAWebmail memeriksa apakah subdomain portal webmail dapat diresolusi jika fitur webmail diaktifkan.
func checkAWebmail(ctx context.Context, resolver DNSResolver, webmailHost string, enabled bool) checkSlotResult {
	const maxPts = 5
	item := HealthCheckItem{
		Key:   "a_webmail",
		Label: "A Record Webmail",
	}

	if !enabled {
		item.Status = "skip"
		item.Detail = "Portal webmail dinonaktifkan untuk domain ini"
		return checkSlotResult{item: item}
	}
	item.MaxPoints = maxPts

	ips, err := resolver.LookupA(ctx, webmailHost)
	if err != nil {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Gagal meresolusi record A untuk %s: %v", webmailHost, err)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Tambahkan record A untuk %s agar portal webmail dapat diakses.", webmailHost)},
		}
	}
	if len(ips) == 0 {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Record A untuk %s tidak ditemukan", webmailHost)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Buat record A untuk %s yang mengarah ke IP VPS portal webmail.", webmailHost)},
		}
	}

	observed := make([]string, 0, len(ips))
	for _, ip := range ips {
		observed = append(observed, ip.String())
	}
	item.Observed = strings.Join(observed, ", ")
	item.Status = "pass"
	item.Points = maxPts
	item.Detail = fmt.Sprintf("%s teresolusi ke %s", webmailHost, item.Observed)
	return checkSlotResult{item: item}
}

// checkMX memeriksa apakah record MX domain mengarah ke mailHost yang dikonfigurasi.
func checkMX(ctx context.Context, resolver DNSResolver, domain, mailHost string) checkSlotResult {
	const maxPts = 20
	item := HealthCheckItem{
		Key:       "mx",
		Label:     "MX Record",
		Expected:  mailHost,
		MaxPoints: maxPts,
	}

	records, err := resolver.LookupMX(ctx, domain)
	if err != nil {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Gagal membaca record MX untuk %s: %v", domain, err)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Tambahkan record MX pada %s yang mengarah ke %s dengan prioritas 10.", domain, mailHost)},
		}
	}
	if len(records) == 0 {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Record MX untuk %s tidak ditemukan", domain)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Buat record MX pada %s yang mengarah ke %s (prioritas 10).", domain, mailHost)},
		}
	}

	observed := make([]string, 0, len(records))
	found := false
	for _, rec := range records {
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rec.Host)), ".")
		observed = append(observed, fmt.Sprintf("%d %s", rec.Priority, host))
		if host == mailHost {
			found = true
		}
	}
	item.Observed = strings.Join(observed, ", ")

	if !found {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Record MX domain tidak memuat %s", mailHost)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Arahkan record MX %s ke %s dengan prioritas 10.", domain, mailHost)},
		}
	}

	item.Status = "pass"
	item.Points = maxPts
	item.Detail = fmt.Sprintf("Record MX valid dan mengarah ke %s", mailHost)
	return checkSlotResult{item: item}
}

// checkSPF memvalidasi keunikan record SPF, batas lookup rekursif RFC 7208, cakupan server, dan akhiran kebijakan.
func checkSPF(ctx context.Context, resolver DNSResolver, domain, serverIP string) checkSlotResult {
	const maxPts = 20
	item := HealthCheckItem{
		Key:       "spf",
		Label:     "SPF Record",
		Expected:  "Satu record v=spf1 valid (<=10 lookup) diakhiri ~all atau -all",
		MaxPoints: maxPts,
	}

	spfResult, err := inspectSPFLive(ctx, resolver, domain)
	item.Observed = spfResult.apexRecord
	res := checkSlotResult{spfLookups: spfResult.lookups}

	if err != nil {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Pemeriksaan SPF gagal (%d lookup): %v", spfResult.lookups, err)
		res.item = item
		switch {
		case errors.Is(err, errMultipleSPF):
			res.suggestions = []string{fmt.Sprintf("Gabungkan seluruh record TXT v=spf1 pada %s menjadi tepat satu record SPF.", domain)}
		case errors.Is(err, errSPFCycle):
			res.suggestions = []string{"Hapus siklus rekursif include atau redirect pada konfigurasi DNS SPF."}
		case errors.Is(err, errSPFNotFound):
			res.suggestions = []string{fmt.Sprintf("Tambahkan record TXT SPF pada %s (contoh: v=spf1 mx a ~all).", domain)}
		default:
			res.suggestions = []string{fmt.Sprintf("Perbaiki konfigurasi record TXT SPF pada %s dan seluruh domain include terkait.", domain)}
		}
		return res
	}

	if spfResult.lookups > maxSPFLookupsRFC {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Jumlah lookup DNS SPF rekursif (%d) melebihi batas maksimum RFC 7208 (%d)", spfResult.lookups, maxSPFLookupsRFC)
		res.item = item
		res.suggestions = []string{fmt.Sprintf("Kurangi mekanisme include/redirect SPF pada %s hingga total lookup DNS tidak lebih dari %d.", domain, maxSPFLookupsRFC)}
		return res
	}

	terminalRec := spfResult.terminalRecord
	if terminalRec == "" {
		terminalRec = spfResult.apexRecord
	}
	fields := strings.Fields(terminalRec)
	lastTok := ""
	if len(fields) > 0 {
		lastTok = strings.ToLower(fields[len(fields)-1])
	}
	if lastTok != "~all" && lastTok != "-all" {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Record SPF harus diakhiri '~all' atau '-all' (ditemukan '%s')", lastTok)
		res.item = item
		res.suggestions = []string{"Akhiri record SPF dengan '~all' (softfail) atau '-all' (hardfail) agar email spoofing ditolak."}
		return res
	}

	if !anySPFRecordCoversServer(spfResult.allRecords, serverIP) {
		item.Status = "fail"
		item.Detail = "Record SPF tidak menyertakan IP server, mekanisme mx, maupun a"
		res.item = item
		if serverIP != "" {
			res.suggestions = []string{fmt.Sprintf("Tambahkan 'ip4:%s' (atau 'ip6:' sesuai jenis IP), 'mx', atau 'a' ke record SPF domain.", serverIP)}
		} else {
			res.suggestions = []string{"Tambahkan mekanisme 'mx', 'a', atau alamat IP server ke record SPF domain."}
		}
		return res
	}

	item.Status = "pass"
	item.Points = maxPts
	item.Detail = fmt.Sprintf("SPF valid dengan %d/%d lookup DNS rekursif dan kebijakan %s", spfResult.lookups, maxSPFLookupsRFC, lastTok)
	res.item = item
	return res
}

// checkDKIM memvalidasi keberadaan record DKIM serta kecocokan kunci publik p= tanpa mempedulikan spasi.
func checkDKIM(ctx context.Context, resolver DNSResolver, domain, selector, expectedRaw string) checkSlotResult {
	const maxPts = 20
	item := HealthCheckItem{
		Key:       "dkim",
		Label:     "DKIM Record",
		MaxPoints: maxPts,
	}

	if selector == "" {
		item.Status = "fail"
		item.Detail = "Selector DKIM belum dikonfigurasi untuk domain ini"
		return checkSlotResult{
			item:        item,
			suggestions: []string{"Bangkitkan kunci DKIM dan pasang record TXT pada <selector>._domainkey." + domain + "."},
		}
	}

	dkimHost := selector + "._domainkey." + domain
	item.Expected = "v=DKIM1 dengan kunci publik aktif"
	txts, err := resolver.LookupTXT(ctx, dkimHost)
	if err != nil {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Gagal membaca record TXT DKIM pada %s: %v", dkimHost, err)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Tambahkan record TXT DKIM pada %s sesuai nilai kunci publik di panel.", dkimHost)},
		}
	}
	if len(txts) == 0 {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Record TXT DKIM pada %s tidak ditemukan", dkimHost)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Pasang record TXT DKIM pada %s agar email keluar ditandatangani secara kriptografi.", dkimHost)},
		}
	}

	var matchedTags map[string]string
	for _, rec := range txts {
		tags := parseTagValueRecord(rec)
		if strings.EqualFold(tags["v"], "DKIM1") {
			matchedTags = tags
			item.Observed = rec
			break
		}
	}
	if matchedTags == nil {
		item.Status = "fail"
		item.Observed = txts[0]
		item.Detail = fmt.Sprintf("Record TXT pada %s tidak mengandung tag v=DKIM1 yang valid", dkimHost)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Perbarui record TXT %s agar dimulai dengan 'v=DKIM1; k=rsa; p=<kunci_publik>'.", dkimHost)},
		}
	}

	observedPub := compactWhitespace(matchedTags["p"])
	if observedPub == "" {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Kunci publik (p=) pada record DKIM %s kosong atau dicabut", dkimHost)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Isi ulang tag p= pada record TXT %s dengan kunci publik DKIM yang aktif.", dkimHost)},
		}
	}

	if strings.TrimSpace(expectedRaw) != "" {
		expectedPub := extractExpectedDKIMKey(expectedRaw)
		if expectedPub == "" {
			item.Status = "fail"
			item.Detail = "Format kunci publik DKIM yang diharapkan tidak valid atau tidak memuat tag p= yang terisi"
			return checkSlotResult{
				item:        item,
				suggestions: []string{"Periksa konfigurasi kunci publik DKIM pada panel agar berisi nilai Base64 atau record v=DKIM1 dengan tag p= yang lengkap."},
			}
		}
		if observedPub != expectedPub {
			item.Status = "fail"
			item.Detail = fmt.Sprintf("Kunci publik DKIM pada %s tidak cocok dengan kunci aktif di server", dkimHost)
			return checkSlotResult{
				item:        item,
				suggestions: []string{fmt.Sprintf("Salin ulang kunci publik DKIM terbaru dari FikPanel ke record TXT %s.", dkimHost)},
			}
		}
	}

	item.Status = "pass"
	item.Points = maxPts
	item.Detail = fmt.Sprintf("Record DKIM %s valid dan cocok dengan kunci publik server", dkimHost)
	return checkSlotResult{item: item}
}

// checkDMARC memeriksa keberadaan record _dmarc serta kekuatan kebijakan p= dan alamat pelaporan rua=.
func checkDMARC(ctx context.Context, resolver DNSResolver, domain string) checkSlotResult {
	const maxPts = 15
	dmarcHost := "_dmarc." + domain
	item := HealthCheckItem{
		Key:       "dmarc",
		Label:     "DMARC Record",
		Expected:  "v=DMARC1; p=quarantine atau p=reject",
		MaxPoints: maxPts,
	}

	txts, err := resolver.LookupTXT(ctx, dmarcHost)
	if err != nil {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Gagal membaca record TXT DMARC pada %s: %v", dmarcHost, err)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Tambahkan record TXT pada %s (minimal: v=DMARC1; p=none; rua=mailto:dmarc@%s).", dmarcHost, domain)},
		}
	}

	var matchedRec string
	for _, rec := range txts {
		trimmed := strings.TrimSpace(rec)
		lower := strings.ToLower(trimmed)
		if lower == "v=dmarc1" || strings.HasPrefix(lower, "v=dmarc1;") || strings.HasPrefix(lower, "v=dmarc1 ") {
			matchedRec = trimmed
			break
		}
	}
	if matchedRec == "" {
		item.Status = "fail"
		if len(txts) > 0 {
			item.Observed = txts[0]
		}
		item.Detail = fmt.Sprintf("Record TXT DMARC (v=DMARC1) pada %s tidak ditemukan", dmarcHost)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Pasang record TXT pada %s dengan nilai 'v=DMARC1; p=quarantine; rua=mailto:dmarc@%s'.", dmarcHost, domain)},
		}
	}

	item.Observed = matchedRec
	tags := parseTagValueRecord(matchedRec)
	policy := strings.ToLower(tags["p"])
	rua := strings.TrimSpace(tags["rua"])

	switch policy {
	case "quarantine", "reject":
		item.Status = "pass"
		item.Points = maxPts
		if rua != "" {
			item.Detail = fmt.Sprintf("DMARC aktif dengan kebijakan p=%s dan pelaporan rua=%s", policy, rua)
		} else {
			item.Detail = fmt.Sprintf("DMARC aktif dengan kebijakan p=%s (tanpa rua)", policy)
		}
		return checkSlotResult{item: item}

	case "none":
		item.Status = "warn"
		item.Points = 12
		item.Detail = "DMARC masih dalam mode pemantauan (p=none)"
		return checkSlotResult{
			item:        item,
			suggestions: []string{"Setelah laporan DMARC terverifikasi bersih, tingkatkan kebijakan dari p=none ke p=quarantine atau p=reject untuk perlindungan penuh dari spoofing."},
		}

	default:
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Kebijakan DMARC (p=%s) tidak valid", policy)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Perbarui tag p= pada %s menjadi 'none', 'quarantine', atau 'reject'.", dmarcHost)},
		}
	}
}

// checkPTR memvalidasi kecocokan reverse DNS (rDNS/PTR) IP server terhadap mailHost atau hostname server.
func checkPTR(ctx context.Context, resolver DNSResolver, serverIP, mailHost, serverHostname string) checkSlotResult {
	const maxPts = 5
	item := HealthCheckItem{
		Key:   "ptr",
		Label: "Reverse DNS (PTR/rDNS)",
	}

	if serverIP == "" {
		item.Status = "skip"
		item.Detail = "IP server belum diisi sehingga pemeriksaan PTR dilewati"
		return checkSlotResult{item: item}
	}
	item.MaxPoints = maxPts
	item.Expected = mailHost
	if serverHostname != "" && serverHostname != mailHost {
		item.Expected = fmt.Sprintf("%s atau %s", mailHost, serverHostname)
	}

	ptrs, err := resolver.LookupPTR(ctx, serverIP)
	if err != nil {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Gagal membaca record PTR untuk %s: %v", serverIP, err)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Atur reverse DNS (PTR/rDNS) untuk IP %s di panel penyedia VPS agar mengarah ke %s.", serverIP, mailHost)},
		}
	}
	if len(ptrs) == 0 {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Record PTR (rDNS) untuk IP %s tidak ditemukan", serverIP)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Konfigurasikan record PTR (rDNS) IP %s pada penyedia VPS ke %s.", serverIP, mailHost)},
		}
	}

	observed := make([]string, 0, len(ptrs))
	matched := false
	for _, raw := range ptrs {
		name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
		observed = append(observed, name)
		if name == mailHost || (serverHostname != "" && name == serverHostname) {
			matched = true
		}
	}
	item.Observed = strings.Join(observed, ", ")

	if !matched {
		item.Status = "fail"
		item.Detail = fmt.Sprintf("Record PTR (%s) tidak cocok dengan %s", item.Observed, item.Expected)
		return checkSlotResult{
			item:        item,
			suggestions: []string{fmt.Sprintf("Sesuaikan record PTR (rDNS) IP %s agar cocok dengan %s atau hostname server.", serverIP, mailHost)},
		}
	}

	item.Status = "pass"
	item.Points = maxPts
	item.Detail = fmt.Sprintf("Record PTR valid (%s)", item.Observed)
	return checkSlotResult{item: item}
}

// checkDNSBL memeriksa apakah IPv4 server terdaftar di daftar hitam reputasi email utama.
// Kode error open-resolver Spamhaus (127.255.255.*) diabaikan agar tidak memicu false positive.
func checkDNSBL(ctx context.Context, resolver DNSResolver, serverIP string) checkSlotResult {
	item := HealthCheckItem{
		Key:   "dnsbl",
		Label: "Reputasi IP (DNSBL)",
	}

	ip := net.ParseIP(strings.TrimSpace(serverIP))
	ip4 := ip.To4()
	if ip4 == nil {
		item.Status = "skip"
		item.Detail = "Pemeriksaan DNSBL dilewati karena alamat IPv4 server tidak tersedia"
		return checkSlotResult{item: item}
	}

	reversed := fmt.Sprintf("%d.%d.%d.%d", ip4[3], ip4[2], ip4[1], ip4[0])
	listed := make([]string, 0)
	ignoredNotes := make([]string, 0)
	queryErrs := make([]string, 0)

	for _, zone := range dnsblZones {
		ips, err := resolver.LookupA(ctx, reversed+"."+zone)
		if err != nil {
			queryErrs = append(queryErrs, zone)
			continue
		}
		for _, respIP := range ips {
			r4 := respIP.To4()
			if r4 == nil || r4[0] != 127 {
				continue
			}
			if isSpamhausErrorCode(r4) {
				ignoredNotes = append(ignoredNotes, fmt.Sprintf("%s (%s diabaikan sebagai batas kueri/open resolver)", zone, r4.String()))
				continue
			}
			listed = append(listed, fmt.Sprintf("%s (%s)", zone, r4.String()))
		}
	}

	if len(listed) > 0 {
		item.Status = "fail"
		item.Observed = strings.Join(listed, ", ")
		item.Detail = fmt.Sprintf("IP server %s terdaftar di daftar hitam DNSBL: %s", ip4.String(), item.Observed)
		return checkSlotResult{
			item:    item,
			penalty: dnsblPenaltyPoints,
			suggestions: []string{
				fmt.Sprintf("Ajukan penghapusan (delisting) IP %s pada blacklist terkait (%s) dan periksa apakah terdapat antrean spam atau kredensial email yang disalahgunakan.", ip4.String(), item.Observed),
			},
		}
	}

	item.Status = "pass"
	notes := make([]string, 0, len(ignoredNotes)+1)
	notes = append(notes, ignoredNotes...)
	if len(queryErrs) > 0 {
		notes = append(notes, fmt.Sprintf("gagal menghubungi: %s", strings.Join(queryErrs, ", ")))
	}
	if len(notes) > 0 {
		item.Detail = fmt.Sprintf("IP server %s tidak terdaftar di DNSBL (%s)", ip4.String(), strings.Join(notes, "; "))
	} else {
		item.Detail = fmt.Sprintf("IP server %s bersih dari seluruh daftar hitam DNSBL yang diperiksa", ip4.String())
	}
	return checkSlotResult{item: item}
}

// checkPort25 menjalankan pemeriksaan informasional konektivitas TCP keluar ke port 25 bila diaktifkan.
func checkPort25(ctx context.Context, enabled bool, prober Port25Prober) checkSlotResult {
	item := HealthCheckItem{
		Key:   "port25",
		Label: "Konektivitas Port 25 Keluar",
	}

	if !enabled {
		item.Status = "skip"
		item.Detail = "Pemeriksaan port 25 keluar dilewati"
		return checkSlotResult{item: item}
	}

	if prober == nil {
		prober = DefaultPort25Probe
	}

	open, detail := prober(ctx)
	item.Detail = detail
	if open {
		item.Status = "pass"
		return checkSlotResult{item: item}
	}

	item.Status = "warn"
	return checkSlotResult{
		item: item,
		suggestions: []string{
			"Port 25 keluar tampak diblokir oleh penyedia VPS. Ajukan pembukaan port 25 atau konfigurasikan SMTP Relay (misalnya Brevo, Resend, Mailgun, atau Amazon SES).",
		},
	}
}
