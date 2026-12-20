package mailserver

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// fakeDNSResolver menyediakan resolver in-memory untuk pengujian deterministik tanpa jaringan eksternal.
type fakeDNSResolver struct {
	aRecords   map[string][]net.IP
	mxRecords  map[string][]MXRecord
	txtRecords map[string][]string
	ptrRecords map[string][]string
	errByHost  map[string]error
}

func newFakeDNSResolver() *fakeDNSResolver {
	return &fakeDNSResolver{
		aRecords:   make(map[string][]net.IP),
		mxRecords:  make(map[string][]MXRecord),
		txtRecords: make(map[string][]string),
		ptrRecords: make(map[string][]string),
		errByHost:  make(map[string]error),
	}
}

func normalizeKey(s string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
}

func (f *fakeDNSResolver) LookupA(_ context.Context, host string) ([]net.IP, error) {
	k := normalizeKey(host)
	if err, ok := f.errByHost[k]; ok {
		return nil, err
	}
	return f.aRecords[k], nil
}

func (f *fakeDNSResolver) LookupMX(_ context.Context, domain string) ([]MXRecord, error) {
	k := normalizeKey(domain)
	if err, ok := f.errByHost[k]; ok {
		return nil, err
	}
	return f.mxRecords[k], nil
}

func (f *fakeDNSResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	k := normalizeKey(name)
	if err, ok := f.errByHost[k]; ok {
		return nil, err
	}
	return f.txtRecords[k], nil
}

func (f *fakeDNSResolver) LookupPTR(_ context.Context, ip string) ([]string, error) {
	k := strings.TrimSpace(ip)
	if err, ok := f.errByHost[k]; ok {
		return nil, err
	}
	return f.ptrRecords[k], nil
}

// findCheck mencari item hasil pemeriksaan berdasarkan key.
func findCheck(t *testing.T, report HealthReport, key string) HealthCheckItem {
	t.Helper()
	for _, c := range report.Checks {
		if c.Key == key {
			return c
		}
	}
	t.Fatalf("item pemeriksaan %q tidak ditemukan dalam laporan", key)
	return HealthCheckItem{}
}

// buildPerfectFixture menyusun fixture DNS lengkap untuk skenario domain sempurna.
func buildPerfectFixture() (*fakeDNSResolver, HealthCheckOptions) {
	const (
		domain   = "example.com"
		serverIP = "203.0.113.10"
		selector = "fp202612"
	)
	pubKey := strings.Repeat("MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A", 8)

	res := newFakeDNSResolver()
	res.aRecords["mail."+domain] = []net.IP{net.ParseIP(serverIP)}
	res.aRecords["webmail."+domain] = []net.IP{net.ParseIP(serverIP)}
	res.mxRecords[domain] = []MXRecord{{Host: "mail." + domain, Priority: 10}}
	res.txtRecords[domain] = []string{"v=spf1 mx a ip4:" + serverIP + " -all"}
	res.txtRecords[selector+"._domainkey."+domain] = []string{"v=DKIM1; k=rsa; p=" + pubKey}
	res.txtRecords["_dmarc."+domain] = []string{"v=DMARC1; p=reject; adkim=s; aspf=s; pct=100; rua=mailto:dmarc@" + domain}
	res.ptrRecords[serverIP] = []string{"mail." + domain + "."}

	opts := HealthCheckOptions{
		Domain:         domain,
		MailHost:       "mail." + domain,
		WebmailHost:    "webmail." + domain,
		ServerIP:       serverIP,
		ServerHostname: "vps1.example.com",
		DKIMSelector:   selector,
		DKIMPublicKey:  pubKey,
		WebmailEnabled: true,
		CheckPort25:    true,
		Resolver:       res,
		Port25Probe: func(context.Context) (bool, string) {
			return true, "Port 25 keluar terbuka"
		},
		Now: func() time.Time {
			return time.Unix(1766188800, 0)
		},
	}
	return res, opts
}

