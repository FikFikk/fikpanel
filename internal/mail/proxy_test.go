package mail

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

func TestImageProxyNilClient(t *testing.T) {
	if _, err := NewImageProxy(nil); err == nil {
		t.Fatal("NewImageProxy(nil) harus gagal tertutup (fail closed)")
	}
}

func TestImageProxySignVerify(t *testing.T) {
	p, err := NewImageProxy(http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_700_000_000, 0)
	u, _ := url.Parse(p.SignedPath("https://cdn.example.test/a.png", now))
	if u.Path != "/api/mail/img" {
		t.Fatalf("path proxy salah: %s", u.Path)
	}
	got, err := p.Verify(u.Query(), now.Add(time.Minute))
	if err != nil || got != "https://cdn.example.test/a.png" {
		t.Fatalf("verify gagal: %q %v", got, err)
	}
	tampered := u.Query()
	tampered.Set("s", strings.Repeat("0", 64))
	if _, err := p.Verify(tampered, now); !errors.Is(err, ErrInvalid) {
		t.Fatal("tanda tangan palsu harus ditolak")
	}
	if _, err := p.Verify(u.Query(), now.Add(2*time.Hour)); !errors.Is(err, ErrInvalid) {
		t.Fatal("tautan kedaluwarsa harus ditolak")
	}
}

func TestImageProxyServe(t *testing.T) {
	png, _ := base64.StdEncoding.DecodeString(tinyPNG)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		case "/x.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte("<svg/>"))
		case "/big.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(make([]byte, maxProxyImageBytes+10))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	p, err := NewImageProxy(upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rec := httptest.NewRecorder()
	if err := p.Serve(ctx, rec, upstream.URL+"/ok.png"); err != nil {
		t.Fatalf("gambar valid gagal: %v", err)
	}
	if rec.Code != 200 ||
		rec.Header().Get("Content-Type") != "image/png" ||
		rec.Header().Get("Cross-Origin-Resource-Policy") != "cross-origin" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		rec.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("header respons salah: %d %v", rec.Code, rec.Header())
	}
	if err := p.Serve(ctx, httptest.NewRecorder(), upstream.URL+"/x.svg"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("SVG harus ditolak, dapat %v", err)
	}
	if err := p.Serve(ctx, httptest.NewRecorder(), upstream.URL+"/big.png"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("gambar raksasa harus ErrTooLarge, dapat %v", err)
	}
	if err := p.Serve(ctx, httptest.NewRecorder(), upstream.URL+"/hilang.png"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("404 upstream harus ErrNotFound, dapat %v", err)
	}
}

func TestImageProxyConcurrencyLimit(t *testing.T) {
	png, _ := base64.StdEncoding.DecodeString(tinyPNG)
	entered := make(chan struct{}, 16)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer upstream.Close()

	p, err := NewImageProxy(upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 8)
	for range 8 {
		go func() {
			done <- p.Serve(context.Background(), httptest.NewRecorder(), upstream.URL+"/ok.png")
		}()
	}
	for range 8 {
		<-entered
	}
	// Request ke-9 saat 8 slot penuh harus langsung ditolak dengan ErrRateLimited
	if err := p.Serve(context.Background(), httptest.NewRecorder(), upstream.URL+"/ok.png"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("request ke-9 harus ErrRateLimited, dapat %v", err)
	}
	close(release)
	for range 8 {
		if err := <-done; err != nil {
			t.Fatalf("request bersamaan gagal: %v", err)
		}
	}
	// Setelah slot bebas, request baru harus berhasil
	if err := p.Serve(context.Background(), httptest.NewRecorder(), upstream.URL+"/ok.png"); err != nil {
		t.Fatalf("request setelah slot bebas gagal: %v", err)
	}
}
