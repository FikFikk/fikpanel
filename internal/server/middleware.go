package server

import (
	"context"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fikpanel/internal/store"
)

// Identitas build saat proses server dimulai untuk mendeteksi pembaruan biner secara otomatis di sisi klien
var serverBuildID = strconv.FormatInt(time.Now().UnixNano(), 36)

type contextKey string

const userContextKey contextKey = "auth_user"

const (
	rateLimitWindow     = 15 * time.Minute
	rateLimitSweepEvery = 5 * time.Minute
	rateLimitSweepSize  = 1000
	rateLimitHardCap    = 10000
)

// RateLimiter mengontrol frekuensi percobaan login gagal per kunci (IP atau email) dengan batas memori
type RateLimiter struct {
	mu          sync.Mutex
	attempts    map[string][]time.Time
	maxAttempts int
	lastSweep   time.Time
}

// NewRateLimiter membuat instance rate limiter in-memory dengan batas default 5 gagal / 15 menit
func NewRateLimiter() *RateLimiter {
	return NewRateLimiterWithLimit(5)
}

// NewRateLimiterWithLimit membuat instance rate limiter dengan batas percobaan gagal kustom per 15 menit
func NewRateLimiterWithLimit(maxAttempts int) *RateLimiter {
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	return &RateLimiter{
		attempts:    make(map[string][]time.Time),
		maxAttempts: maxAttempts,
		lastSweep:   time.Now(),
	}
}

// pruneLocked menghapus kunci kedaluwarsa dan membatasi jumlah kunci maksimum agar memori tetap terkendali
func (rl *RateLimiter) pruneLocked(now time.Time) {
	cutoff := now.Add(-rateLimitWindow)
	for k, list := range rl.attempts {
		valid := list[:0]
		for _, t := range list {
			if t.After(cutoff) {
				valid = append(valid, t)
			}
		}
		if len(valid) == 0 {
			delete(rl.attempts, k)
		} else {
			rl.attempts[k] = valid
		}
	}
	rl.lastSweep = now

	if len(rl.attempts) <= rateLimitHardCap {
		return
	}
	type entry struct {
		key    string
		latest time.Time
	}
	entries := make([]entry, 0, len(rl.attempts))
	for k, list := range rl.attempts {
		entries = append(entries, entry{key: k, latest: list[len(list)-1]})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].latest.Before(entries[j].latest)
	})
	excess := len(rl.attempts) - rateLimitHardCap
	for i := 0; i < excess; i++ {
		delete(rl.attempts, entries[i].key)
	}
}

// maybeSweepLocked menjalankan pembersihan berkala saat ukuran map atau interval waktu melewati ambang batas
func (rl *RateLimiter) maybeSweepLocked(now time.Time) {
	if len(rl.attempts) > rateLimitSweepSize || now.Sub(rl.lastSweep) >= rateLimitSweepEvery {
		rl.pruneLocked(now)
	}
}

// Allow memeriksa apakah kunci masih memiliki kuota percobaan login dalam jendela 15 menit terakhir
func (rl *RateLimiter) Allow(ip string) bool {
	return rl.AllowMax(ip, rl.maxAttempts)
}

// AllowMax memeriksa apakah kunci masih memiliki kuota terhadap batas maxAttempts tertentu per 15 menit
func (rl *RateLimiter) AllowMax(key string, maxAttempts int) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	rl.maybeSweepLocked(now)

	cutoff := now.Add(-rateLimitWindow)
	var valid []time.Time
	for _, t := range rl.attempts[key] {
		if t.After(cutoff) {
			valid = append(valid, t)
		}
	}
	if len(valid) == 0 {
		delete(rl.attempts, key)
	} else {
		rl.attempts[key] = valid
	}

	limit := maxAttempts
	if limit <= 0 {
		limit = rl.maxAttempts
	}
	if limit <= 0 {
		limit = 5
	}
	return len(valid) < limit
}

// RecordFailure mencatat percobaan autentikasi yang gagal
func (rl *RateLimiter) RecordFailure(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	rl.attempts[ip] = append(rl.attempts[ip], now)
	rl.maybeSweepLocked(now)
}

// ResetMembersihkan rekaman gagal setelah login berhasil
func (rl *RateLimiter) Reset(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	delete(rl.attempts, ip)
}

// getIP mengekstrak alamat IP klien dari request
func getIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// isLoopbackRemote memeriksa apakah koneksi TCP langsung berasal dari loopback lokal (mis. reverse proxy lokal)
func isLoopbackRemote(r *http.Request) bool {
	ip := net.ParseIP(strings.Trim(getIP(r), "[]"))
	return ip != nil && ip.IsLoopback()
}

