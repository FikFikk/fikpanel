package mail

import (
	"errors"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2"
)

func TestValidateEndpoint(t *testing.T) {
	cases := []struct {
		name string
		ep   Endpoint
		ok   bool
	}{
		{"tls publik", Endpoint{"mail.example.com", 993, SecurityTLS}, true},
		{"starttls", Endpoint{"mail.example.com", 587, SecurityStartTLS}, true},
		{"plain loopback ip", Endpoint{"127.0.0.1", 143, SecurityNone}, true},
		{"plain localhost", Endpoint{"localhost", 25, SecurityNone}, true},
		{"plain publik ditolak", Endpoint{"mail.example.com", 143, SecurityNone}, false},
		{"port nol", Endpoint{"mail.example.com", 0, SecurityTLS}, false},
		{"host injeksi crlf", Endpoint{"mail.example.com\r\nX", 993, SecurityTLS}, false},
		{"mode asing", Endpoint{"mail.example.com", 993, "ssl3"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateEndpoint(c.ep, "IMAP")
			if c.ok != (err == nil) {
				t.Fatalf("ok=%v tetapi err=%v", c.ok, err)
			}
			if err != nil && !errors.Is(err, ErrInvalid) {
				t.Fatalf("error harus membungkus ErrInvalid: %v", err)
			}
		})
	}
}

func TestParseFlags(t *testing.T) {
	flags, err := ParseFlags([]string{"seen", "Flagged"})
	if err != nil || len(flags) != 2 || flags[0] != imap.FlagSeen || flags[1] != imap.FlagFlagged {
		t.Fatalf("flag valid gagal: %v %v", flags, err)
	}
	if _, err := ParseFlags([]string{"deleted"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("flag \\Deleted tidak boleh diset langsung dari klien: %v", err)
	}
}

func TestUIDSetLimits(t *testing.T) {
	if _, err := uidSetOf(nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("daftar UID kosong harus ditolak")
	}
	if _, err := uidSetOf([]uint32{1, 0}); !errors.Is(err, ErrInvalid) {
		t.Fatal("UID nol harus ditolak")
	}
	big := make([]uint32, maxBatchUIDs+1)
	for i := range big {
		big[i] = uint32(i + 1)
	}
	if _, err := uidSetOf(big); !errors.Is(err, ErrInvalid) {
		t.Fatal("batch melebihi batas harus ditolak")
	}
	set, err := uidSetOf([]uint32{3, 1, 2})
	if err != nil || !set.Contains(2) {
		t.Fatalf("set valid gagal: %v %v", set, err)
	}
}

func TestParseAddressList(t *testing.T) {
	list, err := ParseAddressList(`"Bob, Jr." <bob@example.test>, carol@example.test`)
	if err != nil || len(list) != 2 || list[0].Name != "Bob, Jr." || list[1].Email != "carol@example.test" {
		t.Fatalf("parse alamat gagal: %+v %v", list, err)
	}
	if _, err := ParseAddressList("bukan alamat"); !errors.Is(err, ErrInvalid) {
		t.Fatal("alamat rusak harus ErrInvalid")
	}
	if _, err := ParseAddressList("a@example.test\r\nBcc: x@evil.test"); !errors.Is(err, ErrInvalid) {
		t.Fatal("injeksi header harus ditolak")
	}
}

func TestNormalizeFolderAndQuery(t *testing.T) {
	if f, _ := NormalizeFolder("  "); f != "INBOX" {
		t.Fatalf("folder kosong harus INBOX, dapat %q", f)
	}
	if _, err := NormalizeFolder("Arsip\x00"); !errors.Is(err, ErrInvalid) {
		t.Fatal("karakter kontrol pada nama folder harus ditolak")
	}
	q, err := ListQuery{Search: strings.Repeat("a", maxSearchLen+5), Limit: 999}.normalized()
	if err != nil || q.Limit != 100 || len(q.Search) != maxSearchLen || q.Folder != "INBOX" {
		t.Fatalf("normalisasi query salah: %+v %v", q, err)
	}
	qDef, err := ListQuery{}.normalized()
	if err != nil || qDef.Limit != defaultPageSize || qDef.Folder != "INBOX" {
		t.Fatalf("default query salah: %+v %v", qDef, err)
	}
	if _, err := (ListQuery{Search: "abc\ndef"}).normalized(); !errors.Is(err, ErrInvalid) {
		t.Fatal("karakter kontrol pada pencarian harus ditolak")
	}
}

func TestValidateAccountAndPoolKey(t *testing.T) {
	valid := Account{
		ID:       7,
		Email:    "user@example.test",
		Username: "user@example.test",
		Password: "secret",
		IMAP:     Endpoint{"imap.example.test", 993, SecurityTLS},
		SMTP:     Endpoint{"smtp.example.test", 587, SecurityStartTLS},
	}
	if err := ValidateAccount(valid); err != nil {
		t.Fatalf("akun valid ditolak: %v", err)
	}
	if !IsLoopbackHost("[::1]") {
		t.Fatal("[::1] harus dikenali sebagai loopback")
	}
	badEmail := valid
	badEmail.Email = "User <user@example.test>"
	if err := ValidateAccount(badEmail); !errors.Is(err, ErrInvalid) {
		t.Fatalf("email dengan sudut harus ditolak: %v", err)
	}
	badPass := valid
	badPass.Password = ""
	if err := ValidateAccount(badPass); !errors.Is(err, ErrInvalid) {
		t.Fatalf("password kosong harus ditolak: %v", err)
	}

	k1 := valid.poolKey()
	if !strings.HasPrefix(k1, accountPrefix(valid.ID)) {
		t.Fatalf("poolKey %q harus diawali prefix akun", k1)
	}
	changed := valid
	changed.Password = "other"
	if changed.poolKey() == k1 {
		t.Fatal("perubahan password harus mengubah poolKey")
	}
}