func TestHealthCheckPerfectDomain(t *testing.T) {
	_, opts := buildPerfectFixture()

	report := CheckDomainHealth(context.Background(), opts)
	if report.Score != 100 || report.Grade != "A" {
		t.Fatalf("mengharapkan skor 100 grade A, dapat skor %d grade %s (%+v)", report.Score, report.Grade, report.Checks)
	}
	if report.SPFLookups != 2 {
		t.Fatalf("mengharapkan 2 lookup SPF, dapat %d", report.SPFLookups)
	}
	if report.CheckedAt != 1766188800 {
		t.Fatalf("CheckedAt tidak sesuai: %d", report.CheckedAt)
	}
	if len(report.Suggestions) != 0 {
		t.Fatalf("domain sempurna tidak seharusnya memiliki saran, dapat: %v", report.Suggestions)
	}
	for _, c := range report.Checks {
		if c.Status != "pass" {
			t.Fatalf("pemeriksaan %q mengharapkan status 'pass', dapat %q (detail: %s)", c.Key, c.Status, c.Detail)
		}
	}
}

func TestHealthCheckScoreRedistributionOnSkip(t *testing.T) {
	res, opts := buildPerfectFixture()
	opts.ServerIP = ""
	opts.WebmailEnabled = false
	opts.CheckPort25 = false
	res.txtRecords[opts.Domain] = []string{"v=spf1 mx a ~all"}

	report := CheckDomainHealth(context.Background(), opts)
	if report.Score != 100 || report.Grade != "A" {
		t.Fatalf("skor seharusnya diredistribusi menjadi 100/A saat PTR & webmail di-skip, dapat %d/%s", report.Score, report.Grade)
	}
	if findCheck(t, report, "a_webmail").Status != "skip" {
		t.Fatal("a_webmail seharusnya berstatus skip")
	}
	if findCheck(t, report, "ptr").Status != "skip" {
		t.Fatal("ptr seharusnya berstatus skip saat ServerIP kosong")
	}
	if findCheck(t, report, "dnsbl").Status != "skip" {
		t.Fatal("dnsbl seharusnya berstatus skip saat ServerIP kosong")
	}
	if findCheck(t, report, "port25").Status != "skip" {
		t.Fatal("port25 seharusnya berstatus skip saat CheckPort25 false")
	}
}

func TestHealthCheckCloudflareProxiedMail(t *testing.T) {
	res, opts := buildPerfectFixture()
	res.aRecords["mail.example.com"] = []net.IP{net.ParseIP("104.21.10.5")}

	report := CheckDomainHealth(context.Background(), opts)
	aMail := findCheck(t, report, "a_mail")
	if aMail.Status != "fail" {
		t.Fatalf("a_mail seharusnya fail saat diproxy Cloudflare, dapat %q", aMail.Status)
	}
	if !strings.Contains(strings.ToLower(aMail.Detail), "cloudflare") {
		t.Fatalf("detail a_mail harus menyebut Cloudflare, dapat: %s", aMail.Detail)
	}
	joinedSuggestions := strings.ToLower(strings.Join(report.Suggestions, " "))
	if !strings.Contains(joinedSuggestions, "non-proxied") && !strings.Contains(joinedSuggestions, "dns only") {
		t.Fatalf("saran harus memuat instruksi non-proxied / DNS Only, dapat: %v", report.Suggestions)
	}
	if !isCloudflareAnycastIP(net.ParseIP("2606:4700::1")) {
		t.Fatal("rentang IPv6 Anycast Cloudflare seharusnya terdeteksi")
	}
	if isCloudflareAnycastIP(net.ParseIP("203.0.113.10")) {
		t.Fatal("IP dokumentasi non-Cloudflare tidak boleh dianggap Anycast Cloudflare")
	}
}

