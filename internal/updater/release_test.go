package updater

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolveLatestTagRetryAndAPIFallback(t *testing.T) {
	// 1. Sukses setelah 2 kali gagal 503 sementara (verifikasi retry 3x)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Location", "https://github.com/FikFikk/fikpanel/releases/tag/v0.6.5")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	cli := NewClient("test-updater")
	cli.BaseURL = srv.URL
	cli.APIBaseURL = ""
	cli.HTTP = srv.Client()
	cli.IPv4HTTP = srv.Client()
	cli.RetryDelay = 10 * time.Millisecond

	tag, err := cli.ResolveLatestTag(context.Background())
	if err != nil {
		t.Fatalf("ResolveLatestTag seharusnya sukses pada percobaan ke-3: %v", err)
	}
	if tag != "v0.6.5" || hits.Load() != 3 {
		t.Fatalf("Hasil tidak sesuai: tag=%q hits=%d", tag, hits.Load())
	}

	// 2. Fallback ke GitHub API jika github.com/releases/latest terus 503
	badWeb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer badWeb.Close()

	goodAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v0.6.6","draft":false,"prerelease":false}`))
	}))
	defer goodAPI.Close()

	cli2 := NewClient("test-updater")
	cli2.BaseURL = badWeb.URL
	cli2.APIBaseURL = goodAPI.URL
	cli2.HTTP = badWeb.Client()
	cli2.IPv4HTTP = goodAPI.Client()
	cli2.RetryDelay = 10 * time.Millisecond

	tag2, err := cli2.ResolveLatestTag(context.Background())
	if err != nil {
		t.Fatalf("Fallback GitHub API gagal: %v", err)
	}
	if tag2 != "v0.6.6" {
		t.Fatalf("Tag fallback API tidak sesuai: got=%q want=v0.6.6", tag2)
	}
}

func TestDownloadRetryAndNoRetryOn404(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/FikFikk/fikpanel/releases/download/v0.6.5/missing.tar.gz" {
			hits.Add(1)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if hits.Add(1) < 2 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte("payload-ok"))
	}))
	defer srv.Close()

	cli := NewClient("test-updater")
	cli.BaseURL = srv.URL
	cli.HTTP = srv.Client()
	cli.IPv4HTTP = srv.Client()
	cli.RetryDelay = 10 * time.Millisecond

	dst := filepath.Join(t.TempDir(), "asset.bin")
	if err := cli.Download(context.Background(), "v0.6.5", "ok.tar.gz", dst, 1024); err != nil {
		t.Fatalf("Download seharusnya sukses setelah retry: %v", err)
	}
	raw, _ := os.ReadFile(dst)
	if string(raw) != "payload-ok" || hits.Load() != 2 {
		t.Fatalf("Konten/hits tidak sesuai: raw=%q hits=%d", string(raw), hits.Load())
	}

	// 404 tidak boleh di-retry (langsung mengembalikan ErrReleaseNotFound dalam 1 hit)
	hits.Store(0)
	err := cli.Download(context.Background(), "v0.6.5", "missing.tar.gz", dst, 1024)
	if !errors.Is(err, ErrReleaseNotFound) || hits.Load() != 1 {
		t.Fatalf("404 seharusnya langsung gagal tanpa retry: err=%v hits=%d", err, hits.Load())
	}
}

