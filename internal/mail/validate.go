package mail

import (
	"net"
	netmail "net/mail"
	"strings"
	"unicode"

	"github.com/emersion/go-imap/v2"
)

const (
	maxFolderNameLen = 512
	maxBatchUIDs     = 500
	maxSearchLen     = 200
	defaultPageSize  = 50
	maxPageSize      = 100
)

// hasControl mendeteksi karakter kontrol (termasuk CR/LF/NUL) yang dapat dipakai untuk injeksi protokol
func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// IsLoopbackHost memeriksa apakah host menunjuk ke mesin lokal
func IsLoopbackHost(host string) bool {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ValidateEndpoint memvalidasi host, port, dan mode keamanan satu endpoint
func ValidateEndpoint(ep Endpoint, kind string) error {
	host := strings.TrimSpace(ep.Host)
	if host == "" || len(host) > 253 || hasControl(host) || strings.ContainsAny(host, " /\\@") {
		return invalidf("host %s tidak valid", kind)
	}
	if ep.Port < 1 || ep.Port > 65535 {
		return invalidf("port %s harus 1-65535", kind)
	}
	switch ep.Security {
	case SecurityTLS, SecurityStartTLS:
		return nil
	case SecurityNone:
		if !IsLoopbackHost(host) {
			return invalidf("koneksi %s tanpa enkripsi hanya diizinkan ke localhost", kind)
		}
		return nil
	default:
		return invalidf("mode keamanan %s tidak dikenal", kind)
	}
}

// ValidateAccount memvalidasi seluruh parameter akun sebelum disimpan atau diuji
func ValidateAccount(a Account) error {
	if _, err := netmail.ParseAddress(a.Email); err != nil || strings.ContainsAny(a.Email, "<> ") || hasControl(a.Email) {
		return invalidf("alamat email %q tidak valid", a.Email)
	}
	if hasControl(a.DisplayName) || len(a.DisplayName) > 128 {
		return invalidf("nama tampilan tidak valid")
	}
	if strings.TrimSpace(a.Username) == "" || hasControl(a.Username) || len(a.Username) > 320 {
		return invalidf("username wajib diisi")
	}
	if a.Password == "" || hasControl(a.Password) || len(a.Password) > 1024 {
		return invalidf("password wajib diisi")
	}
	if err := ValidateEndpoint(a.IMAP, "IMAP"); err != nil {
		return err
	}
	return ValidateEndpoint(a.SMTP, "SMTP")
}

// NormalizeFolder merapikan nama folder; kosong berarti INBOX
func NormalizeFolder(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		n = "INBOX"
	}
	if len(n) > maxFolderNameLen || hasControl(n) {
		return "", invalidf("nama folder tidak valid")
	}
	return n, nil
}

// normalized mengembalikan salinan query yang sudah dibatasi dan divalidasi
func (q ListQuery) normalized() (ListQuery, error) {
	f, err := NormalizeFolder(q.Folder)
	if err != nil {
		return q, err
	}
	q.Folder = f
	q.Search = strings.TrimSpace(q.Search)
	if hasControl(q.Search) {
		return q, invalidf("kata kunci pencarian tidak valid")
	}
	if len(q.Search) > maxSearchLen {
		q.Search = strings.ToValidUTF8(q.Search[:maxSearchLen], "")
	}
	if q.Limit <= 0 {
		q.Limit = defaultPageSize
	}
	if q.Limit > maxPageSize {
		q.Limit = maxPageSize
	}
	return q, nil
}

// uidSetOf membangun UIDSet dari daftar UID klien dengan batas ukuran batch
func uidSetOf(uids []uint32) (imap.UIDSet, error) {
	if len(uids) == 0 || len(uids) > maxBatchUIDs {
		return nil, invalidf("jumlah pesan per aksi harus 1-%d", maxBatchUIDs)
	}
	var set imap.UIDSet
	for _, u := range uids {
		if u == 0 {
			return nil, invalidf("UID pesan tidak valid")
		}
		set.AddNum(imap.UID(u))
	}
	return set, nil
}

// ParseFlags mengonversi nama flag dari klien ke flag IMAP yang diizinkan (\Deleted sengaja tidak termasuk)
func ParseFlags(names []string) ([]imap.Flag, error) {
	allowed := map[string]imap.Flag{"seen": imap.FlagSeen, "flagged": imap.FlagFlagged, "answered": imap.FlagAnswered}
	out := make([]imap.Flag, 0, len(names))
	for _, n := range names {
		f, ok := allowed[strings.ToLower(strings.TrimSpace(n))]
		if !ok {
			return nil, invalidf("flag %q tidak diizinkan", n)
		}
		out = append(out, f)
	}
	return out, nil
}

// ParseAddressList mengurai daftar alamat RFC 5322 dari input pengguna
func ParseAddressList(raw string) ([]Address, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []Address{}, nil
	}
	if hasControl(raw) {
		return nil, invalidf("daftar alamat mengandung karakter terlarang")
	}
	list, err := netmail.ParseAddressList(raw)
	if err != nil {
		return nil, invalidf("daftar alamat %q tidak valid", raw)
	}
	out := make([]Address, 0, len(list))
	for _, a := range list {
		out = append(out, Address{Name: a.Name, Email: a.Address})
	}
	return out, nil
}
