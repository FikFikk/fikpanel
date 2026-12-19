package mail

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

const maxProxyImageBytes = 5 << 20

// Hanya gambar raster; SVG ditolak karena dapat memuat skrip
var proxyImageTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/avif": true,
}

// ImageProxy melayani gambar remote email via URL bertanda tangan HMAC.
// Iframe sandbox ber-origin opaque tidak membawa cookie sesi, sehingga otorisasi memakai tanda tangan + expiry.
type ImageProxy struct {
	key     []byte
	client  *http.Client
	ttl     time.Duration
	limiter *rate.Limiter
	sem     chan struct{}
}

// NewImageProxy membuat proxy dengan kunci acak per proses (tautan lama otomatis mati saat restart)
func NewImageProxy(client *http.Client) (*ImageProxy, error) {
	if client == nil {
		return nil, errors.New("klien HTTP anti-SSRF untuk proxy gambar wajib diisi")
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("gagal membuat kunci proxy gambar: %w", err)
	}
	return &ImageProxy{
		key:     key,
		client:  client,
		ttl:     time.Hour,
		limiter: rate.NewLimiter(rate.Limit(20), 40),
		sem:     make(chan struct{}, 8),
	}, nil
}

// sign menghitung tanda tangan HMAC-SHA256 atas waktu kedaluwarsa dan URL mentah
func (p *ImageProxy) sign(raw string, exp int64) string {
	m := hmac.New(sha256.New, p.key)
	_, _ = fmt.Fprintf(m, "%d\n%s", exp, raw)
	return hex.EncodeToString(m.Sum(nil))
}

// SignedPath menghasilkan path relatif same-origin yang berlaku selama TTL
func (p *ImageProxy) SignedPath(raw string, now time.Time) string {
	exp := now.Add(p.ttl).Unix()
	q := url.Values{}
	q.Set("u", base64.RawURLEncoding.EncodeToString([]byte(raw)))
	q.Set("e", strconv.FormatInt(exp, 10))
	q.Set("s", p.sign(raw, exp))
	return "/api/mail/img?" + q.Encode()
}

// Verify memvalidasi tanda tangan & expiry lalu mengembalikan URL tujuan
func (p *ImageProxy) Verify(q url.Values, now time.Time) (string, error) {
	rawBytes, err := base64.RawURLEncoding.DecodeString(q.Get("u"))
	if err != nil {
		return "", invalidf("parameter gambar rusak")
	}
	exp, err := strconv.ParseInt(q.Get("e"), 10, 64)
	if err != nil || now.Unix() > exp {
		return "", invalidf("tautan gambar kedaluwarsa")
	}
	raw := string(rawBytes)
	if !hmac.Equal([]byte(p.sign(raw, exp)), []byte(q.Get("s"))) {
		return "", invalidf("tanda tangan gambar tidak valid")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", invalidf("URL gambar tidak diizinkan")
	}
	return u.String(), nil
}

// Serve mengambil gambar lewat klien anti-SSRF lalu menulisnya dengan header terkunci
func (p *ImageProxy) Serve(ctx context.Context, w http.ResponseWriter, rawURL string) error {
	if !p.limiter.Allow() {
		return ErrRateLimited
	}
	// Batasi buffering gambar bersamaan maksimal 8 request agar pemakaian RAM tetap terkendali
	select {
	case p.sem <- struct{}{}:
		defer func() { <-p.sem }()
	default:
		return ErrRateLimited
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return invalidf("URL gambar tidak valid")
	}
	req.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,image/gif;q=0.8")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; FikPanel-ImageProxy)")
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ErrNotFound
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if !proxyImageTypes[ct] {
		return invalidf("tipe konten %q bukan gambar raster yang diizinkan", ct)
	}
	if resp.ContentLength > maxProxyImageBytes {
		return fmt.Errorf("%w: gambar melebihi 5 MB", ErrTooLarge)
	}
	// Baca penuh dulu agar error dapat dilaporkan sebelum header terkirim
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyImageBytes+1))
	if err != nil {
		return fmt.Errorf("%w: gagal membaca gambar: %v", ErrUnavailable, err)
	}
	if len(body) > maxProxyImageBytes {
		return fmt.Errorf("%w: gambar melebihi 5 MB", ErrTooLarge)
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Cache-Control", "private, max-age=3600")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(body)
	return err
}