// isHTTPSRequest menentukan apakah permintaan datang melalui HTTPS (langsung TLS atau lewat reverse proxy loopback tepercaya)
func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return isLoopbackRemote(r) && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// trustedClientIP membaca IP klien dari X-Real-IP atau entri valid pertama X-Forwarded-For hanya bila koneksi datang dari proxy loopback
func trustedClientIP(r *http.Request) string {
	if isLoopbackRemote(r) {
		if raw := strings.Trim(strings.TrimSpace(r.Header.Get("X-Real-IP")), "[]"); raw != "" {
			if ip := net.ParseIP(raw); ip != nil {
				return ip.String()
			}
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			for _, part := range strings.Split(xff, ",") {
				raw := strings.Trim(strings.TrimSpace(part), "[]")
				if ip := net.ParseIP(raw); ip != nil {
					return ip.String()
				}
			}
		}
	}
	return getIP(r)
}

// AuthMiddleware memverifikasi cookie sesi login pengguna
func (s *Server) AuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("panel_session")
		if err != nil || cookie.Value == "" {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}

		user, err := s.store.GetSessionUser(r.Context(), cookie.Value)
		if err != nil {
			http.Error(w, `{"error":"sesi kedaluwarsa atau tidak valid"}`, http.StatusUnauthorized)
			return
		}

		ctx := context.WithValue(r.Context(), userContextKey, user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// CSRFMiddleware memvalidasi header proteksi mutasi untuk mencegah serangan CSRF
func (s *Server) CSRFMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			// Lewati verifikasi CSRF khusus endpoint login publik & webhook Git push-to-deploy (diautentikasi secret 256-bit / HMAC)
			if !strings.HasSuffix(r.URL.Path, "/api/auth/login") &&
				!strings.HasPrefix(r.URL.Path, "/api/webhooks/git/") &&
				strings.HasPrefix(r.URL.Path, "/api/") {
				csrfVal := r.Header.Get("X-Panel-Request")
				if csrfVal != "1" && csrfVal != "true" {
					http.Error(w, `{"error":"header CSRF X-Panel-Request tidak valid"}`, http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// SecurityHeadersMiddleware menyematkan header keamanan HTTP standar
func (s *Server) SecurityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-FikPanel-Build", serverBuildID)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Izinkan iframe SAMEORIGIN khusus untuk endpoint pratinjau halaman galat internal panel
		if strings.HasPrefix(r.URL.Path, "/api/sites/error-pages/preview") {
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		} else {
			w.Header().Set("X-Frame-Options", "DENY")
		}
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		// Proxy gambar webmail dimuat dari iframe sandbox ber-origin opaque sehingga butuh CORP cross-origin
		if !strings.HasPrefix(r.URL.Path, "/api/sites/error-pages/preview") &&
			r.URL.Path != "/api/mail/img" &&
			r.URL.Path != "/webmail/api/img" {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		}
		next.ServeHTTP(w, r)
	})
}

// IPAllowlistMiddleware membatasi akses endpoint /api/*, /mcp, dan /pma|phpmyadmin sesuai IP Blacklist & IP Allowlist panel
func (s *Server) IPAllowlistMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		lowerP := strings.ToLower(p)
		isProtectedEdge := strings.HasPrefix(p, "/api/") ||
			p == "/mcp" || strings.HasPrefix(p, "/mcp/") ||
			strings.HasPrefix(lowerP, "/pma/") || lowerP == "/pma" ||
			strings.HasPrefix(lowerP, "/phpmyadmin/") || lowerP == "/phpmyadmin"
		if isProtectedEdge &&
			p != "/api/settings/public" &&
			p != "/api/status/public" &&
			!strings.HasPrefix(p, "/api/webhooks/git/") {
			clientIP := getIP(r)
			// Tolak langsung alamat IP yang sedang berada di daftar hitam aktif Security Center
			if s.firewall != nil {
				if rule, banned := s.firewall.IsIPBlacklisted(r.Context(), clientIP); banned {
					writeJSON(w, http.StatusForbidden, map[string]string{
						"error": "akses ditolak: alamat IP Anda diblokir oleh Security Center (" + rule.Remarks + ")",
					})
					return
				}
			}
			prefs := s.loadPanelPreferences(r.Context())
			if len(prefs.IPAllowlist) > 0 && !ipMatchesAllowlist(clientIP, prefs.IPAllowlist) {
				http.Error(w, `{"error":"akses ditolak: alamat IP Anda tidak terdaftar dalam IP Allowlist panel"}`, http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// GetUserFromContext mengekstrak data user dari konteks HTTP
func GetUserFromContext(ctx context.Context) *store.User {
	if u, ok := ctx.Value(userContextKey).(*store.User); ok {
		return u
	}
	return nil
}
