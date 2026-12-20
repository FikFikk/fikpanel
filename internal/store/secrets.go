package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	secretEncPrefix = "enc:v1:"
	panelKeyFile    = ".panel.key"
)

// isSensitiveSettingKey menentukan kunci tabel settings yang nilainya wajib dienkripsi AES-256-GCM saat disimpan
func isSensitiveSettingKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "github_token",
		"docker.registries",
		"telegram_bot_token",
		"smtp_password",
		"cloudflare_api_token",
		"cloudflare_api_key",
		"backup_s3_secret_key",
		"mailserver_relay_password",
		"mailserver_master_secret":
		return true
	default:
		return false
	}
}

// initSecretKey memuat atau membangkitkan master key 256-bit pada berkas terpisah 0600 (<dataDir>/.panel.key) di luar SQLite
func (s *Store) initSecretKey() error {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()

	if len(s.secretKey) == 32 {
		return nil
	}

	// Database dalam memori (unit test) menggunakan kunci acak sementara di RAM
	if s.dbPath == "" || s.dbPath == ":memory:" || strings.HasPrefix(s.dbPath, "file:") {
		key := make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, key); err != nil {
			return fmt.Errorf("gagal membangkitkan kunci enkripsi memori: %w", err)
		}
		s.secretKey = key
		return nil
	}

	dir := filepath.Dir(s.dbPath)
	keyPath := filepath.Join(dir, panelKeyFile)

	// 1. Muat kunci dari berkas eksternal jika sudah ada
	if raw, err := os.ReadFile(keyPath); err == nil {
		if decoded, decErr := hex.DecodeString(strings.TrimSpace(string(raw))); decErr == nil && len(decoded) == 32 {
			_ = os.Chmod(keyPath, 0o600)
			s.secretKey = decoded
			return nil
		}
	}

	// 2. Bangkitkan master key 256-bit baru dan tulis atomik berizin 0600
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return fmt.Errorf("gagal membangkitkan master key panel: %w", err)
	}
	hexKey := hex.EncodeToString(key) + "\n"

	f, err := os.OpenFile(keyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			// Proses lain baru saja menulis file secara bersamaan; baca kembali
			if raw, rErr := os.ReadFile(keyPath); rErr == nil {
				if decoded, decErr := hex.DecodeString(strings.TrimSpace(string(raw))); decErr == nil && len(decoded) == 32 {
					s.secretKey = decoded
					return nil
				}
			}
		}
		return fmt.Errorf("gagal membuat berkas master key %s: %w", keyPath, err)
	}
	if _, wErr := f.WriteString(hexKey); wErr != nil {
		_ = f.Close()
		_ = os.Remove(keyPath)
		return fmt.Errorf("gagal menulis master key panel: %w", wErr)
	}
	_ = f.Sync()
	_ = f.Close()
	_ = os.Chmod(keyPath, 0o600)

	s.secretKey = key
	return nil
}

// SecretKeyPath mengembalikan lokasi berkas master key eksternal (kosong untuk database in-memory)
func (s *Store) SecretKeyPath() string {
	if s.dbPath == "" || s.dbPath == ":memory:" || strings.HasPrefix(s.dbPath, "file:") {
		return ""
	}
	return filepath.Join(filepath.Dir(s.dbPath), panelKeyFile)
}

// IsSecretEncrypted memeriksa apakah string sudah berada dalam format ciphertext AES-256-GCM
func IsSecretEncrypted(val string) bool {
	return strings.HasPrefix(val, secretEncPrefix)
}

