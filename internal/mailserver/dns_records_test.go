package mailserver

import (
	"strings"
	"testing"
)

func TestBuildSPFValue(t *testing.T) {
	got := BuildSPFValue(
		"-all",
		[]string{"_spf.google.com", "_SPF.GOOGLE.COM", "spf.protection.outlook.com", "invalid;cmd"},
		"203.0.113.10",
	)
	want := "v=spf1 mx a ip4:203.0.113.10 include:_spf.google.com include:spf.protection.outlook.com -all"
	if got != want {
		t.Fatalf("SPF IPv4 tidak sesuai:\ndapat: %q\ningin: %q", got, want)
	}

	gotIPv6 := BuildSPFValue("+all", nil, "2001:db8::10")
	wantIPv6 := "v=spf1 mx a ip6:2001:db8::10 ~all"
	if gotIPv6 != wantIPv6 {
		t.Fatalf("SPF IPv6/default policy tidak sesuai:\ndapat: %q\ningin: %q", gotIPv6, wantIPv6)
	}
}

func TestCountSPFLookupsStatic(t *testing.T) {
	tests := []struct {
		name string
		spf  string
		want int
	}{
		{name: "standar tanpa include", spf: "v=spf1 mx a ip4:203.0.113.10 ~all", want: 2},
		{name: "dengan include dan modifier", spf: "v=spf1 mx a:mail.example.com/24 include:_spf.google.com include:spf.protection.outlook.com exists:%{i}.spf.example.com ptr:example.com redirect=_spf.fallback.com -all", want: 7},
		{name: "qualifier mekanisme", spf: "v=spf1 +mx ?a -include:bad.example.com ip6:2001:db8::1 exp=explain.example.com ~all", want: 3},
		{name: "hanya ip dan all", spf: "v=spf1 ip4:192.0.2.1 ip6:2001:db8::1 -all", want: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := CountSPFLookupsStatic(tc.spf); got != tc.want {
				t.Fatalf("jumlah lookup untuk %q dapat %d, ingin %d", tc.spf, got, tc.want)
			}
		})
	}
}

func TestBuildDMARCValue(t *testing.T) {
	got := BuildDMARCValue("example.com", DMARCPolicyInput{
		DMARCPolicy: "quarantine",
		DMARCAdkim:  "s",
		DMARCAspf:   "r",
		DMARCPct:    50,
		DMARCRua:    "dmarc@example.com",
		DMARCRuf:    "mailto:forensic@example.com",
	})
	want := "v=DMARC1; p=quarantine; adkim=s; aspf=r; pct=50; rua=mailto:dmarc@example.com; ruf=mailto:forensic@example.com"
	if got != want {
		t.Fatalf("DMARC tidak sesuai:\ndapat: %q\ningin: %q", got, want)
	}

	// Nilai tidak sah harus jatuh kembali ke default yang aman.
	gotDefault := BuildDMARCValue("example.com", DMARCPolicyInput{
		DMARCPolicy: "invalid",
		DMARCAdkim:  "x",
		DMARCAspf:   "y",
		DMARCPct:    200,
		DMARCRua:    "bukan-email",
	})
	wantDefault := "v=DMARC1; p=none; adkim=r; aspf=r; pct=100"
	if gotDefault != wantDefault {
		t.Fatalf("DMARC default tidak sesuai:\ndapat: %q\ningin: %q", gotDefault, wantDefault)
	}
}

func TestBuildDomainDNSRecords(t *testing.T) {
	longDKIM := "v=DKIM1; k=rsa; p=" + strings.Repeat("M", 392)
	policy := DMARCPolicyInput{
		SPFPolicy:   "~all",
		SPFIncludes: []string{"_spf.google.com"},
		DMARCPolicy: "none",
		DMARCPct:    100,
		DMARCAdkim:  "r",
		DMARCAspf:   "r",
		DMARCRua:    "dmarc@example.com",
	}

	recs := BuildDomainDNSRecords(
		"Example.COM.",
		"mail.example.com",
		"webmail.example.com",
		"203.0.113.10",
		"fp202612",
		longDKIM,
		policy,
		true,
	)
	if len(recs) != 6 {
		t.Fatalf("mengharapkan 6 record DNS saat webmail aktif, dapat %d", len(recs))
	}

	// Pastikan urutan, label, FQDN, status proxy, dan chunk TXT sesuai spesifikasi.
	if recs[0].Type != "A" || recs[0].Name != "mail" || recs[0].FQDN != "mail.example.com" || recs[0].Proxied || !recs[0].Required {
		t.Fatalf("record A mail tidak sesuai: %+v", recs[0])
	}
	if recs[1].Type != "A" || recs[1].Name != "webmail" || recs[1].FQDN != "webmail.example.com" || recs[1].Proxied || !recs[1].Required {
		t.Fatalf("record A webmail tidak sesuai: %+v", recs[1])
	}
	if recs[2].Type != "MX" || recs[2].Name != "@" || recs[2].FQDN != "example.com" || recs[2].Value != "mail.example.com" || recs[2].Priority != 10 {
		t.Fatalf("record MX tidak sesuai: %+v", recs[2])
	}
	if recs[3].Type != "TXT" || recs[3].FQDN != "example.com" || !strings.Contains(recs[3].Value, "include:_spf.google.com") {
		t.Fatalf("record SPF tidak sesuai: %+v", recs[3])
	}
	if recs[4].Type != "TXT" || recs[4].Name != "fp202612._domainkey" || recs[4].FQDN != "fp202612._domainkey.example.com" {
		t.Fatalf("record DKIM tidak sesuai: %+v", recs[4])
	}
	if len(recs[4].Chunks) != 2 || strings.Join(recs[4].Chunks, "") != longDKIM {
		t.Fatalf("chunk DKIM > 255 byte tidak sesuai: len=%d", len(recs[4].Chunks))
	}
	if recs[5].Type != "TXT" || recs[5].Name != "_dmarc" || recs[5].FQDN != "_dmarc.example.com" || !strings.Contains(recs[5].Value, "rua=mailto:dmarc@example.com") {
		t.Fatalf("record DMARC tidak sesuai: %+v", recs[5])
	}
	for i, r := range recs {
		if r.Purpose == "" {
			t.Fatalf("record ke-%d tidak memiliki deskripsi tujuan Bahasa Indonesia", i)
		}
	}

	// Saat webmail dinonaktifkan, record A webmail tidak disertakan (5 record).
	recsNoWebmail := BuildDomainDNSRecords("example.com", "", "", "203.0.113.10", "fp202612", longDKIM, policy, false)
	if len(recsNoWebmail) != 5 {
		t.Fatalf("mengharapkan 5 record DNS saat webmail nonaktif, dapat %d", len(recsNoWebmail))
	}
	for _, r := range recsNoWebmail {
		if r.FQDN == "webmail.example.com" {
			t.Fatal("record A webmail tidak boleh disertakan saat webmail nonaktif")
		}
	}
	if recsNoWebmail[0].FQDN != "mail.example.com" || recsNoWebmail[0].Proxied {
		t.Fatalf("default mailHost atau flag Proxied tidak sesuai: %+v", recsNoWebmail[0])
	}
}
