package mailserver

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDefaultSelector(t *testing.T) {
	// Gunakan waktu non-UTC yang melintasi pergantian bulan dalam UTC untuk memastikan konversi UTC.
	ts := time.Date(2026, time.November, 30, 23, 30, 0, 0, time.FixedZone("WIB", -2*3600))
	got := DefaultSelector(ts)
	if got != "fp202612" {
		t.Fatalf("selector UTC dapat %q, ingin %q", got, "fp202612")
	}
}

func TestGenerateDKIMKey(t *testing.T) {
	if _, _, _, err := GenerateDKIMKey("selector_invalid!"); err == nil {
		t.Fatal("GenerateDKIMKey harus menolak selector tidak valid")
	}

	privPEM, pubB64, txtVal, err := GenerateDKIMKey("fp202612")
	if err != nil {
		t.Fatalf("GenerateDKIMKey gagal: %v", err)
	}

	block, rest := pem.Decode(privPEM)
	if block == nil || len(rest) != 0 {
		t.Fatal("kunci privat PEM DKIM tidak valid")
	}
	if block.Type != "RSA PRIVATE KEY" {
		t.Fatalf("tipe blok PEM dapat %q, ingin %q", block.Type, "RSA PRIVATE KEY")
	}

	privKey, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		t.Fatalf("gagal mem-parse kunci privat PKCS#1: %v", err)
	}
	if privKey.N.BitLen() != 2048 {
		t.Fatalf("panjang kunci RSA dapat %d bit, ingin 2048 bit", privKey.N.BitLen())
	}

	expectedPrefix := "v=DKIM1; k=rsa; p="
	if !strings.HasPrefix(txtVal, expectedPrefix) {
		t.Fatalf("nilai TXT DKIM tidak berawalan %q: %q", expectedPrefix, txtVal)
	}
	if txtVal != expectedPrefix+pubB64 {
		t.Fatal("nilai TXT DKIM tidak cocok dengan kunci publik base64")
	}

	pubDER, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil {
		t.Fatalf("gagal mendekode kunci publik base64: %v", err)
	}
	parsedPub, err := x509.ParsePKIXPublicKey(pubDER)
	if err != nil {
		t.Fatalf("gagal mem-parse kunci publik PKIX: %v", err)
	}
	rsaPub, ok := parsedPub.(*rsa.PublicKey)
	if !ok {
		t.Fatal("kunci publik DKIM bukan RSA")
	}
	if !privKey.PublicKey.Equal(rsaPub) {
		t.Fatal("kunci publik DKIM tidak cocok dengan kunci privat yang dibangkitkan")
	}
}

func TestSplitTXTRecordChunks(t *testing.T) {
	if got := SplitTXTRecordChunks(""); len(got) != 0 {
		t.Fatalf("string kosong harus menghasilkan slice kosong, dapat %d", len(got))
	}

	exact := strings.Repeat("A", 255)
	chunks := SplitTXTRecordChunks(exact)
	if len(chunks) != 1 || len(chunks[0]) != 255 {
		t.Fatalf("string 255 byte seharusnya 1 chunk, dapat %d chunk", len(chunks))
	}

	longVal := strings.Repeat("B", 412)
	chunks = SplitTXTRecordChunks(longVal)
	if len(chunks) != 2 || len(chunks[0]) != 255 || len(chunks[1]) != 157 {
		t.Fatalf("pemecahan 412 byte tidak sesuai: len=%d", len(chunks))
	}
	if strings.Join(chunks, "") != longVal {
		t.Fatal("gabungan chunk TXT tidak identik dengan nilai asli")
	}
}

func TestWriteDKIMPrivateKey(t *testing.T) {
	tmpDir := t.TempDir()
	keyPath := filepath.Join(tmpDir, "dkim", "example.com.key")
	content := []byte("-----BEGIN RSA PRIVATE KEY-----\nTEST\n-----END RSA PRIVATE KEY-----\n")

	if err := WriteDKIMPrivateKey("", content); err == nil {
		t.Fatal("path kosong harus ditolak")
	}
	if err := WriteDKIMPrivateKey(keyPath, nil); err == nil {
		t.Fatal("isi kosong harus ditolak")
	}
	if err := WriteDKIMPrivateKey(keyPath+"\n", content); err == nil {
		t.Fatal("path dengan newline harus ditolak")
	}

	if err := WriteDKIMPrivateKey(keyPath, content); err != nil {
		t.Fatalf("WriteDKIMPrivateKey gagal: %v", err)
	}

	got, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("gagal membaca kembali kunci DKIM: %v", err)
	}
	if string(got) != string(content) {
		t.Fatalf("isi berkas tidak cocok: dapat %q", string(got))
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(keyPath)
		if err != nil {
			t.Fatalf("stat kunci DKIM gagal: %v", err)
		}
		if info.Mode().Perm() != 0640 {
			t.Fatalf("izin berkas dapat %04o, ingin 0640", info.Mode().Perm())
		}
	}

	entries, err := os.ReadDir(filepath.Dir(keyPath))
	if err != nil {
		t.Fatalf("ReadDir gagal: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("ditemukan berkas sementara tersisa di direktori kunci: %d berkas", len(entries))
	}
}