// EncryptSecret mengenkripsi nilai sensitif dengan AES-256-GCM; idempoten untuk string kosong atau yang sudah terenkripsi
func (s *Store) EncryptSecret(plain string) (string, error) {
	if plain == "" || strings.HasPrefix(plain, secretEncPrefix) {
		return plain, nil
	}
	s.keyMu.RLock()
	key := s.secretKey
	s.keyMu.RUnlock()
	if len(key) != 32 {
		if err := s.initSecretKey(); err != nil {
			return "", err
		}
		s.keyMu.RLock()
		key = s.secretKey
		s.keyMu.RUnlock()
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("gagal inisialisasi cipher AES: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("gagal inisialisasi AES-GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("gagal membangkitkan nonce enkripsi: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return secretEncPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptSecret mendekripsi nilai ciphertext AES-256-GCM; tetap kompatibel mundur untuk data plaintext lama
func (s *Store) DecryptSecret(stored string) (string, error) {
	if stored == "" || !strings.HasPrefix(stored, secretEncPrefix) {
		return stored, nil
	}
	s.keyMu.RLock()
	key := s.secretKey
	s.keyMu.RUnlock()
	if len(key) != 32 {
		return "", fmt.Errorf("master key enkripsi belum diinisialisasi")
	}

	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, secretEncPrefix))
	if err != nil {
		return "", fmt.Errorf("gagal decode ciphertext base64: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("gagal inisialisasi cipher AES: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("gagal inisialisasi AES-GCM: %w", err)
	}
	if len(raw) < gcm.NonceSize() {
		return "", fmt.Errorf("ciphertext rusak (ukuran kurang dari nonce)")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return "", fmt.Errorf("gagal mendekripsi rahasia (master key tidak cocok atau data rusak): %w", err)
	}
	return string(plain), nil
}

// decryptOrFallback mendekripsi kolom rahasia secara aman; bila gagal (misal setelah restore parsial), mengembalikan string kosong agar tidak membocorkan ciphertext mentah
func (s *Store) decryptOrFallback(stored string) string {
	if stored == "" {
		return ""
	}
	out, err := s.DecryptSecret(stored)
	if err != nil {
		return ""
	}
	return out
}

// migratePlaintextSecrets memigrasikan seluruh kolom rahasia plaintext lama di SQLite menjadi ciphertext AES-256-GCM secara otomatis & idempoten
func (s *Store) migratePlaintextSecrets(ctx context.Context) {
	type rowPair struct {
		id  int64
		val string
	}

	encryptIntKeyed := func(selectSQL, updateSQL string) {
		rows, err := s.db.QueryContext(ctx, selectSQL)
		if err != nil {
			return
		}
		var pending []rowPair
		for rows.Next() {
			var p rowPair
			if rows.Scan(&p.id, &p.val) == nil && p.val != "" && !IsSecretEncrypted(p.val) {
				pending = append(pending, p)
			}
		}
		_ = rows.Close()
		for _, p := range pending {
			if enc, err := s.EncryptSecret(p.val); err == nil {
				_, _ = s.db.ExecContext(ctx, updateSQL, enc, p.id)
			}
		}
	}

	// 1. databases.password
	encryptIntKeyed(
		`SELECT id, password FROM databases WHERE password IS NOT NULL AND password != ''`,
		`UPDATE databases SET password = ? WHERE id = ?`,
	)
	// 2. backup_configs.s3_secret_key
	encryptIntKeyed(
		`SELECT id, s3_secret_key FROM backup_configs WHERE s3_secret_key IS NOT NULL AND s3_secret_key != ''`,
		`UPDATE backup_configs SET s3_secret_key = ? WHERE id = ?`,
	)
	// 3. ai_providers.api_key
	encryptIntKeyed(
		`SELECT id, api_key FROM ai_providers WHERE api_key IS NOT NULL AND api_key != ''`,
		`UPDATE ai_providers SET api_key = ? WHERE id = ?`,
	)
	// 4. site_deploy_configs.webhook_secret
	encryptIntKeyed(
		`SELECT site_id, webhook_secret FROM site_deploy_configs WHERE webhook_secret IS NOT NULL AND webhook_secret != ''`,
		`UPDATE site_deploy_configs SET webhook_secret = ? WHERE site_id = ?`,
	)
	// 5. cloudflare_configs.api_token
	encryptIntKeyed(
		`SELECT id, api_token FROM cloudflare_configs WHERE api_token IS NOT NULL AND api_token != ''`,
		`UPDATE cloudflare_configs SET api_token = ? WHERE id = ?`,
	)
	// 6. system_webhooks.webhook_url (menyimpan token bot Telegram dan rahasia webhook Discord)
	encryptIntKeyed(
		`SELECT id, webhook_url FROM system_webhooks WHERE webhook_url IS NOT NULL AND webhook_url != ''`,
		`UPDATE system_webhooks SET webhook_url = ? WHERE id = ?`,
	)

	// 7. acme_dns_providers.credentials_json (kunci primer teks)
	if rows, err := s.db.QueryContext(ctx, `SELECT provider, credentials_json FROM acme_dns_providers WHERE credentials_json IS NOT NULL AND credentials_json != ''`); err == nil {
		type strPair struct{ k, v string }
		var pending []strPair
		for rows.Next() {
			var p strPair
			if rows.Scan(&p.k, &p.v) == nil && p.v != "" && !IsSecretEncrypted(p.v) {
				pending = append(pending, p)
			}
		}
		_ = rows.Close()
		for _, p := range pending {
			if enc, err := s.EncryptSecret(p.v); err == nil {
				_, _ = s.db.ExecContext(ctx, `UPDATE acme_dns_providers SET credentials_json = ? WHERE provider = ?`, enc, p.k)
			}
		}
	}

	// 8. settings.value untuk kunci sensitif (github_token, docker.registries, dll.)
	if rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings WHERE value IS NOT NULL AND value != ''`); err == nil {
		type strPair struct{ k, v string }
		var pending []strPair
		for rows.Next() {
			var p strPair
			if rows.Scan(&p.k, &p.v) == nil && isSensitiveSettingKey(p.k) && p.v != "" && !IsSecretEncrypted(p.v) {
				pending = append(pending, p)
			}
		}
		_ = rows.Close()
		for _, p := range pending {
			if enc, err := s.EncryptSecret(p.v); err == nil {
				_, _ = s.db.ExecContext(ctx, `UPDATE settings SET value = ? WHERE key = ?`, enc, p.k)
			}
		}
	}
}