func TestHealthCheckRecursiveSPFAndCycle(t *testing.T) {
	t.Run("rantai include melebihi 10 lookup", func(t *testing.T) {
		res, opts := buildPerfectFixture()
		res.txtRecords["example.com"] = []string{"v=spf1 mx a include:s1.example.com -all"}
		// s1..s10 membentuk 10 include rekursif + mx + a = 12 lookup (>10)
		for i := 1; i <= 9; i++ {
			cur := "s" + string(rune('0'+i)) + ".example.com"
			next := "s" + string(rune('0'+i+1)) + ".example.com"
			res.txtRecords[cur] = []string{"v=spf1 include:" + next + " -all"}
		}
		res.txtRecords["s10.example.com"] = []string{"v=spf1 ip4:203.0.113.10 -all"}

		report := CheckDomainHealth(context.Background(), opts)
		spf := findCheck(t, report, "spf")
		if spf.Status != "fail" {
			t.Fatalf("SPF dengan >10 lookup seharusnya fail, dapat %q", spf.Status)
		}
		if report.SPFLookups != 12 {
			t.Fatalf("mengharapkan 12 lookup rekursif, dapat %d", report.SPFLookups)
		}
	})

	t.Run("deteksi siklus include dan redirect", func(t *testing.T) {
		res, opts := buildPerfectFixture()
		res.txtRecords["example.com"] = []string{"v=spf1 mx include:a.example.com -all"}
		res.txtRecords["a.example.com"] = []string{"v=spf1 redirect=b.example.com"}
		res.txtRecords["b.example.com"] = []string{"v=spf1 include:example.com -all"}

		spfRec, lookups, err := CountSPFLookupsLive(context.Background(), res, "example.com")
		if !errors.Is(err, errSPFCycle) {
			t.Fatalf("mengharapkan error siklus SPF, dapat: %v (rec=%q lookups=%d)", err, spfRec, lookups)
		}
		if lookups > maxSPFLookupCap {
			t.Fatalf("lookup SPF melebihi batas aman %d: %d", maxSPFLookupCap, lookups)
		}

		report := CheckDomainHealth(context.Background(), opts)
		if findCheck(t, report, "spf").Status != "fail" {
			t.Fatal("pemeriksaan SPF harus fail saat ditemukan siklus rekursif")
		}
	})

	t.Run("batas penghentian aman 20 lookup", func(t *testing.T) {
		res := newFakeDNSResolver()
		res.txtRecords["root.example.com"] = []string{
			"v=spf1 include:n1.example.com include:n2.example.com include:n3.example.com include:n4.example.com include:n5.example.com -all",
		}
		for i := 1; i <= 5; i++ {
			name := "n" + string(rune('0'+i)) + ".example.com"
			res.txtRecords[name] = []string{
				"v=spf1 a mx ptr:example.com exists:%{i}.example.com include:leaf.example.com -all",
			}
		}
		res.txtRecords["leaf.example.com"] = []string{"v=spf1 ip4:203.0.113.10 -all"}

		_, lookups, err := CountSPFLookupsLive(context.Background(), res, "root.example.com")
		if err != nil {
			t.Fatalf("tidak mengharapkan error pada pohon tanpa siklus, dapat: %v", err)
		}
		if lookups != maxSPFLookupCap {
			t.Fatalf("perhitungan harus berhenti aman tepat pada %d lookup, dapat %d", maxSPFLookupCap, lookups)
		}
	})

	t.Run("multiple v=spf1 record ditolak", func(t *testing.T) {
		res, opts := buildPerfectFixture()
		res.txtRecords["example.com"] = []string{
			"v=spf1 mx -all",
			"v=spf1 a -all",
		}
		report := CheckDomainHealth(context.Background(), opts)
		spf := findCheck(t, report, "spf")
		if spf.Status != "fail" {
			t.Fatalf("multiple SPF seharusnya fail, dapat %q", spf.Status)
		}
	})

	t.Run("delegasi include mencakup IP server", func(t *testing.T) {
		res, opts := buildPerfectFixture()
		res.txtRecords["example.com"] = []string{"v=spf1 include:_spf.example.com -all"}
		res.txtRecords["_spf.example.com"] = []string{"v=spf1 ip4:" + opts.ServerIP + " -all"}

		report := CheckDomainHealth(context.Background(), opts)
		spf := findCheck(t, report, "spf")
		if spf.Status != "pass" || spf.Points != 20 {
			t.Fatalf("SPF delegasi include dengan IP server di record tujuan seharusnya pass 20 poin, dapat %+v", spf)
		}
		if report.SPFLookups != 1 {
			t.Fatalf("mengharapkan 1 lookup SPF, dapat %d", report.SPFLookups)
		}
	})

	t.Run("delegasi redirect mencakup IP server dan kebijakan terminal", func(t *testing.T) {
		res, opts := buildPerfectFixture()
		res.txtRecords["example.com"] = []string{"v=spf1 redirect=_spf.example.com"}
		res.txtRecords["_spf.example.com"] = []string{"v=spf1 ip4:" + opts.ServerIP + " -all"}

		report := CheckDomainHealth(context.Background(), opts)
		spf := findCheck(t, report, "spf")
		if spf.Status != "pass" || spf.Points != 20 {
			t.Fatalf("SPF delegasi redirect dengan -all dan IP server di record tujuan seharusnya pass 20 poin, dapat %+v", spf)
		}
		if report.SPFLookups != 1 {
			t.Fatalf("mengharapkan 1 lookup SPF, dapat %d", report.SPFLookups)
		}
	})
}

