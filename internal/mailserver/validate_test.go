package mailserver

import (
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestNormalizeDomain(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "domain standar", input: "example.com", want: "example.com"},
		{name: "huruf besar dan titik akhir", input: "Mail.Example.COM.", want: "mail.example.com"},
		{name: "subdomain bertingkat", input: "sub-1.mail.example.co.id", want: "sub-1.mail.example.co.id"},
		{name: "kosong", input: "", wantErr: true},
		{name: "hanya titik", input: ".", wantErr: true},
		{name: "label tunggal", input: "intranet", wantErr: true},
		{name: "localhost", input: "localhost", wantErr: true},
		{name: "subdomain localhost", input: "mail.localhost", wantErr: true},
		{name: "IPv4 literal", input: "192.0.2.10", wantErr: true},
		{name: "IPv6 literal", input: "2001:db8::1", wantErr: true},
		{name: "titik berurutan", input: "bad..example.com", wantErr: true},
		{name: "titik berurutan di akhir", input: "example.com..", wantErr: true},
		{name: "awalan strip", input: "-bad.example.com", wantErr: true},
		{name: "akhiran strip", input: "bad-.example.com", wantErr: true},
		{name: "underscore tidak diizinkan", input: "_spf.google.com", wantErr: true},
		{name: "injeksi CRLF", input: "example.com\r\nbcc:a@b.com", wantErr: true},
		{name: "injeksi LF", input: "example.com\n", wantErr: true},
		{name: "injeksi NUL", input: "example.com\x00.evil", wantErr: true},
		{name: "spasi di tengah", input: "bad domain.com", wantErr: true},
		{name: "spasi di depan", input: " example.com", wantErr: true},
		{name: "metakarakter shell", input: "example.com;id", wantErr: true},
		{name: "melebihi 253 karakter", input: strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 63), wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeDomain(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("mengharapkan error untuk %q, tetapi mendapat hasil %q", tc.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("tidak mengharapkan error untuk %q, tetapi mendapat: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("hasil tidak sesuai: dapat %q, ingin %q", got, tc.want)
			}
		})
	}
}

func TestNormalizeLocalPartAndEmail(t *testing.T) {
	localTests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "sederhana", input: "Admin", want: "admin"},
		{name: "dengan simbol sah", input: "user.name+tag_1-a", want: "user.name+tag_1-a"},
		{name: "kosong", input: "", wantErr: true},
		{name: "bintang master user Dovecot", input: "alice*master", wantErr: true},
		{name: "titik berurutan", input: "a..b", wantErr: true},
		{name: "titik di akhir", input: "alice.", wantErr: true},
		{name: "titik di awal", input: ".alice", wantErr: true},
		{name: "spasi", input: "ali ce", wantErr: true},
		{name: "injeksi newline", input: "alice\n", wantErr: true},
		{name: "injeksi titik koma", input: "alice;rm", wantErr: true},
		{name: "lebih dari 64 byte", input: strings.Repeat("a", 65), wantErr: true},
	}

	for _, tc := range localTests {
		t.Run("local_"+tc.name, func(t *testing.T) {
			got, err := NormalizeLocalPart(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("mengharapkan error untuk %q, tetapi mendapat %q", tc.input, got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("dapat (%q, %v), ingin (%q, nil)", got, err, tc.want)
			}
		})
	}

	lp, dom, email, err := NormalizeEmail("Admin.Ops@Example.COM.")
	if err != nil {
		t.Fatalf("NormalizeEmail gagal pada input sah: %v", err)
	}
	if lp != "admin.ops" || dom != "example.com" || email != "admin.ops@example.com" {
		t.Fatalf("hasil NormalizeEmail tidak sesuai: (%q, %q, %q)", lp, dom, email)
	}

	invalidEmails := []string{
		"",
		"tanpa-at.com",
		"a@b@example.com",
		"alice*admin@example.com",
		"alice@example.com\r\n",
		"alice@localhost",
	}
	for _, raw := range invalidEmails {
		if _, _, _, err := NormalizeEmail(raw); err == nil {
			t.Fatalf("mengharapkan error untuk email tidak valid %q", raw)
		}
	}
}

