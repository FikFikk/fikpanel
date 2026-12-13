package services

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fikpanel/internal/store"
)

func TestServiceManager(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "fikpanel_svc_test_*")
	if err != nil {
		t.Fatalf("Gagal membuat direktori sementara: %v", err)
	}
	defer os.RemoveAll(tempDir)

	dbPath := filepath.Join(tempDir, "test_svc.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Gagal membuka store SQLite: %v", err)
	}
	defer s.Close()

	mgr := NewManager(s.DB())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := mgr.SeedDefaultServices(ctx); err != nil {
		t.Fatalf("Gagal inisialisasi default services: %v", err)
	}

	// Pastikan ketiga layanan inti bawaan tersimpan di tabel managed_services
	for _, required := range []string{"nginx.service", "sshd.service", "fikpanel.service"} {
		var count int
		if err := s.DB().QueryRowContext(ctx, "SELECT COUNT(1) FROM managed_services WHERE unit = ?", required).Scan(&count); err != nil || count != 1 {
			t.Errorf("Service default wajib %s tidak tersimpan pada managed_services (count=%d err=%v)", required, count, err)
		}
	}

	list, err := mgr.ListServices(ctx)
	if err != nil {
		t.Fatalf("Gagal membaca daftar service: %v", err)
	}

	// Di Linux, ListServices menyaring unit not-found (mis. fikpanel.service belum terpasang di runner CI)
	if len(list) < 3 {
		t.Fatalf("Daftar service terdeteksi harus minimal berjumlah 3, ditemukan: %d", len(list))
	}
	for _, svc := range list {
		if svc.Unit == "" || svc.Category == "" {
			t.Errorf("Metadata unit/kategori layanan tidak boleh kosong: %+v", svc)
		}
	}
}