func TestHealthCheckDKIMMatching(t *testing.T) {
	t.Run("cocok dengan spasi diabaikan", func(t *testing.T) {
		res, opts := buildPerfectFixture()
		opts.DKIMPublicKey = "v=DKIM1; k=rsa; p=" + opts.DKIMPublicKey
		spaced := opts.DKIMPublicKey[:40] + "   " + opts.DKIMPublicKey[40:]
		res.txtRecords["fp202612._domainkey.example.com"] = []string{spaced}

		report := CheckDomainHealth(context.Background(), opts)
		if findCheck(t, report, "dkim").Status != "pass" {
			t.Fatal("DKIM seharusnya pass saat isi p= cocok setelah mengabaikan spasi")
		}
	})

	t.Run("kunci publik tidak cocok", func(t *testing.T) {
		res, opts := buildPerfectFixture()
		res.txtRecords["fp202612._domainkey.example.com"] = []string{"v=DKIM1; k=rsa; p=KUNCIYANGSALAH123"}

		report := CheckDomainHealth(context.Background(), opts)
		dkim := findCheck(t, report, "dkim")
		if dkim.Status != "fail" || dkim.Points != 0 {
			t.Fatalf("DKIM tidak cocok seharusnya fail dengan 0 poin, dapat %+v", dkim)
		}
	})

	t.Run("kunci Base64 mentah dengan padding sama dengan", func(t *testing.T) {
		rawKey := strings.Repeat("MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A", 2) + "=="
		res, opts := buildPerfectFixture()
		opts.DKIMPublicKey = rawKey
		res.txtRecords["fp202612._domainkey.example.com"] = []string{"v=DKIM1; k=rsa; p=" + rawKey}

		report := CheckDomainHealth(context.Background(), opts)
		if findCheck(t, report, "dkim").Status != "pass" {
			t.Fatal("DKIM Base64 mentah dengan padding == seharusnya pass saat cocok")
		}

		res.txtRecords["fp202612._domainkey.example.com"] = []string{"v=DKIM1; k=rsa; p=KUNCIYANGSALAH=="}
		mismatchReport := CheckDomainHealth(context.Background(), opts)
		dkim := findCheck(t, mismatchReport, "dkim")
		if dkim.Status != "fail" || dkim.Points != 0 {
			t.Fatalf("DKIM Base64 mentah dengan padding == yang tidak cocok seharusnya fail, dapat %+v", dkim)
		}

		singlePadKey := strings.Repeat("MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A", 2) + "A="
		opts.DKIMPublicKey = singlePadKey
		res.txtRecords["fp202612._domainkey.example.com"] = []string{"v=DKIM1; k=rsa; p=" + singlePadKey}
		singlePass := CheckDomainHealth(context.Background(), opts)
		if findCheck(t, singlePass, "dkim").Status != "pass" {
			t.Fatal("DKIM Base64 mentah dengan padding = seharusnya pass saat cocok")
		}

		res.txtRecords["fp202612._domainkey.example.com"] = []string{"v=DKIM1; k=rsa; p=KUNCISALAH="}
		singleFail := CheckDomainHealth(context.Background(), opts)
		if findCheck(t, singleFail, "dkim").Status != "fail" {
			t.Fatal("DKIM Base64 mentah dengan padding = yang tidak cocok seharusnya fail")
		}
	})

	t.Run("record DKIM yang diharapkan rusak tanpa tag p gagal", func(t *testing.T) {
		_, opts := buildPerfectFixture()
		opts.DKIMPublicKey = "v=DKIM1; k=rsa"

		report := CheckDomainHealth(context.Background(), opts)
		dkim := findCheck(t, report, "dkim")
		if dkim.Status != "fail" || dkim.Points != 0 {
			t.Fatalf("expected DKIM tanpa tag p= seharusnya fail dengan 0 poin, dapat %+v", dkim)
		}
	})
}