func TestValidatePasswordAndQuota(t *testing.T) {
	if err := ValidatePassword("Aman123!"); err != nil {
		t.Fatalf("password 8 byte sah ditolak: %v", err)
	}
	if err := ValidatePassword(strings.Repeat("a", 72)); err != nil {
		t.Fatalf("password 72 byte sah ditolak: %v", err)
	}
	if err := ValidatePassword("1234567"); err == nil {
		t.Fatal("password 7 byte harus ditolak")
	}
	if err := ValidatePassword(strings.Repeat("a", 73)); err == nil {
		t.Fatal("password 73 byte harus ditolak agar bcrypt tidak memotong diam-diam")
	}
	for _, bad := range []string{"abcd\x00efgh", "abcd\refgh", "abcd\nefgh"} {
		if err := ValidatePassword(bad); err == nil {
			t.Fatalf("password dengan karakter kontrol %q harus ditolak", bad)
		}
	}

	// Pastikan validasi kuota menerima 0..1048576 dan menolak nilai di luar rentang.
	for _, ok := range []int{0, 512, 1048576} {
		if err := ValidateQuotaMB(ok); err != nil {
			t.Fatalf("kuota %d seharusnya sah: %v", ok, err)
		}
	}
	for _, bad := range []int{-1, 1048577} {
		if err := ValidateQuotaMB(bad); err == nil {
			t.Fatalf("kuota %d seharusnya ditolak", bad)
		}
	}
}

