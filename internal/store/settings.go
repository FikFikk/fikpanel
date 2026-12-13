package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// GetSetting mengambil nilai setting berdasarkan key (otomatis mendekripsi nilai terenkripsi), string kosong jika belum ada
func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("gagal membaca setting %s: %w", key, err)
	}
	if IsSecretEncrypted(value) {
		plain, decErr := s.DecryptSecret(value)
		if decErr != nil {
			return "", fmt.Errorf("gagal mendekripsi setting %s: %w", key, decErr)
		}
		return plain, nil
	}
	return value, nil
}

// SetSetting menyimpan atau memperbarui nilai setting (otomatis mengenkripsi AES-256-GCM untuk kunci sensitif)
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	storedVal := value
	if isSensitiveSettingKey(key) && value != "" {
		enc, err := s.EncryptSecret(value)
		if err != nil {
			return fmt.Errorf("gagal mengenkripsi setting %s: %w", key, err)
		}
		storedVal = enc
	}
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		key, storedVal)
	if err != nil {
		return fmt.Errorf("gagal menyimpan setting %s: %w", key, err)
	}
	return nil
}
