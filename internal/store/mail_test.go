package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// openMailTestStore membuka store sementara dan membuat satu pengguna pemilik akun
func openMailTestStore(t *testing.T) (*Store, int64) {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "mail.db"))
	if err != nil {
		t.Fatalf("gagal membuka store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.EnsureDevUser("mailowner", ""); err != nil {
		t.Fatalf("gagal membuat user uji: %v", err)
	}
	u, err := st.GetUserByUsername(context.Background(), "mailowner")
	if err != nil {
		t.Fatalf("gagal memuat user uji: %v", err)
	}
	return st, u.ID
}

func sampleMailAccount(userID int64) *MailAccount {
	return &MailAccount{
		UserID: userID, Label: "Kantor", Email: "alice@example.test", DisplayName: "Alice",
		IMAPHost: "mail.example.test", IMAPPort: 993, IMAPSecurity: "tls",
		SMTPHost: "mail.example.test", SMTPPort: 465, SMTPSecurity: "tls",
		Username: "alice@example.test", Password: "rahasia-123", RemoteImages: "ask", SaveSent: true,
	}
}

func TestMailAccountCRUDEncryptsPassword(t *testing.T) {
	st, uid := openMailTestStore(t)
	ctx := context.Background()

	id, err := st.CreateMailAccount(ctx, sampleMailAccount(uid))
	if err != nil {
		t.Fatalf("create gagal: %v", err)
	}

	// Password di disk wajib terenkripsi, bukan plaintext
	var enc string
	if err := st.DB().QueryRowContext(ctx, "SELECT password_enc FROM mail_accounts WHERE id = ?", id).Scan(&enc); err != nil {
		t.Fatalf("gagal membaca kolom terenkripsi: %v", err)
	}
	if strings.Contains(enc, "rahasia-123") || !IsSecretEncrypted(enc) {
		t.Fatalf("password tersimpan tidak terenkripsi: %q", enc)
	}

	got, err := st.GetMailAccount(ctx, uid, id)
	if err != nil || got.Password != "rahasia-123" || !got.SaveSent {
		t.Fatalf("get gagal: %+v err=%v", got, err)
	}

	list, err := st.ListMailAccounts(ctx, uid)
	if err != nil || len(list) != 1 || list[0].Password != "" {
		t.Fatalf("list harus 1 akun tanpa password: %+v err=%v", list, err)
	}

	// Update tanpa password mempertahankan password lama
	got.Label, got.Password = "Pribadi", ""
	if err := st.UpdateMailAccount(ctx, got); err != nil {
		t.Fatalf("update gagal: %v", err)
	}
	again, _ := st.GetMailAccount(ctx, uid, id)
	if again.Label != "Pribadi" || again.Password != "rahasia-123" {
		t.Fatalf("update merusak data: %+v", again)
	}

	if _, err := st.CreateMailAccount(ctx, sampleMailAccount(uid)); !errors.Is(err, ErrMailAccountExists) {
		t.Fatalf("duplikat email harus ErrMailAccountExists, dapat %v", err)
	}

	if err := st.DeleteMailAccount(ctx, uid, id); err != nil {
		t.Fatalf("delete gagal: %v", err)
	}
	if _, err := st.GetMailAccount(ctx, uid, id); !errors.Is(err, ErrMailAccountNotFound) {
		t.Fatalf("akun terhapus harus not found, dapat %v", err)
	}
}

func TestMailAccountOwnershipIsolation(t *testing.T) {
	st, uid := openMailTestStore(t)
	ctx := context.Background()
	id, err := st.CreateMailAccount(ctx, sampleMailAccount(uid))
	if err != nil {
		t.Fatalf("create gagal: %v", err)
	}
	if _, err := st.GetMailAccount(ctx, uid+999, id); !errors.Is(err, ErrMailAccountNotFound) {
		t.Fatalf("user lain tidak boleh membaca akun: %v", err)
	}
	if err := st.DeleteMailAccount(ctx, uid+999, id); !errors.Is(err, ErrMailAccountNotFound) {
		t.Fatalf("user lain tidak boleh menghapus akun: %v", err)
	}
}
