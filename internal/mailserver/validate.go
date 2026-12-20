package mailserver

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"unicode"
)

const (
	// Batas panjang maksimum FQDN sesuai RFC 1035/1123
	maxDomainLength = 253
	// Batas minimum dan maksimum panjang byte password bcrypt (tanpa pemotongan diam-diam)
	minPasswordBytes = 8
	maxPasswordBytes = 72
	// Batas maksimum kuota mailbox (1 TB dalam satuan MB)
	maxQuotaMB = 1048576
)

var (
	domainRegex     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	spfIncludeRegex = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?(\.[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?)+$`)
	localPartRegex  = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,63}$`)
	selectorRegex   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)
	queueIDRegex    = regexp.MustCompile(`^[A-Za-z0-9]{6,20}$`)
)

// hasUnsafeControlOrSpace menolak karakter NUL, CR, LF, serta seluruh whitespace untuk mencegah injeksi konfigurasi.
func hasUnsafeControlOrSpace(s string) bool {
	for _, r := range s {
		if r == 0 || r == '\r' || r == '\n' || unicode.IsSpace(r) || r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// NormalizeDomain menormalisasi dan memvalidasi FQDN domain sesuai RFC 1123 dengan aturan anti-injeksi ketat.
func NormalizeDomain(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("domain tidak boleh kosong")
	}
	if hasUnsafeControlOrSpace(raw) {
		return "", errors.New("domain mengandung karakter kontrol atau spasi yang tidak diizinkan")
	}
	if strings.Contains(raw, "..") {
		return "", errors.New("domain tidak boleh mengandung titik berurutan")
	}

	d := strings.ToLower(raw)
	d = strings.TrimSuffix(d, ".")
	if d == "" {
		return "", errors.New("domain tidak valid")
	}
	if len(d) > maxDomainLength {
		return "", fmt.Errorf("panjang domain melebihi batas maksimum %d karakter", maxDomainLength)
	}
	if d == "localhost" || strings.HasSuffix(d, ".localhost") {
		return "", errors.New("domain localhost tidak diizinkan")
	}
	if net.ParseIP(d) != nil {
		return "", errors.New("alamat IP tidak diizinkan sebagai domain")
	}
	if !domainRegex.MatchString(d) {
		return "", errors.New("format domain tidak valid")
	}
	return d, nil
}

// NormalizeLocalPart menormalisasi dan memvalidasi bagian lokal alamat email serta menolak '*' yang dicadangkan Dovecot.
func NormalizeLocalPart(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("bagian lokal email tidak boleh kosong")
	}
	if hasUnsafeControlOrSpace(raw) {
		return "", errors.New("bagian lokal email mengandung karakter kontrol atau spasi yang tidak diizinkan")
	}
	if strings.Contains(raw, "*") {
		return "", errors.New("karakter '*' tidak diizinkan karena dicadangkan sebagai pemisah master-user Dovecot")
	}

	lp := strings.ToLower(raw)
	if strings.Contains(lp, "..") {
		return "", errors.New("bagian lokal email tidak boleh mengandung titik berurutan")
	}
	if strings.HasSuffix(lp, ".") {
		return "", errors.New("bagian lokal email tidak boleh diakhiri titik")
	}
	if !localPartRegex.MatchString(lp) {
		return "", errors.New("format bagian lokal email tidak valid")
	}
	return lp, nil
}

// NormalizeEmail memecah alamat email pada tepat satu karakter '@' lalu memvalidasi bagian lokal dan domainnya.
func NormalizeEmail(raw string) (localPart, domain, email string, err error) {
	if raw == "" {
		return "", "", "", errors.New("alamat email tidak boleh kosong")
	}
	if hasUnsafeControlOrSpace(raw) {
		return "", "", "", errors.New("alamat email mengandung karakter kontrol atau spasi yang tidak diizinkan")
	}

	parts := strings.Split(raw, "@")
	if len(parts) != 2 {
		return "", "", "", errors.New("alamat email harus mengandung tepat satu karakter '@'")
	}

	localPart, err = NormalizeLocalPart(parts[0])
	if err != nil {
		return "", "", "", err
	}
	domain, err = NormalizeDomain(parts[1])
	if err != nil {
		return "", "", "", err
	}
	return localPart, domain, localPart + "@" + domain, nil
}

// ValidatePassword memvalidasi batas panjang byte bcrypt (8..72) serta menolak NUL, CR, dan LF.
func ValidatePassword(pw string) error {
	if strings.ContainsAny(pw, "\x00\r\n") {
		return errors.New("password tidak boleh mengandung karakter NUL, CR, atau LF")
	}
	if len(pw) < minPasswordBytes {
		return fmt.Errorf("password minimal %d byte", minPasswordBytes)
	}
	if len(pw) > maxPasswordBytes {
		return fmt.Errorf("password maksimal %d byte sesuai batas bcrypt", maxPasswordBytes)
	}
	return nil
}

// ValidateQuotaMB memvalidasi kuota mailbox dalam MB (0 berarti tanpa batas, maksimum 1 TB).
func ValidateQuotaMB(quotaMB int) error {
	if quotaMB < 0 || quotaMB > maxQuotaMB {
		return fmt.Errorf("kuota mailbox harus berada di antara 0 sampai %d MB", maxQuotaMB)
	}
	return nil
}

// ValidateSelector menormalisasi dan memvalidasi selector DKIM.
func ValidateSelector(sel string) (string, error) {
	if sel == "" {
		return "", errors.New("selector DKIM tidak boleh kosong")
	}
	if hasUnsafeControlOrSpace(sel) {
		return "", errors.New("selector DKIM mengandung karakter kontrol atau spasi yang tidak diizinkan")
	}

	norm := strings.ToLower(sel)
	if !selectorRegex.MatchString(norm) {
		return "", errors.New("format selector DKIM tidak valid")
	}
	return norm, nil
}