func TestValidateSelectorAndQueueID(t *testing.T) {
	sel, err := ValidateSelector("FP202612-Main")
	if err != nil || sel != "fp202612-main" {
		t.Fatalf("selector sah gagal dinormalisasi: (%q, %v)", sel, err)
	}
	for _, bad := range []string{"", "-fp", "fp-", "fp_2026", "fp;id", "fp\n", strings.Repeat("a", 33)} {
		if _, err := ValidateSelector(bad); err == nil {
			t.Fatalf("selector %q seharusnya ditolak", bad)
		}
	}

	for _, ok := range []string{"4X9abc", "ABCDEF1234567890abcd"} {
		if err := ValidateQueueID(ok); err != nil {
			t.Fatalf("queue ID sah %q ditolak: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "ABC12", "ABC123;rm", "ABC123\n", "ABC 123", strings.Repeat("A", 21)} {
		if err := ValidateQueueID(bad); err == nil {
			t.Fatalf("queue ID %q seharusnya ditolak", bad)
		}
	}
}

func TestValidateSPFDMARCAndRelay(t *testing.T) {
	for _, ok := range []string{"~all", "-all", "?all"} {
		if err := ValidateSPFPolicy(ok); err != nil {
			t.Fatalf("kebijakan SPF %q seharusnya sah: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "+all", "all", "~all\n"} {
		if err := ValidateSPFPolicy(bad); err == nil {
			t.Fatalf("kebijakan SPF %q seharusnya ditolak", bad)
		}
	}

	inc, err := ValidateSPFInclude("_SPF.Google.com.")
	if err != nil || inc != "_spf.google.com" {
		t.Fatalf("include SPF dengan underscore gagal: (%q, %v)", inc, err)
	}
	if _, err := ValidateSPFInclude("spf.protection.outlook.com"); err != nil {
		t.Fatalf("include SPF outlook ditolak: %v", err)
	}
	for _, bad := range []string{"", "bad..spf.com", "localhost", "192.0.2.1", "spf.com;id", "-bad.spf.com"} {
		if _, err := ValidateSPFInclude(bad); err == nil {
			t.Fatalf("include SPF %q seharusnya ditolak", bad)
		}
	}

	validDMARC := DMARCPolicyInput{
		SPFPolicy:      "~all",
		SPFIncludes:    []string{"_spf.google.com"},
		DMARCPolicy:    "quarantine",
		DMARCPct:       100,
		DMARCAdkim:     "r",
		DMARCAspf:      "s",
		DMARCRua:       "dmarc@example.com",
		DMARCRuf:       "mailto:forensic@example.com",
		CatchAllTarget: "catch@example.com",
	}
	if err := ValidateDMARCPolicy(validDMARC); err != nil {
		t.Fatalf("kebijakan DMARC sah ditolak: %v", err)
	}

	badPolicy := validDMARC
	badPolicy.DMARCPolicy = "allow"
	if err := ValidateDMARCPolicy(badPolicy); err == nil {
		t.Fatal("dmarc_policy tidak sah harus ditolak")
	}

	badPct := validDMARC
	badPct.DMARCPct = 0
	if err := ValidateDMARCPolicy(badPct); err == nil {
		t.Fatal("dmarc_pct 0 harus ditolak")
	}

	badAlign := validDMARC
	badAlign.DMARCAdkim = "x"
	if err := ValidateDMARCPolicy(badAlign); err == nil {
		t.Fatal("dmarc_adkim tidak sah harus ditolak")
	}

	badRua := validDMARC
	badRua.DMARCRua = "https://evil.example.com/rua"
	if err := ValidateDMARCPolicy(badRua); err == nil {
		t.Fatal("rua non-mailto harus ditolak")
	}

	badCatchAll := validDMARC
	badCatchAll.CatchAllTarget = "bukan-email"
	if err := ValidateDMARCPolicy(badCatchAll); err == nil {
		t.Fatal("catch_all_target tidak sah harus ditolak")
	}

	// Relay kosong menandakan dinonaktifkan.
	if err := ValidateRelayHost("", 0); err != nil {
		t.Fatalf("relay kosong harus dianggap nonaktif: %v", err)
	}
	if err := ValidateRelayHost("smtp.resend.com", 587); err != nil {
		t.Fatalf("relay FQDN sah ditolak: %v", err)
	}
	if err := ValidateRelayHost("192.0.2.50", 465); err != nil {
		t.Fatalf("relay IPv4 sah ditolak: %v", err)
	}
	if err := ValidateRelayHost("2001:db8::50", 587); err != nil {
		t.Fatalf("relay IPv6 sah ditolak: %v", err)
	}
	for _, tc := range []struct {
		host string
		port int
	}{
		{host: "[smtp.resend.com]", port: 587},
		{host: "smtp.resend.com\r\n", port: 587},
		{host: "smtp resend.com", port: 587},
		{host: "smtp.resend.com", port: 0},
		{host: "smtp.resend.com", port: 65536},
		{host: "localhost", port: 25},
	} {
		if err := ValidateRelayHost(tc.host, tc.port); err == nil {
			t.Fatalf("relay (%q, %d) seharusnya ditolak", tc.host, tc.port)
		}
	}
}

func TestPasswordHashingAndGeneration(t *testing.T) {
	// Uji helper dengan cost minimum agar unit test berjalan cepat sekaligus memeriksa format {BLF-CRYPT}.
	fastHash, err := hashMailboxPasswordWithCost("KuatBanget#2026", bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hashMailboxPasswordWithCost gagal: %v", err)
	}
	if !strings.HasPrefix(fastHash, BLFCryptPrefix) {
		t.Fatalf("hash tidak memiliki prefiks %s: %q", BLFCryptPrefix, fastHash)
	}
	if !VerifyMailboxPassword(fastHash, "KuatBanget#2026") {
		t.Fatal("VerifyMailboxPassword gagal memverifikasi password benar")
	}
	rawOnly := strings.TrimPrefix(fastHash, BLFCryptPrefix)
	if !VerifyMailboxPassword(rawOnly, "KuatBanget#2026") {
		t.Fatal("VerifyMailboxPassword harus menerima hash tanpa prefiks opsional")
	}
	if VerifyMailboxPassword(fastHash, "PasswordSalah#1") {
		t.Fatal("VerifyMailboxPassword tidak boleh lolos pada password salah")
	}
	if VerifyMailboxPassword(fastHash, strings.Repeat("a", 73)) {
		t.Fatal("VerifyMailboxPassword harus menolak password > 72 byte")
	}

	// Uji fungsi publik produksi (cost 12) sekali agar jalur lengkap terverifikasi.
	prodHash, err := HashMailboxPassword("ProduksiAman!2026")
	if err != nil {
		t.Fatalf("HashMailboxPassword gagal: %v", err)
	}
	cost, err := bcrypt.Cost([]byte(strings.TrimPrefix(prodHash, BLFCryptPrefix)))
	if err != nil || cost != BcryptCost {
		t.Fatalf("cost bcrypt produksi dapat (%d, %v), ingin %d", cost, err, BcryptCost)
	}
	if !VerifyMailboxPassword(prodHash, "ProduksiAman!2026") {
		t.Fatal("verifikasi hash produksi gagal")
	}
	if _, err := HashMailboxPassword("pendek"); err == nil {
		t.Fatal("HashMailboxPassword harus menolak password < 8 byte")
	}

	// Uji generator password default, batas bawah, dan batas atas.
	pwDefault, err := GenerateStrongPassword(0)
	if err != nil {
		t.Fatalf("GenerateStrongPassword(0) gagal: %v", err)
	}
	if len(pwDefault) != 18 {
		t.Fatalf("panjang default dapat %d, ingin 18", len(pwDefault))
	}
	pwMin, err := GenerateStrongPassword(4)
	if err != nil || len(pwMin) != 12 {
		t.Fatalf("clamp minimum gagal: len=%d err=%v", len(pwMin), err)
	}
	pwMax, err := GenerateStrongPassword(99)
	if err != nil || len(pwMax) != 48 {
		t.Fatalf("clamp maksimum gagal: len=%d err=%v", len(pwMax), err)
	}

	for _, pw := range []string{pwDefault, pwMin, pwMax} {
		if !strings.ContainsAny(pw, charsetUpper) ||
			!strings.ContainsAny(pw, charsetLower) ||
			!strings.ContainsAny(pw, charsetDigit) ||
			!strings.ContainsAny(pw, charsetSymbol) {
			t.Fatalf("password %q tidak memenuhi seluruh kelas karakter wajib", pw)
		}
		if strings.ContainsAny(pw, ":\r\n*\"'") {
			t.Fatalf("password %q mengandung karakter terlarang bagi passwd-file/shell", pw)
		}
	}
}
