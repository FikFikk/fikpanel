package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrMailAccountNotFound dikembalikan bila akun tidak ada atau bukan milik pengguna pemanggil
	ErrMailAccountNotFound = errors.New("akun email tidak ditemukan")
	// ErrMailAccountExists dikembalikan bila alamat email sudah terdaftar untuk pengguna yang sama
	ErrMailAccountExists = errors.New("alamat email sudah terdaftar")
)

// MailAccount adalah konfigurasi akun IMAP/SMTP milik satu pengguna panel
type MailAccount struct {
	ID           int64  `json:"id"`
	UserID       int64  `json:"-"`
	Label        string `json:"label"`
	Email        string `json:"email"`
	DisplayName  string `json:"display_name"`
	IMAPHost     string `json:"imap_host"`
	IMAPPort     int    `json:"imap_port"`
	IMAPSecurity string `json:"imap_security"`
	SMTPHost     string `json:"smtp_host"`
	SMTPPort     int    `json:"smtp_port"`
	SMTPSecurity string `json:"smtp_security"`
	Username     string `json:"username"`
	Password     string `json:"-"` // plaintext hanya hidup di memori, tidak pernah diserialisasi
	Signature    string `json:"signature"`
	RemoteImages string `json:"remote_images"`
	SaveSent     bool   `json:"save_sent"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

const mailAccountCols = `id, user_id, label, email, display_name, imap_host, imap_port, imap_security,
	smtp_host, smtp_port, smtp_security, username, password_enc, signature, remote_images, save_sent, created_at, updated_at`

type rowScanner interface{ Scan(dest ...any) error }

// scanMailAccount memetakan satu baris ke struct dan mengembalikan password terenkripsi apa adanya
func scanMailAccount(row rowScanner) (*MailAccount, string, error) {
	var a MailAccount
	var enc string
	var saveSent int
	err := row.Scan(&a.ID, &a.UserID, &a.Label, &a.Email, &a.DisplayName, &a.IMAPHost, &a.IMAPPort, &a.IMAPSecurity,
		&a.SMTPHost, &a.SMTPPort, &a.SMTPSecurity, &a.Username, &enc, &a.Signature, &a.RemoteImages, &saveSent,
		&a.CreatedAt, &a.UpdatedAt)
	a.SaveSent = saveSent == 1
	return &a, enc, err
}

// boolInt mengonversi nilai boolean ke integer SQLite (1 atau 0)
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ListMailAccounts mengembalikan akun milik pengguna tanpa mendekripsi password
func (s *Store) ListMailAccounts(ctx context.Context, userID int64) ([]MailAccount, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+mailAccountCols+" FROM mail_accounts WHERE user_id = ? ORDER BY id", userID)
	if err != nil {
		return nil, fmt.Errorf("gagal membaca akun email: %w", err)
	}
	defer rows.Close()

	out := []MailAccount{}
	for rows.Next() {
		a, _, err := scanMailAccount(rows)
		if err != nil {
			return nil, fmt.Errorf("gagal memetakan akun email: %w", err)
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// GetMailAccount memuat satu akun beserta password terdekripsi setelah memverifikasi kepemilikan
func (s *Store) GetMailAccount(ctx context.Context, userID, id int64) (*MailAccount, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+mailAccountCols+" FROM mail_accounts WHERE id = ? AND user_id = ?", id, userID)
	a, enc, err := scanMailAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMailAccountNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gagal membaca akun email: %w", err)
	}
	plain, err := s.DecryptSecret(enc)
	if err != nil {
		return nil, fmt.Errorf("gagal mendekripsi kredensial akun email: %w", err)
	}
	a.Password = plain
	return a, nil
}

// CreateMailAccount menyimpan akun baru dengan password terenkripsi AES-256-GCM
func (s *Store) CreateMailAccount(ctx context.Context, a *MailAccount) (int64, error) {
	enc, err := s.EncryptSecret(a.Password)
	if err != nil {
		return 0, fmt.Errorf("gagal mengenkripsi password akun email: %w", err)
	}
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx, `INSERT INTO mail_accounts
		(user_id, label, email, display_name, imap_host, imap_port, imap_security, smtp_host, smtp_port, smtp_security,
		 username, password_enc, signature, remote_images, save_sent, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.UserID, a.Label, a.Email, a.DisplayName, a.IMAPHost, a.IMAPPort, a.IMAPSecurity, a.SMTPHost, a.SMTPPort,
		a.SMTPSecurity, a.Username, enc, a.Signature, a.RemoteImages, boolInt(a.SaveSent), now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, ErrMailAccountExists
		}
		return 0, fmt.Errorf("gagal menyimpan akun email: %w", err)
	}
	a.CreatedAt, a.UpdatedAt = now, now
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("gagal membaca ID akun email: %w", err)
	}
	a.ID = id
	return id, nil
}

// UpdateMailAccount memperbarui akun milik pengguna; password hanya diganti bila a.Password tidak kosong
func (s *Store) UpdateMailAccount(ctx context.Context, a *MailAccount) error {
	now := time.Now().Unix()
	args := []any{a.Label, a.Email, a.DisplayName, a.IMAPHost, a.IMAPPort, a.IMAPSecurity, a.SMTPHost, a.SMTPPort,
		a.SMTPSecurity, a.Username, a.Signature, a.RemoteImages, boolInt(a.SaveSent), now}
	q := `UPDATE mail_accounts SET label = ?, email = ?, display_name = ?, imap_host = ?, imap_port = ?, imap_security = ?,
		smtp_host = ?, smtp_port = ?, smtp_security = ?, username = ?, signature = ?, remote_images = ?, save_sent = ?, updated_at = ?`
	if a.Password != "" {
		enc, err := s.EncryptSecret(a.Password)
		if err != nil {
			return fmt.Errorf("gagal mengenkripsi password akun email: %w", err)
		}
		q += ", password_enc = ?"
		args = append(args, enc)
	}
	q += " WHERE id = ? AND user_id = ?"
	args = append(args, a.ID, a.UserID)

	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return ErrMailAccountExists
		}
		return fmt.Errorf("gagal memperbarui akun email: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("gagal memeriksa hasil pembaruan akun email: %w", err)
	}
	if n == 0 {
		return ErrMailAccountNotFound
	}
	a.UpdatedAt = now
	return nil
}

// DeleteMailAccount menghapus akun milik pengguna
func (s *Store) DeleteMailAccount(ctx context.Context, userID, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM mail_accounts WHERE id = ? AND user_id = ?", id, userID)
	if err != nil {
		return fmt.Errorf("gagal menghapus akun email: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("gagal memeriksa hasil penghapusan akun email: %w", err)
	}
	if n == 0 {
		return ErrMailAccountNotFound
	}
	return nil
}
