package mailserver

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// Panjang kunci RSA DKIM standar industri untuk deliverability modern
	dkimKeyBits = 2048
	// Batas panjang satu string karakter di dalam record DNS TXT sesuai RFC 1035
	maxTXTRecordChunkLen = 255
)

// DefaultSelector mengembalikan selector DKIM default bulanan dalam format fpYYYYMM (UTC).
func DefaultSelector(now time.Time) string {
	return "fp" + now.UTC().Format("200601")
}

// GenerateDKIMKey membangkitkan pasangan kunci RSA 2048-bit untuk penandatanganan DKIM domain.
// Kunci privat dikembalikan dalam format PKCS#1 PEM agar kompatibel luas dengan Rspamd dan OpenDKIM.
func GenerateDKIMKey(selector string) (privPEM []byte, pubBase64 string, txtValue string, err error) {
	if _, err = ValidateSelector(selector); err != nil {
		return nil, "", "", err
	}

	key, err := rsa.GenerateKey(rand.Reader, dkimKeyBits)
	if err != nil {
		return nil, "", "", fmt.Errorf("gagal membangkitkan kunci RSA DKIM %d-bit: %w", dkimKeyBits, err)
	}

	privDER := x509.MarshalPKCS1PrivateKey(key)
	privPEM = pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: privDER,
	})

	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, "", "", fmt.Errorf("gagal mengenkode kunci publik DKIM: %w", err)
	}

	pubBase64 = base64.StdEncoding.EncodeToString(pubDER)
	txtValue = "v=DKIM1; k=rsa; p=" + pubBase64
	return privPEM, pubBase64, txtValue, nil
}

// SplitTXTRecordChunks memecah nilai record TXT menjadi potongan maksimum 255 byte sesuai RFC 1035.
func SplitTXTRecordChunks(value string) []string {
	if len(value) == 0 {
		return []string{}
	}

	chunks := make([]string, 0, (len(value)+maxTXTRecordChunkLen-1)/maxTXTRecordChunkLen)
	for start := 0; start < len(value); start += maxTXTRecordChunkLen {
		end := start + maxTXTRecordChunkLen
		if end > len(value) {
			end = len(value)
		}
		chunks = append(chunks, value[start:end])
	}
	return chunks
}

// WriteDKIMPrivateKey menulis kunci privat DKIM secara atomik melalui berkas sementara dengan izin 0640.
func WriteDKIMPrivateKey(path string, pemBytes []byte) error {
	if path == "" {
		return errors.New("path berkas kunci privat DKIM tidak boleh kosong")
	}
	if strings.ContainsAny(path, "\x00\r\n") {
		return errors.New("path berkas kunci privat DKIM mengandung karakter tidak valid")
	}
	if len(pemBytes) == 0 {
		return errors.New("isi kunci privat DKIM tidak boleh kosong")
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return fmt.Errorf("gagal membuat direktori kunci DKIM: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".dkim-*.tmp")
	if err != nil {
		return fmt.Errorf("gagal membuat berkas sementara kunci DKIM: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(pemBytes); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gagal menulis kunci privat DKIM: %w", err)
	}
	if err := tmp.Chmod(0640); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gagal mengatur izin berkas kunci privat DKIM: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gagal menyinkronkan berkas kunci privat DKIM ke disk: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("gagal menutup berkas sementara kunci DKIM: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("gagal memindahkan berkas kunci privat DKIM ke lokasi akhir: %w", err)
	}

	// Pastikan daemon Rspamd (_rspamd/rspamd) dapat membaca direktori dan kunci privat DKIM 0640 pada Linux.
	chownToAnyGroup(dir, "_rspamd", "rspamd")
	chownToAnyGroup(path, "_rspamd", "rspamd")

	cleanup = false
	return nil
}