// ValidateQueueID memvalidasi ID antrean Postfix agar aman diteruskan ke perintah sistem.
func ValidateQueueID(id string) error {
	if id == "" {
		return errors.New("ID antrean tidak boleh kosong")
	}
	if !queueIDRegex.MatchString(id) {
		return errors.New("format ID antrean Postfix tidak valid")
	}
	return nil
}

// ValidateSPFPolicy memastikan mekanisme akhiran SPF hanya berupa ~all, -all, atau ?all.
func ValidateSPFPolicy(p string) error {
	switch p {
	case "~all", "-all", "?all":
		return nil
	default:
		return errors.New("kebijakan SPF harus salah satu dari '~all', '-all', atau '?all'")
	}
}

// ValidateSPFInclude memvalidasi domain target mekanisme include SPF dan mengizinkan underscore pada label DNS.
func ValidateSPFInclude(domain string) (string, error) {
	if domain == "" {
		return "", errors.New("domain include SPF tidak boleh kosong")
	}
	if hasUnsafeControlOrSpace(domain) {
		return "", errors.New("domain include SPF mengandung karakter kontrol atau spasi yang tidak diizinkan")
	}
	if strings.Contains(domain, "..") {
		return "", errors.New("domain include SPF tidak boleh mengandung titik berurutan")
	}

	d := strings.ToLower(domain)
	d = strings.TrimSuffix(d, ".")
	if d == "" {
		return "", errors.New("domain include SPF tidak valid")
	}
	if len(d) > maxDomainLength {
		return "", fmt.Errorf("panjang domain include SPF melebihi batas maksimum %d karakter", maxDomainLength)
	}
	if d == "localhost" || strings.HasSuffix(d, ".localhost") {
		return "", errors.New("domain include SPF localhost tidak diizinkan")
	}
	if net.ParseIP(d) != nil {
		return "", errors.New("alamat IP tidak diizinkan sebagai domain include SPF")
	}
	if !spfIncludeRegex.MatchString(d) {
		return "", errors.New("format domain include SPF tidak valid")
	}
	return d, nil
}

// normalizeDMARCMailto memvalidasi alamat pelaporan DMARC dan menambahkan prefiks 'mailto:' bila belum ada.
func normalizeDMARCMailto(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if hasUnsafeControlOrSpace(raw) {
		return "", errors.New("alamat laporan DMARC mengandung karakter kontrol atau spasi yang tidak diizinkan")
	}

	addr := raw
	if len(addr) >= 7 && strings.EqualFold(addr[:7], "mailto:") {
		addr = addr[7:]
	}
	_, _, email, err := NormalizeEmail(addr)
	if err != nil {
		return "", fmt.Errorf("alamat email laporan DMARC tidak valid: %w", err)
	}
	return "mailto:" + email, nil
}

// ValidateDMARCPolicy memvalidasi keseluruhan input kebijakan SPF, DMARC, alamat pelaporan, dan catch-all domain.
func ValidateDMARCPolicy(in DMARCPolicyInput) error {
	if in.SPFPolicy != "" {
		if err := ValidateSPFPolicy(in.SPFPolicy); err != nil {
			return err
		}
	}
	for _, inc := range in.SPFIncludes {
		if _, err := ValidateSPFInclude(inc); err != nil {
			return fmt.Errorf("include SPF tidak valid: %w", err)
		}
	}

	switch in.DMARCPolicy {
	case "none", "quarantine", "reject":
	default:
		return errors.New("kebijakan DMARC harus salah satu dari 'none', 'quarantine', atau 'reject'")
	}

	if in.DMARCPct < 1 || in.DMARCPct > 100 {
		return errors.New("persentase DMARC (pct) harus berada di antara 1 sampai 100")
	}

	if in.DMARCAdkim != "r" && in.DMARCAdkim != "s" {
		return errors.New("mode alignment adkim harus 'r' atau 's'")
	}
	if in.DMARCAspf != "r" && in.DMARCAspf != "s" {
		return errors.New("mode alignment aspf harus 'r' atau 's'")
	}

	if _, err := normalizeDMARCMailto(in.DMARCRua); err != nil {
		return fmt.Errorf("rua tidak valid: %w", err)
	}
	if _, err := normalizeDMARCMailto(in.DMARCRuf); err != nil {
		return fmt.Errorf("ruf tidak valid: %w", err)
	}

	if in.CatchAllTarget != "" {
		if _, _, _, err := NormalizeEmail(in.CatchAllTarget); err != nil {
			return fmt.Errorf("alamat catch-all tidak valid: %w", err)
		}
	}
	return nil
}

// ValidateRelayHost memvalidasi konfigurasi smarthost SMTP relay. Host kosong menandakan relay dinonaktifkan.
func ValidateRelayHost(host string, port int) error {
	if host == "" {
		return nil
	}
	if hasUnsafeControlOrSpace(host) {
		return errors.New("host SMTP relay mengandung karakter kontrol atau spasi yang tidak diizinkan")
	}
	if strings.ContainsAny(host, "[]") {
		return errors.New("host SMTP relay tidak boleh mengandung tanda kurung siku")
	}

	if net.ParseIP(host) == nil {
		if _, err := NormalizeDomain(host); err != nil {
			return fmt.Errorf("host SMTP relay harus berupa FQDN atau alamat IP yang valid: %w", err)
		}
	}

	if port < 1 || port > 65535 {
		return errors.New("port SMTP relay harus berada di antara 1 sampai 65535")
	}
	return nil
}