func TestHealthCheckDMARCPolicies(t *testing.T) {
	t.Run("p=reject mendapat 15 poin", func(t *testing.T) {
		_, opts := buildPerfectFixture()
		report := CheckDomainHealth(context.Background(), opts)
		dmarc := findCheck(t, report, "dmarc")
		if dmarc.Status != "pass" || dmarc.Points != 15 {
			t.Fatalf("DMARC p=reject seharusnya pass 15 poin, dapat %+v", dmarc)
		}
	})

	t.Run("p=none mendapat 12 poin dan saran peningkatan", func(t *testing.T) {
		res, opts := buildPerfectFixture()
		res.txtRecords["_dmarc.example.com"] = []string{"v=DMARC1; p=none; rua=mailto:dmarc@example.com"}

		report := CheckDomainHealth(context.Background(), opts)
		dmarc := findCheck(t, report, "dmarc")
		if dmarc.Status != "warn" || dmarc.Points != 12 {
			t.Fatalf("DMARC p=none seharusnya warn 12 poin, dapat %+v", dmarc)
		}
		if report.Score != 97 || report.Grade != "A" {
			t.Fatalf("mengharapkan skor 97/A untuk DMARC p=none, dapat %d/%s", report.Score, report.Grade)
		}
		if len(report.Suggestions) == 0 || !strings.Contains(strings.Join(report.Suggestions, " "), "quarantine") {
			t.Fatalf("saran harus menganjurkan peningkatan ke quarantine/reject, dapat: %v", report.Suggestions)
		}
	})

	t.Run("DMARC tidak ada", func(t *testing.T) {
		res, opts := buildPerfectFixture()
		delete(res.txtRecords, "_dmarc.example.com")

		report := CheckDomainHealth(context.Background(), opts)
		dmarc := findCheck(t, report, "dmarc")
		if dmarc.Status != "fail" || dmarc.Points != 0 {
			t.Fatalf("DMARC hilang seharusnya fail 0 poin, dapat %+v", dmarc)
		}
	})
}

func TestHealthCheckDNSBLAndSpamhausErrorIgnored(t *testing.T) {
	t.Run("terdaftar 127.0.0.2 mengurangi 25 poin dan tidak negatif", func(t *testing.T) {
		res, opts := buildPerfectFixture()
		res.aRecords["10.113.0.203.zen.spamhaus.org"] = []net.IP{net.ParseIP("127.0.0.2")}

		report := CheckDomainHealth(context.Background(), opts)
		dnsbl := findCheck(t, report, "dnsbl")
		if dnsbl.Status != "fail" {
			t.Fatalf("DNSBL seharusnya fail saat terdaftar 127.0.0.2, dapat %q", dnsbl.Status)
		}
		if report.Score != 75 || report.Grade != "B" {
			t.Fatalf("penalti DNSBL 25 poin dari 100 seharusnya menghasilkan 75/B, dapat %d/%s", report.Score, report.Grade)
		}

		// Pastikan skor tidak pernah turun di bawah 0
		resFloor := newFakeDNSResolver()
		resFloor.aRecords["10.113.0.203.zen.spamhaus.org"] = []net.IP{net.ParseIP("127.0.0.2")}
		floorOpts := opts
		floorOpts.Resolver = resFloor
		floorReport := CheckDomainHealth(context.Background(), floorOpts)
		if floorReport.Score != 0 || floorReport.Grade != "F" {
			t.Fatalf("skor harus dibatasi minimum 0/F, dapat %d/%s", floorReport.Score, floorReport.Grade)
		}
	})

	t.Run("kode open-resolver Spamhaus 127.255.255.254 diabaikan", func(t *testing.T) {
		res, opts := buildPerfectFixture()
		res.aRecords["10.113.0.203.zen.spamhaus.org"] = []net.IP{net.ParseIP("127.255.255.254")}

		report := CheckDomainHealth(context.Background(), opts)
		dnsbl := findCheck(t, report, "dnsbl")
		if dnsbl.Status != "pass" {
			t.Fatalf("kode 127.255.255.254 tidak boleh dianggap listing, dapat %q (%s)", dnsbl.Status, dnsbl.Detail)
		}
		if report.Score != 100 || report.Grade != "A" {
			t.Fatalf("skor harus tetap 100/A saat Spamhaus mengembalikan kode error kueri, dapat %d/%s", report.Score, report.Grade)
		}
	})
}

