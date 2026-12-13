package cloudflare

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"fikpanel/internal/store"
)

func TestCloudflareClientDecryptFailClosed(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "cf.db"))
	if err != nil {
		t.Fatalf("gagal membuka store uji: %v", err)
	}
	defer st.Close()

	cli := NewClient(st)
	// Sisipkan ciphertext rusak (mensimulasikan ketidakcocokan .panel.key)
	_, err = st.DB().ExecContext(ctx, `
		INSERT INTO cloudflare_configs (id, api_token, email, connected, account_name, account_id, created_at, updated_at)
		VALUES (1, 'enc:v1:dGhpcy1pcy1ub3QtdmFsaWQtZ2NtLWNpcGhlcnRleHQ=', 'ops@example.com', 1, 'TestAcc', 'acc-1', 1, 1)
	`)
	if err != nil {
		t.Fatalf("gagal menyisipkan konfigurasi Cloudflare uji: %v", err)
	}

	// 1. GetConfig tidak boleh membocorkan potongan "enc:v1:" pada APITokenMasked
	cfg, err := cli.GetConfig(ctx)
	if err != nil {
		t.Fatalf("GetConfig gagal: %v", err)
	}
	if cfg.APITokenMasked != "" || strings.Contains(cfg.APITokenMasked, "enc:") {
		t.Fatalf("APITokenMasked seharusnya kosong saat dekripsi gagal, dapat %q", cfg.APITokenMasked)
	}

	// 2. getCredentials wajib gagal tertutup (error) dan tidak mengirim ciphertext mentah sebagai Bearer token
	if tok, _, credErr := cli.getCredentials(ctx); credErr == nil {
		t.Fatalf("getCredentials seharusnya mengembalikan error saat dekripsi gagal, malah mengembalikan token %q", tok)
	}
}
