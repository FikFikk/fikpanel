package mailserver

import (
	"net"
	"strconv"
	"strings"
)

// BuildSPFValue menyusun nilai record TXT SPF dengan mekanisme IP server, include unik, dan kebijakan akhiran aman.
func BuildSPFValue(policy string, includes []string, serverIP string) string {
	parts := []string{"v=spf1", "mx", "a"}

	if ip := net.ParseIP(strings.TrimSpace(serverIP)); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			parts = append(parts, "ip4:"+ip4.String())
		} else {
			parts = append(parts, "ip6:"+ip.String())
		}
	}

	seen := make(map[string]struct{}, len(includes))
	for _, raw := range includes {
		inc, err := ValidateSPFInclude(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		if _, exists := seen[inc]; exists {
			continue
		}
		seen[inc] = struct{}{}
		parts = append(parts, "include:"+inc)
	}

	if err := ValidateSPFPolicy(policy); err != nil {
		policy = "~all"
	}
	parts = append(parts, policy)

	return strings.Join(parts, " ")
}

// CountSPFLookupsStatic menghitung jumlah mekanisme yang memicu lookup DNS pada satu nilai record SPF (RFC 7208).
func CountSPFLookupsStatic(spfValue string) int {
	count := 0
	for _, field := range strings.Fields(spfValue) {
		tok := strings.ToLower(field)
		if tok == "" || tok == "v=spf1" {
			continue
		}

		if len(tok) > 1 {
			switch tok[0] {
			case '+', '-', '~', '?':
				tok = tok[1:]
			}
		}

		switch {
		case strings.HasPrefix(tok, "include:"),
			tok == "a", strings.HasPrefix(tok, "a:"), strings.HasPrefix(tok, "a/"),
			tok == "mx", strings.HasPrefix(tok, "mx:"), strings.HasPrefix(tok, "mx/"),
			tok == "ptr", strings.HasPrefix(tok, "ptr:"),
			strings.HasPrefix(tok, "exists:"),
			strings.HasPrefix(tok, "redirect="):
			count++
		}
	}
	return count
}

// BuildDMARCValue menyusun nilai record TXT DMARC beserta alignment, persentase rollout, dan alamat pelaporan opsional.
func BuildDMARCValue(domain string, cfg DMARCPolicyInput) string {
	_ = domain

	policy := cfg.DMARCPolicy
	switch policy {
	case "none", "quarantine", "reject":
	default:
		policy = "none"
	}

	adkim := cfg.DMARCAdkim
	if adkim != "r" && adkim != "s" {
		adkim = "r"
	}

	aspf := cfg.DMARCAspf
	if aspf != "r" && aspf != "s" {
		aspf = "r"
	}

	pct := cfg.DMARCPct
	if pct < 1 || pct > 100 {
		pct = 100
	}

	parts := []string{
		"v=DMARC1",
		"p=" + policy,
		"adkim=" + adkim,
		"aspf=" + aspf,
		"pct=" + strconv.Itoa(pct),
	}

	if rua, err := normalizeDMARCMailto(cfg.DMARCRua); err == nil && rua != "" {
		parts = append(parts, "rua="+rua)
	}
	if ruf, err := normalizeDMARCMailto(cfg.DMARCRuf); err == nil && ruf != "" {
		parts = append(parts, "ruf="+ruf)
	}

	return strings.Join(parts, "; ")
}

// dnsHostLabel mengubah FQDN di dalam zona domain menjadi label host relatif (atau '@' untuk apex).
func dnsHostLabel(fqdn, zone string) string {
	if fqdn == zone {
		return "@"
	}
	suffix := "." + zone
	if strings.HasSuffix(fqdn, suffix) {
		return strings.TrimSuffix(fqdn, suffix)
	}
	return fqdn
}

// BuildDomainDNSRecords menghasilkan hingga 6 record DNS lengkap (A mail, A webmail opsional, MX, SPF, DKIM, DMARC).
func BuildDomainDNSRecords(
	domain, mailHost, webmailHost, serverIP, dkimSelector, dkimTXT string,
	policy DMARCPolicyInput,
	webmailEnabled bool,
) []DNSRecordSpec {
	zone := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	mailFQDN := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(mailHost)), ".")
	if mailFQDN == "" && zone != "" {
		mailFQDN = "mail." + zone
	}
	webmailFQDN := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(webmailHost)), ".")
	if webmailFQDN == "" && zone != "" {
		webmailFQDN = "webmail." + zone
	}
	ip := strings.TrimSpace(serverIP)
	selector := strings.ToLower(strings.TrimSpace(dkimSelector))

	records := make([]DNSRecordSpec, 0, 6)
	records = append(records, DNSRecordSpec{
		Type:     "A",
		Name:     dnsHostLabel(mailFQDN, zone),
		FQDN:     mailFQDN,
		Value:    ip,
		Proxied:  false,
		Purpose:  "Mengarahkan hostname server email (SMTP/IMAP) langsung ke IP VPS tanpa proxy Cloudflare",
		Required: true,
	})

	if webmailEnabled {
		records = append(records, DNSRecordSpec{
			Type:     "A",
			Name:     dnsHostLabel(webmailFQDN, zone),
			FQDN:     webmailFQDN,
			Value:    ip,
			Proxied:  false,
			Purpose:  "Mengarahkan portal webmail standalone ke IP VPS",
			Required: true,
		})
	}

	records = append(records, DNSRecordSpec{
		Type:     "MX",
		Name:     "@",
		FQDN:     zone,
		Value:    mailFQDN,
		Priority: 10,
		Proxied:  false,
		Purpose:  "Menentukan server penerima email masuk untuk domain ini",
		Required: true,
	})

	spfVal := BuildSPFValue(policy.SPFPolicy, policy.SPFIncludes, ip)
	records = append(records, DNSRecordSpec{
		Type:     "TXT",
		Name:     "@",
		FQDN:     zone,
		Value:    spfVal,
		Proxied:  false,
		Purpose:  "Menentukan daftar server pengirim email yang sah untuk domain ini (SPF)",
		Required: true,
		Chunks:   SplitTXTRecordChunks(spfVal),
	})

	dkimFQDN := selector + "._domainkey." + zone
	records = append(records, DNSRecordSpec{
		Type:     "TXT",
		Name:     dnsHostLabel(dkimFQDN, zone),
		FQDN:     dkimFQDN,
		Value:    dkimTXT,
		Proxied:  false,
		Purpose:  "Menyimpan kunci publik tanda tangan kriptografi email keluar (DKIM)",
		Required: true,
		Chunks:   SplitTXTRecordChunks(dkimTXT),
	})

	dmarcFQDN := "_dmarc." + zone
	dmarcVal := BuildDMARCValue(zone, policy)
	records = append(records, DNSRecordSpec{
		Type:     "TXT",
		Name:     dnsHostLabel(dmarcFQDN, zone),
		FQDN:     dmarcFQDN,
		Value:    dmarcVal,
		Proxied:  false,
		Purpose:  "Menetapkan kebijakan penanganan dan pelaporan kegagalan SPF/DKIM (DMARC)",
		Required: true,
		Chunks:   SplitTXTRecordChunks(dmarcVal),
	})

	return records
}