func TestHealthCheckPort25WarningAndHostFallback(t *testing.T) {
	res, opts := buildPerfectFixture()
	res.ptrRecords["203.0.113.10"] = []string{"vps1.example.com."}
	opts.Port25Probe = func(context.Context) (bool, string) {
		return false, "koneksi port 25 timeout"
	}

	report := CheckDomainHealth(context.Background(), opts)
	if findCheck(t, report, "ptr").Status != "pass" {
		t.Fatal("PTR seharusnya pass saat cocok dengan ServerHostname")
	}
	p25 := findCheck(t, report, "port25")
	if p25.Status != "warn" {
		t.Fatalf("port25 tertutup seharusnya berstatus warn, dapat %q", p25.Status)
	}
	if !strings.Contains(strings.Join(report.Suggestions, " "), "SMTP Relay") {
		t.Fatalf("saran port 25 terblokir harus menyarankan SMTP Relay, dapat: %v", report.Suggestions)
	}
	if report.Score != 100 {
		t.Fatalf("port25 bersifat informasional sehingga skor harus tetap 100, dapat %d", report.Score)
	}
}

func TestMiekgResolverLocalUDPServer(t *testing.T) {
	const (
		domain   = "local.test"
		serverIP = "203.0.113.42"
		selector = "fp202612"
	)
	chunk1 := "v=DKIM1; k=rsa; p=" + strings.Repeat("A", 237)
	chunk2 := strings.Repeat("B", 160)
	fullDKIM := chunk1 + chunk2
	expectedPub := strings.Repeat("A", 237) + strings.Repeat("B", 160)

	mux := dns.NewServeMux()
	mux.HandleFunc(".", func(w dns.ResponseWriter, r *dns.Msg) {
		resp := new(dns.Msg)
		resp.SetReply(r)
		resp.Authoritative = true

		for _, q := range r.Question {
			qname := strings.ToLower(q.Name)
			switch {
			case q.Qtype == dns.TypeA && qname == "mail."+domain+".":
				resp.Answer = append(resp.Answer, &dns.A{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
					A:   net.ParseIP(serverIP),
				})
			case q.Qtype == dns.TypeA && qname == "webmail."+domain+".":
				resp.Answer = append(resp.Answer, &dns.A{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
					A:   net.ParseIP(serverIP),
				})
			case q.Qtype == dns.TypeMX && qname == domain+".":
				resp.Answer = append(resp.Answer,
					&dns.MX{
						Hdr:        dns.RR_Header{Name: q.Name, Rrtype: dns.TypeMX, Class: dns.ClassINET, Ttl: 60},
						Preference: 20,
						Mx:         "backup." + domain + ".",
					},
					&dns.MX{
						Hdr:        dns.RR_Header{Name: q.Name, Rrtype: dns.TypeMX, Class: dns.ClassINET, Ttl: 60},
						Preference: 10,
						Mx:         "mail." + domain + ".",
					},
				)
			case q.Qtype == dns.TypeTXT && qname == domain+".":
				resp.Answer = append(resp.Answer, &dns.TXT{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60},
					Txt: []string{"v=spf1 mx a ip4:" + serverIP + " -all"},
				})
			case q.Qtype == dns.TypeTXT && qname == selector+"._domainkey."+domain+".":
				// Uji penggabungan multi-string TXT (RFC 1035) dan fallback TCP saat respons UDP terpotong
				if w.LocalAddr().Network() == "udp" {
					resp.Truncated = true
				} else {
					resp.Answer = append(resp.Answer, &dns.TXT{
						Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60},
						Txt: []string{chunk1, chunk2},
					})
				}
			case q.Qtype == dns.TypeTXT && qname == "_dmarc."+domain+".":
				resp.Answer = append(resp.Answer, &dns.TXT{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60},
					Txt: []string{"v=DMARC1; p=quarantine; rua=mailto:dmarc@" + domain},
				})
			case q.Qtype == dns.TypePTR && qname == "42.113.0.203.in-addr.arpa.":
				resp.Answer = append(resp.Answer, &dns.PTR{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypePTR, Class: dns.ClassINET, Ttl: 60},
					Ptr: "mail." + domain + ".",
				})
			default:
				resp.Rcode = dns.RcodeNameError
			}
		}

		_ = w.WriteMsg(resp)
	})

	udpConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("gagal membuka listener UDP lokal: %v", err)
	}
	tcpLn, err := net.Listen("tcp", udpConn.LocalAddr().String())
	if err != nil {
		_ = udpConn.Close()
		t.Fatalf("gagal membuka listener TCP lokal: %v", err)
	}

	udpReady := make(chan struct{})
	tcpReady := make(chan struct{})
	udpSrv := &dns.Server{PacketConn: udpConn, Handler: mux, NotifyStartedFunc: func() { close(udpReady) }}
	tcpSrv := &dns.Server{Listener: tcpLn, Handler: mux, NotifyStartedFunc: func() { close(tcpReady) }}

	go func() { _ = udpSrv.ActivateAndServe() }()
	go func() { _ = tcpSrv.ActivateAndServe() }()
	t.Cleanup(func() {
		_ = udpSrv.Shutdown()
		_ = tcpSrv.Shutdown()
	})

	<-udpReady
	<-tcpReady

	resolver := NewMiekgResolver([]string{udpConn.LocalAddr().String()}, 2*time.Second)

	// Verifikasi urutan prioritas MX dan pemotongan titik akhir
	mx, err := resolver.LookupMX(context.Background(), domain)
	if err != nil {
		t.Fatalf("LookupMX gagal: %v", err)
	}
	if len(mx) != 2 || mx[0].Priority != 10 || mx[0].Host != "mail."+domain {
		t.Fatalf("hasil LookupMX tidak terurut atau titik akhir tidak dihapus: %+v", mx)
	}

	// Verifikasi fallback TCP dan penggabungan multi-chunk TXT DKIM
	dkimTXTs, err := resolver.LookupTXT(context.Background(), selector+"._domainkey."+domain)
	if err != nil {
		t.Fatalf("LookupTXT DKIM gagal: %v", err)
	}
	if len(dkimTXTs) != 1 || dkimTXTs[0] != fullDKIM {
		t.Fatalf("penggabungan multi-chunk TXT tidak sesuai: dapat len=%d valueLen=%d ingin=%d", len(dkimTXTs), len(strings.Join(dkimTXTs, "")), len(fullDKIM))
	}

	// Jalankan audit kesehatan penuh menggunakan resolver lokal nyata
	report := CheckDomainHealth(context.Background(), HealthCheckOptions{
		Domain:         domain,
		ServerIP:       serverIP,
		DKIMSelector:   selector,
		DKIMPublicKey:  expectedPub,
		WebmailEnabled: true,
		CheckPort25:    false,
		Resolver:       resolver,
	})
	if report.Score != 100 || report.Grade != "A" {
		t.Fatalf("audit penuh melalui server miekg/dns lokal mengharapkan 100/A, dapat %d/%s (%+v)", report.Score, report.Grade, report.Checks)
	}
}
