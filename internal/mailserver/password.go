package mailserver

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

const (
	// BcryptCost adalah cost default bcrypt untuk hash password mailbox produksi.
	BcryptCost = 12
	// BLFCryptPrefix adalah prefiks skema native Dovecot 2.3+ untuk hash bcrypt.
	BLFCryptPrefix = "{BLF-CRYPT}"

	defaultPasswordLength = 18
	minGeneratedLength    = 12
	maxGeneratedLength    = 48

	charsetUpper = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	charsetLower = "abcdefghijklmnopqrstuvwxyz"
	charsetDigit = "0123456789"
	// Karakter simbol aman: mengecualikan ':', '\n', '*', dan tanda kutip agar aman bagi passwd-file dan shell.
	charsetSymbol = "!@#%^&-_+="
)

// HashMailboxPassword memvalidasi password lalu menghasilkan hash berformat native Dovecot {BLF-CRYPT}.
func HashMailboxPassword(plain string) (string, error) {
	if err := ValidatePassword(plain); err != nil {
		return "", err
	}
	return hashMailboxPasswordWithCost(plain, BcryptCost)
}

// hashMailboxPasswordWithCost adalah helper internal agar unit test dapat memakai cost rendah yang cepat.
func hashMailboxPasswordWithCost(plain string, cost int) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(plain), cost)
	if err != nil {
		return "", fmt.Errorf("gagal melakukan hash password mailbox: %w", err)
	}
	return BLFCryptPrefix + string(hash), nil
}

// VerifyMailboxPassword memverifikasi password teks biasa terhadap hash bcrypt dengan atau tanpa prefiks {BLF-CRYPT}.
func VerifyMailboxPassword(storedHash, plain string) bool {
	if plain == "" || len(plain) > maxPasswordBytes || strings.ContainsAny(plain, "\x00\r\n") {
		return false
	}
	rawHash := strings.TrimPrefix(storedHash, BLFCryptPrefix)
	if rawHash == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(rawHash), []byte(plain)) == nil
}

// randIndex mengambil satu indeks acak kriptografis pada rentang [0, max).
func randIndex(max int) (int, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0, fmt.Errorf("gagal membangkitkan angka acak kriptografis: %w", err)
	}
	return int(n.Int64()), nil
}

// GenerateStrongPassword membangkitkan password acak kriptografis dengan panjang 12..48 karakter (default 18).
// Password dijamin memiliki minimal satu huruf besar, huruf kecil, angka, dan simbol aman.
func GenerateStrongPassword(length int) (string, error) {
	if length <= 0 {
		length = defaultPasswordLength
	} else if length < minGeneratedLength {
		length = minGeneratedLength
	} else if length > maxGeneratedLength {
		length = maxGeneratedLength
	}

	allChars := charsetUpper + charsetLower + charsetDigit + charsetSymbol
	buf := make([]byte, length)

	requiredSets := []string{charsetUpper, charsetLower, charsetDigit, charsetSymbol}
	for i, set := range requiredSets {
		idx, err := randIndex(len(set))
		if err != nil {
			return "", err
		}
		buf[i] = set[idx]
	}

	for i := len(requiredSets); i < length; i++ {
		idx, err := randIndex(len(allChars))
		if err != nil {
			return "", err
		}
		buf[i] = allChars[idx]
	}

	// Acak urutan karakter memakai Fisher-Yates agar posisi kelas wajib tidak dapat diprediksi.
	for i := len(buf) - 1; i > 0; i-- {
		j, err := randIndex(i + 1)
		if err != nil {
			return "", err
		}
		buf[i], buf[j] = buf[j], buf[i]
	}

	return string(buf), nil
}
