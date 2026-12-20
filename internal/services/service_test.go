package services

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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
	// Suntikkan runner systemctl deterministik agar pengujian stabil lintas OS tanpa ketergantungan beban D-Bus CI
	mgr.systemctlRunner = func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "list-unit-files" {
			return []byte(strings.Join([]string{
				"nginx.service enabled enabled",
				"sshd.service enabled enabled",
				"docker.service enabled enabled",
				"cron.service enabled enabled",
			}, "\n") + "\n"), nil
		}
		if len(args) > 0 && args[0] == "show" {
			return []byte(strings.Join([]string{
				"Id=nginx.service",
				"Description=A high performance web server",
				"LoadState=loaded",
				"ActiveState=active",
				"SubState=running",
				"UnitFileState=enabled",
				"MainPID=101",
				"MemoryCurrent=1048576",
				"TasksCurrent=4",
				"",
				"Id=sshd.service",
				"Description=OpenBSD Secure Shell server",
				"LoadState=loaded",
				"ActiveState=active",
				"SubState=running",
				"UnitFileState=enabled",
				"MainPID=202",
				"",
				"Id=docker.service",
				"Description=Docker Application Container Engine",
				"LoadState=loaded",
				"ActiveState=active",
				"SubState=running",
				"UnitFileState=enabled",
				"MainPID=303",
				"",
				"Id=cron.service",
				"Description=Regular background program processing daemon",
				"LoadState=loaded",
				"ActiveState=active",
				"SubState=running",
				"UnitFileState=enabled",
				"MainPID=404",
				"",
				"Id=fikpanel.service",
				"Description=fikpanel.service",
				"LoadState=not-found",
				"ActiveState=inactive",
				"SubState=dead",
				"",
			}, "\n")), nil
		}
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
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

	// Unit LoadState=not-found (fikpanel.service) tersaring, sementara 4 unit terpasang tetap terdeteksi
	if len(list) < 3 {
		t.Fatalf("Daftar service terdeteksi harus minimal berjumlah 3, ditemukan: %d", len(list))
	}
	for _, svc := range list {
		if svc.Unit == "fikpanel.service" {
			t.Errorf("Unit dengan LoadState=not-found seharusnya tersaring dari ListServices")
		}
		if svc.Unit == "" || svc.Category == "" {
			t.Errorf("Metadata unit/kategori layanan tidak boleh kosong: %+v", svc)
		}
	}
}