func TestListReleasesAtomPrimaryAndRateLimitFallback(t *testing.T) {
	const sampleAtom = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <title>Release notes from fikpanel</title>
  <entry>
    <id>tag:github.com,2008:Repository/12345/v0.7.15</id>
    <updated>2026-12-13T05:00:00Z</updated>
    <link rel="alternate" type="text/html" href="https://github.com/FikFikk/fikpanel/releases/tag/v0.7.15"/>
    <title>FikPanel v0.7.15</title>
  </entry>
  <entry>
    <id>tag:github.com,2008:Repository/12345/v0.7.14</id>
    <updated>2026-12-13T04:00:00Z</updated>
    <link rel="alternate" type="text/html" href="https://github.com/FikFikk/fikpanel/releases/tag/v0.7.14"/>
    <title>FikPanel v0.7.14</title>
  </entry>
</feed>`

	var apiHits atomic.Int32
	var gotAuth string
	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/FikFikk/fikpanel/releases.atom" {
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = w.Write([]byte(sampleAtom))
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer webSrv.Close()

	rateLimitedAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHits.Add(1)
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer rateLimitedAPI.Close()

	cli := NewClient("test-updater")
	cli.BaseURL = webSrv.URL
	cli.APIBaseURL = rateLimitedAPI.URL
	cli.Token = "ghp_test_token_123"
	cli.HTTP = webSrv.Client()
	cli.IPv4HTTP = rateLimitedAPI.Client()
	cli.RetryDelay = 10 * time.Millisecond

	// 1. Mode default (fetchAll=false) wajib memakai Atom feed tanpa menyentuh api.github.com (0 hit API)
	items, src, err := cli.ListReleases(context.Background(), false)
	if err != nil {
		t.Fatalf("ListReleases(false) gagal: %v", err)
	}
	if src != "atom" || len(items) != 2 || items[0].TagName != "v0.7.15" || apiHits.Load() != 0 {
		t.Fatalf("Hasil Atom tidak sesuai: src=%q len=%d first=%+v apiHits=%d", src, len(items), items[0], apiHits.Load())
	}

	// 2. Mode arsip (--all) saat REST API 403 rate-limit wajib meneruskan Authorization dan fallback mulus ke Atom feed
	itemsAll, srcAll, err := cli.ListReleases(context.Background(), true)
	if err != nil {
		t.Fatalf("ListReleases(true) seharusnya fallback ke Atom saat API 403: %v", err)
	}
	if srcAll != "atom-fallback" || len(itemsAll) != 2 || gotAuth != "Bearer ghp_test_token_123" {
		t.Fatalf("Fallback --all tidak sesuai: src=%q len=%d auth=%q", srcAll, len(itemsAll), gotAuth)
	}

	// 3. ResolveLatestTag saat /releases/latest 503 dan REST API 403 tetap sukses lewat Atom feed
	tag, err := cli.ResolveLatestTag(context.Background())
	if err != nil || tag != "v0.7.15" {
		t.Fatalf("ResolveLatestTag Atom fallback gagal: tag=%q err=%v", tag, err)
	}
}

func TestReleaseRedirectAllowlistAndAuthStripping(t *testing.T) {
	// 1. Server redirect ke host eksternal tak diizinkan wajib ditolak oleh listReleasesAtom dan listReleasesAPI
	evilRedirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com/releases.atom", http.StatusFound)
	}))
	defer evilRedirectSrv.Close()

	cli := NewClient("test-updater")
	cli.BaseURL = evilRedirectSrv.URL
	cli.APIBaseURL = evilRedirectSrv.URL
	cli.Token = "ghp_secret_should_never_leak"
	cli.HTTP = evilRedirectSrv.Client()
	cli.IPv4HTTP = evilRedirectSrv.Client()
	cli.RetryDelay = 5 * time.Millisecond

	if _, err := cli.listReleasesAtom(context.Background()); err == nil {
		t.Fatalf("listReleasesAtom seharusnya menolak redirect ke host eksternal tidak diizinkan")
	}
	if _, err := cli.listReleasesAPI(context.Background(), 10); err == nil {
		t.Fatalf("listReleasesAPI seharusnya menolak redirect ke host eksternal tidak diizinkan")
	}

	// 2. Uji kebijakan redirect lintas origin antar domain resmi GitHub: Authorization wajib dicabut
	var hc http.Client
	cli.applyReleaseRedirectPolicy(&hc, releaseAPIBaseURL)

	origReq, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/FikFikk/fikpanel/releases", nil)
	origReq.Header.Set("Authorization", "Bearer ghp_secret")

	crossReq, _ := http.NewRequest(http.MethodGet, "https://objects.githubusercontent.com/asset", nil)
	crossReq.Header.Set("Authorization", "Bearer ghp_secret")
	if err := hc.CheckRedirect(crossReq, []*http.Request{origReq}); err != nil {
		t.Fatalf("redirect ke objects.githubusercontent.com seharusnya diizinkan: %v", err)
	}
	if crossReq.Header.Get("Authorization") != "" {
		t.Fatalf("header Authorization wajib dicabut pada redirect lintas origin")
	}

	// 3. Redirect ke host non-GitHub atau skema HTTP downgrade wajib ditolak
	downgradeReq, _ := http.NewRequest(http.MethodGet, "http://github.com/FikFikk/fikpanel/releases.atom", nil)
	if err := hc.CheckRedirect(downgradeReq, []*http.Request{origReq}); err == nil {
		t.Fatalf("downgrade skema HTTP seharusnya ditolak oleh applyReleaseRedirectPolicy")
	}
}
