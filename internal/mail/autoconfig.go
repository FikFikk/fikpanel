package mail

import (
	"context"
	"net"
	netmail "net/mail"
	"strconv"
	"strings"
	"time"
)

// Suggestion adalah usulan konfigurasi server untuk form akun
type Suggestion struct {
	Source string   `json:"source"` // local | dns-srv | guess
	IMAP   Endpoint `json:"imap"`
	SMTP   Endpoint `json:"smtp"`
}

// Autoconfig menyusun usulan: Dovecot/Postfix lokal -> DNS SRV (RFC 6186) -> tebakan mail.<domain>
func Autoconfig(ctx context.Context, email string) ([]Suggestion, error) {
	if hasControl(email) {
		return nil, invalidf("alamat email tidak valid")
	}
	addr, err := netmail.ParseAddress(strings.TrimSpace(email))
	if err != nil {
		return nil, invalidf("alamat email tidak valid")
	}
	at := strings.LastIndexByte(addr.Address, '@')
	domain := strings.ToLower(addr.Address[at+1:])
	if at < 1 || domain == "" || len(domain) > 253 || hasControl(domain) || strings.ContainsAny(domain, " /\\@") {
		return nil, invalidf("domain email tidak valid")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	out := []Suggestion{}
	if s, ok := localSuggestion(ctx); ok {
		out = append(out, s)
	}
	if s, ok := srvSuggestion(ctx, domain); ok {
		out = append(out, s)
	}
	host := "mail." + domain
	if _, err := net.DefaultResolver.LookupHost(ctx, host); err == nil {
		out = append(out, Suggestion{
			Source: "guess",
			IMAP:   Endpoint{Host: host, Port: 993, Security: SecurityTLS},
			SMTP:   Endpoint{Host: host, Port: 465, Security: SecurityTLS},
		})
	}
	return out, nil
}

func portOpen(ctx context.Context, port int) bool {
	d := net.Dialer{Timeout: 300 * time.Millisecond}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func localSuggestion(ctx context.Context) (Suggestion, bool) {
	if !portOpen(ctx, 993) {
		return Suggestion{}, false
	}
	smtp := Endpoint{Host: "127.0.0.1", Port: 587, Security: SecurityStartTLS}
	if portOpen(ctx, 465) {
		smtp = Endpoint{Host: "127.0.0.1", Port: 465, Security: SecurityTLS}
	} else if !portOpen(ctx, 587) {
		return Suggestion{}, false
	}
	return Suggestion{
		Source: "local",
		IMAP:   Endpoint{Host: "127.0.0.1", Port: 993, Security: SecurityTLS},
		SMTP:   smtp,
	}, true
}

func firstSRV(ctx context.Context, service, domain string) (string, int, bool) {
	_, recs, err := net.DefaultResolver.LookupSRV(ctx, service, "tcp", domain)
	if err != nil || len(recs) == 0 || recs[0].Target == "." || recs[0].Port == 0 {
		return "", 0, false
	}
	target := strings.TrimSuffix(recs[0].Target, ".")
	if target == "" || len(target) > 253 || hasControl(target) {
		return "", 0, false
	}
	return target, int(recs[0].Port), true
}

func srvSuggestion(ctx context.Context, domain string) (Suggestion, bool) {
	host, port, ok := firstSRV(ctx, "imaps", domain)
	if !ok {
		return Suggestion{}, false
	}
	s := Suggestion{
		Source: "dns-srv",
		IMAP:   Endpoint{Host: host, Port: port, Security: SecurityTLS},
	}
	if h, p, ok := firstSRV(ctx, "submissions", domain); ok {
		s.SMTP = Endpoint{Host: h, Port: p, Security: SecurityTLS}
	} else if h, p, ok := firstSRV(ctx, "submission", domain); ok {
		s.SMTP = Endpoint{Host: h, Port: p, Security: SecurityStartTLS}
	} else {
		return Suggestion{}, false
	}
	return s, true
}
