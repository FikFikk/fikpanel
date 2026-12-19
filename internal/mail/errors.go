package mail

import (
	"errors"
	"fmt"
)

// Sentinel error dipetakan ke status HTTP di lapisan server
var (
	ErrAuthFailed  = errors.New("login ke server email ditolak")
	ErrNotFound    = errors.New("pesan atau folder tidak ditemukan")
	ErrTooLarge    = errors.New("ukuran melebihi batas")
	ErrBlockedHost = errors.New("alamat server email diblokir kebijakan keamanan")
	ErrInvalid     = errors.New("input tidak valid")
	ErrRateLimited = errors.New("terlalu banyak pengiriman, coba lagi sebentar")
	ErrUnavailable = errors.New("server email tidak dapat dihubungi")
)

// invalidf membungkus pesan validasi agar tetap dikenali errors.Is(err, ErrInvalid)
func invalidf(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}
