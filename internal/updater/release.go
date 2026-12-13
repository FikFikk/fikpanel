package updater

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultRepo adalah repositori GitHub sumber rilis resmi FikPanel.
	DefaultRepo = "FikFikk/fikpanel"
	// ChecksumsAsset adalah nama berkas daftar checksum yang diunggah workflow rilis.
	ChecksumsAsset = "SHA256SUMS.txt"
	// BinaryName adalah nama biner di dalam arsip rilis.
	BinaryName = "fikpanel"

	maxChecksumsBytes int64 = 64 << 10
	maxAtomFeedBytes  int64 = 1 << 20
	maxAPIBodyBytes   int64 = 2 << 20
	maxArchiveBytes   int64 = 256 << 20
	maxBinaryBytes    int64 = 512 << 20
)

// ReleaseItem merepresentasikan satu rilis FikPanel dari GitHub (Atom feed, REST API, atau redirect)
type ReleaseItem struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	HTMLURL     string    `json:"html_url"`
}

// releaseBaseURL adalah origin halaman dan aset rilis. Hanya dapat diganti saat kompilasi
// (-ldflags "-X fikpanel/internal/updater.releaseBaseURL=...") untuk mirror atau pengujian;
// tidak ada opsi runtime yang dapat mengalihkan sumber unduhan.
var (
	releaseBaseURL    = "https://github.com"
	releaseAPIBaseURL = "https://api.github.com"
)

// ErrReleaseNotFound menandakan tag rilis atau asetnya belum tersedia di GitHub
// (umumnya karena workflow rilis masih membangun biner beberapa menit setelah tag di-push).
var ErrReleaseNotFound = errors.New("rilis atau aset belum tersedia di GitHub Releases")

// Client mengakses halaman dan aset GitHub Releases dengan retry otomatis, fallback IPv4, dan fallback GitHub API.
type Client struct {
	HTTP       *http.Client
	IPv4HTTP   *http.Client // klien cadangan khusus IPv4 + HTTP/1.1 untuk mengatasi IPv6 blackhole/MTU ISP
	BaseURL    string
	APIBaseURL string
	Repo       string
	UserAgent  string
	Token      string        // token opsional khusus api.github.com (fallback env GITHUB_TOKEN / GH_TOKEN)
	RetryDelay time.Duration // jeda awal retry (default 2 detik; dapat diperkecil saat unit test)
}

// apiToken mengembalikan token GitHub opsional untuk menaikkan kuota REST API dari 60 ke 5.000 req/jam
func (c *Client) apiToken() string {
	if tok := strings.TrimSpace(c.Token); tok != "" {
		return tok
	}
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		return tok
	}
	return strings.TrimSpace(os.Getenv("GH_TOKEN"))
}

// newUpdaterTransport membangun http.Transport yang tahan terhadap latensi tinggi dan TLS handshake lambat ke GitHub.
func newUpdaterTransport(forceIPv4 bool) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		TLSHandshakeTimeout:   25 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
		IdleConnTimeout:       60 * time.Second,
		ForceAttemptHTTP2:     !forceIPv4,
	}
	if forceIPv4 {
		// Paksa jalur IPv4 (tcp4) saat retry untuk menghindari blackhole IPv6 di ISP/router lokal
		tr.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", addr)
		}
	} else {
		tr.DialContext = dialer.DialContext
	}
	return tr
}

// NewClient membuat klien rilis dengan konfigurasi default repositori resmi dan transport tahan jaringan lambat.
func NewClient(userAgent string) *Client {
	return &Client{
		HTTP:       &http.Client{Timeout: 10 * time.Minute, Transport: newUpdaterTransport(false)},
		IPv4HTTP:   &http.Client{Timeout: 10 * time.Minute, Transport: newUpdaterTransport(true)},
		BaseURL:    releaseBaseURL,
		APIBaseURL: releaseAPIBaseURL,
		Repo:       DefaultRepo,
		UserAgent:  userAgent,
		RetryDelay: 2 * time.Second,
	}
}

func (c *Client) clientForAttempt(attempt int) *http.Client {
	if attempt > 0 && c.IPv4HTTP != nil {
		return c.IPv4HTTP
	}
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) retryWait(ctx context.Context, attempt int) error {
	base := c.RetryDelay
	if base <= 0 {
		base = 2 * time.Second
	}
	wait := base * time.Duration(attempt+1)
	return sleepCtx(ctx, wait)
}

// AssetName mengembalikan nama arsip rilis Linux untuk arsitektur Go tertentu (amd64/arm64).
func AssetName(arch string) string {
	return "fikpanel-linux-" + arch + ".tar.gz"
}

// ResolveLatestTag menentukan tag rilis stabil terbaru (non-draft, non-prerelease) dari
// redirect https://github.com/<repo>/releases/latest -> .../releases/tag/<tag>.
// Dilengkapi retry otomatis (3x + fallback IPv4/HTTP1.1) dan fallback ke GitHub API jika github.com timeout.
func (c *Client) ResolveLatestTag(ctx context.Context) (string, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			if err := c.retryWait(ctx, attempt-1); err != nil {
				return "", err
			}
		}
		tag, retryable, err := c.resolveLatestTagRedirect(ctx, attempt)
		if err == nil {
			return tag, nil
		}
		lastErr = err
		if !retryable {
			break
		}
	}

	// Fallback 1: Atom feed publik github.com/<repo>/releases.atom (bebas limit 60 req/jam REST API)
	if items, atomErr := c.listReleasesAtom(ctx); atomErr == nil {
		for _, it := range items {
			if !it.Draft && !it.Prerelease && tagPattern.MatchString(it.TagName) {
				return it.TagName, nil
			}
		}
	}

	// Fallback 2: GitHub Releases API (api.github.com memakai POP/routing berbeda yang sering tetap lancar saat github.com lag)
	if c.APIBaseURL != "" && (c.BaseURL == releaseBaseURL || c.APIBaseURL != releaseAPIBaseURL) {
		if tag, apiErr := c.resolveLatestTagAPI(ctx); apiErr == nil {
			return tag, nil
		}
	}

	return "", lastErr
}

func (c *Client) resolveLatestTagRedirect(ctx context.Context, attempt int) (string, bool, error) {
	baseClient := c.clientForAttempt(attempt)
	noRedirect := *baseClient
	noRedirect.Timeout = 25 * time.Second
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/"+c.Repo+"/releases/latest", nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("User-Agent", c.UserAgent)

	resp, err := noRedirect.Do(req)
	if err != nil {
		return "", true, fmt.Errorf("gagal menghubungi GitHub: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))

	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
		return "", true, fmt.Errorf("GitHub sementara sibuk (status %s)", resp.Status)
	}
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return "", false, fmt.Errorf("GitHub tidak mengembalikan redirect rilis terbaru (status %s)", resp.Status)
	}
	loc := resp.Header.Get("Location")
	const marker = "/releases/tag/"
	idx := strings.LastIndex(loc, marker)
	if idx < 0 {
		return "", false, fmt.Errorf("belum ada rilis stabil yang dipublikasikan (redirect ke %q)", loc)
	}
	tag, err := url.PathUnescape(loc[idx+len(marker):])
	if err != nil {
		return "", false, fmt.Errorf("tag rilis pada redirect tidak valid: %w", err)
	}
	if !tagPattern.MatchString(tag) {
		return "", false, fmt.Errorf("tag rilis terbaru %q tidak sesuai format vX.Y.Z", tag)
	}
	return tag, false, nil
}

// resolveLatestTagAPI adalah fallback resolusi rilis terbaru melalui api.github.com/repos/<repo>/releases/latest
func (c *Client) resolveLatestTagAPI(ctx context.Context) (string, error) {
	baseClient := c.clientForAttempt(1) // utamakan IPv4 untuk fallback
	apiClient := *baseClient
	apiClient.Timeout = 20 * time.Second
	c.applyReleaseRedirectPolicy(&apiClient, c.APIBaseURL)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.APIBaseURL, "/")+"/repos/"+c.Repo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/vnd.github+json")
	if tok := c.apiToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := apiClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", formatGitHubAPIError(resp)
	}
	var payload struct {
		TagName    string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&payload); err != nil {
		return "", err
	}
	if payload.Draft || payload.Prerelease || !tagPattern.MatchString(payload.TagName) {
		return "", fmt.Errorf("tag API %q tidak valid", payload.TagName)
	}
	return payload.TagName, nil
}

// formatGitHubAPIError merangkum pesan galat GitHub REST API termasuk informasi reset rate limit
func formatGitHubAPIError(resp *http.Response) error {
	if (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests) &&
		resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if resetRaw := resp.Header.Get("X-RateLimit-Reset"); resetRaw != "" {
			if resetUnix, err := strconv.ParseInt(resetRaw, 10, 64); err == nil {
				wait := time.Until(time.Unix(resetUnix, 0)).Round(time.Minute)
				if wait < time.Minute {
					wait = time.Minute
				}
				return fmt.Errorf("kuota GitHub REST API pada IP ini habis (%s; reset dalam ~%v)", resp.Status, wait)
			}
		}
		return fmt.Errorf("kuota GitHub REST API pada IP ini habis (%s)", resp.Status)
	}
	return fmt.Errorf("GitHub API merespon dengan status: %s", resp.Status)
}

// parseReleasesAtom mengurai umpan Atom publik GitHub (releases.atom) menjadi daftar ReleaseItem
func parseReleasesAtom(r io.Reader) ([]ReleaseItem, error) {
	var feed struct {
		Entries []struct {
			ID      string `xml:"id"`
			Updated string `xml:"updated"`
			Title   string `xml:"title"`
			Links   []struct {
				Rel  string `xml:"rel,attr"`
				Href string `xml:"href,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if err := xml.NewDecoder(io.LimitReader(r, maxAtomFeedBytes)).Decode(&feed); err != nil {
		return nil, fmt.Errorf("gagal mengurai Atom feed rilis: %w", err)
	}

	items := make([]ReleaseItem, 0, len(feed.Entries))
	for _, entry := range feed.Entries {
		var href, tag string
		for _, lk := range entry.Links {
			if lk.Href == "" {
				continue
			}
			href = lk.Href
			const marker = "/releases/tag/"
			if idx := strings.LastIndex(lk.Href, marker); idx >= 0 {
				rawTag := lk.Href[idx+len(marker):]
				if cut := strings.IndexAny(rawTag, "?#"); cut >= 0 {
					rawTag = rawTag[:cut]
				}
				if unesc, err := url.PathUnescape(rawTag); err == nil {
					tag = strings.TrimSpace(unesc)
				}
				break
			}
		}
		if tag == "" && entry.ID != "" {
			if slash := strings.LastIndex(entry.ID, "/"); slash >= 0 {
				tag = strings.TrimSpace(entry.ID[slash+1:])
			}
		}
		if tag == "" {
			continue
		}
		var pubAt time.Time
		if ts := strings.TrimSpace(entry.Updated); ts != "" {
			if parsed, err := time.Parse(time.RFC3339, ts); err == nil {
				pubAt = parsed
			}
		}
		title := strings.TrimSpace(entry.Title)
		if title == "" {
			title = tag
		}
		// Tag dengan tanda hubung (mis. v0.8.0-rc1) ditandai prerelease pada umpan Atom
		isPre := strings.Contains(strings.TrimPrefix(tag, "v"), "-")
		items = append(items, ReleaseItem{
			TagName:     tag,
			Name:        title,
			Draft:       false,
			Prerelease:  isPre,
			PublishedAt: pubAt,
			HTMLURL:     href,
		})
	}
	return items, nil
}

// listReleasesAtom mengambil daftar rilis terbaru dari Atom feed publik github.com tanpa memakai kuota REST API
func (c *Client) listReleasesAtom(ctx context.Context) ([]ReleaseItem, error) {
	if strings.TrimSpace(c.BaseURL) == "" {
		return nil, errors.New("BaseURL rilis kosong")
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			if err := c.retryWait(ctx, attempt-1); err != nil {
				return nil, err
			}
		}
		baseClient := c.clientForAttempt(attempt)
		atomClient := *baseClient
		atomClient.Timeout = 20 * time.Second
		c.applyReleaseRedirectPolicy(&atomClient, c.BaseURL)

		feedURL := strings.TrimRight(c.BaseURL, "/") + "/" + c.Repo + "/releases.atom"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", c.UserAgent)
		req.Header.Set("Accept", "application/atom+xml, application/xml;q=0.9, */*;q=0.8")

		resp, err := atomClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("gagal mengunduh Atom feed rilis: %w", err)
			continue
		}
		items, parseErr := func() ([]ReleaseItem, error) {
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
				return nil, fmt.Errorf("Atom feed GitHub merespon status %s", resp.Status)
			}
			return parseReleasesAtom(resp.Body)
		}()
		if parseErr == nil && len(items) > 0 {
			return items, nil
		}
		if parseErr != nil {
			lastErr = parseErr
		} else {
			lastErr = errors.New("Atom feed rilis kosong")
		}
	}
	return nil, lastErr
}

// listReleasesAPI mengambil arsip rilis melalui GitHub REST API (mendukung GITHUB_TOKEN opsional)
func (c *Client) listReleasesAPI(ctx context.Context, perPage int) ([]ReleaseItem, error) {
	if strings.TrimSpace(c.APIBaseURL) == "" {
		return nil, errors.New("APIBaseURL tidak dikonfigurasi")
	}
	if perPage <= 0 || perPage > 100 {
		perPage = 30
	}
	baseClient := c.clientForAttempt(1)
	apiClient := *baseClient
	apiClient.Timeout = 15 * time.Second
	c.applyReleaseRedirectPolicy(&apiClient, c.APIBaseURL)

	endpoint := fmt.Sprintf("%s/repos/%s/releases?per_page=%d", strings.TrimRight(c.APIBaseURL, "/"), c.Repo, perPage)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/vnd.github+json")
	if tok := c.apiToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := apiClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("koneksi ke GitHub API gagal: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, formatGitHubAPIError(resp)
	}

	var releases []ReleaseItem
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIBodyBytes)).Decode(&releases); err != nil {
		return nil, fmt.Errorf("gagal mengurai data JSON rilis: %w", err)
	}
	return releases, nil
}

// ListReleases mengambil daftar rilis dengan strategi tahan rate-limit untuk pemakaian massal:
// - Mode standar (fetchAll=false): utamakan Atom feed github.com (0 kuota API), fallback ke REST API, lalu redirect latest.
// - Mode arsip penuh (fetchAll=true): utamakan REST API (dengan GITHUB_TOKEN opsional), fallback otomatis ke Atom feed bila kena 403/429.
func (c *Client) ListReleases(ctx context.Context, fetchAll bool) ([]ReleaseItem, string, error) {
	var firstErr error
	if fetchAll {
		if items, err := c.listReleasesAPI(ctx, 50); err == nil && len(items) > 0 {
			return items, "api", nil
		} else if err != nil {
			firstErr = err
		}
		if items, err := c.listReleasesAtom(ctx); err == nil && len(items) > 0 {
			return items, "atom-fallback", nil
		}
	} else {
		if items, err := c.listReleasesAtom(ctx); err == nil && len(items) > 0 {
			return items, "atom", nil
		} else if err != nil {
			firstErr = err
		}
		if items, err := c.listReleasesAPI(ctx, 15); err == nil && len(items) > 0 {
			return items, "api", nil
		} else if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	// Fallback terakhir: ambil rilis stabil terbaru via redirect /releases/latest agar CLI tidak pernah lumpuh
	if tag, err := c.ResolveLatestTag(ctx); err == nil && tag != "" {
		return []ReleaseItem{{
			TagName: tag,
			Name:    "FikPanel " + tag,
			HTMLURL: strings.TrimRight(c.BaseURL, "/") + "/" + c.Repo + "/releases/tag/" + url.PathEscape(tag),
		}}, "redirect", nil
	}

	if firstErr != nil {
		return nil, "", firstErr
	}
	return nil, "", errors.New("tidak dapat memuat daftar rilis dari GitHub")
}

// DownloadURL membangun URL unduhan aset untuk tag tertentu.
func (c *Client) DownloadURL(tag, asset string) string {
	return fmt.Sprintf("%s/%s/releases/download/%s/%s", c.BaseURL, c.Repo, url.PathEscape(tag), url.PathEscape(asset))
}

// Download mengunduh satu aset rilis ke dst dengan retry otomatis (3x + fallback IPv4/HTTP1.1).
// Berkas ditulis ke dst+".part" lalu di-rename, sehingga dst tidak pernah berisi unduhan setengah jadi.
func (c *Client) Download(ctx context.Context, tag, asset, dst string, maxBytes int64) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			if err := c.retryWait(ctx, attempt-1); err != nil {
				return err
			}
		}
		retryable, err := c.downloadOnce(ctx, attempt, tag, asset, dst, maxBytes)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retryable {
			return err
		}
	}
	return lastErr
}

// isAllowedReleaseHost memverifikasi host redirect unduhan rilis agar hanya mengizinkan domain resmi GitHub atau baseURL mirror/uji
func isAllowedReleaseHost(target *url.URL, baseURL string) bool {
	if target == nil {
		return false
	}
	host := strings.ToLower(target.Hostname())
	// Izinkan host uji lokal bila BaseURL secara eksplisit dikonfigurasi ke server uji/mirror
	if baseParsed, err := url.Parse(baseURL); err == nil && baseParsed.Host != "" {
		if strings.EqualFold(target.Hostname(), baseParsed.Hostname()) && strings.EqualFold(target.Scheme, baseParsed.Scheme) {
			return true
		}
	}
	if !strings.EqualFold(target.Scheme, "https") {
		return false
	}
	switch host {
	case "github.com", "api.github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com", "codeload.github.com":
		return true
	}
	return false
}

// applyReleaseRedirectPolicy membatasi redirect maksimum 5 hop ke host GitHub/baseURL yang diizinkan
// serta mencabut header Authorization apabila tujuan redirect berpindah origin agar token tidak bocor
func (c *Client) applyReleaseRedirectPolicy(client *http.Client, allowedBase string) {
	client.CheckRedirect = func(nextReq *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("terlalu banyak redirect pada permintaan rilis")
		}
		if !isAllowedReleaseHost(nextReq.URL, allowedBase) {
			return fmt.Errorf("redirect rilis ke host tidak diizinkan ditolak: %s", nextReq.URL.Redacted())
		}
		if len(via) > 0 && via[0].URL != nil {
			orig := via[0].URL
			if !strings.EqualFold(orig.Scheme, nextReq.URL.Scheme) || !strings.EqualFold(orig.Host, nextReq.URL.Host) {
				nextReq.Header.Del("Authorization")
			}
		}
		return nil
	}
}

func (c *Client) downloadOnce(ctx context.Context, attempt int, tag, asset, dst string, maxBytes int64) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.DownloadURL(tag, asset), nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", c.UserAgent)

	// Salin klien HTTP dan terapkan validasi redirect ketat khusus HTTPS + domain rilis resmi GitHub
	baseClient := c.clientForAttempt(attempt)
	dlClient := *baseClient
	c.applyReleaseRedirectPolicy(&dlClient, c.BaseURL)

	resp, err := dlClient.Do(req)
	if err != nil {
		return true, fmt.Errorf("unduhan %s gagal: %w", asset, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return false, fmt.Errorf("%w: %s pada %s", ErrReleaseNotFound, asset, tag)
	}
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
		return true, fmt.Errorf("unduhan %s gagal dengan status %s", asset, resp.Status)
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("unduhan %s gagal dengan status %s", asset, resp.Status)
	}
	if resp.ContentLength > maxBytes {
		return false, fmt.Errorf("ukuran %s (%d byte) melebihi batas %d byte", asset, resp.ContentLength, maxBytes)
	}

	tmp := dst + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		_ = os.Remove(tmp)
		return copyErr != nil, fmt.Errorf("gagal menyimpan %s: %w", asset, err)
	}
	if n > maxBytes {
		_ = os.Remove(tmp)
		return false, fmt.Errorf("ukuran %s melebihi batas %d byte", asset, maxBytes)
	}
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		_ = os.Remove(tmp)
		return true, fmt.Errorf("unduhan %s terpotong (%d dari %d byte)", asset, n, resp.ContentLength)
	}
	return false, os.Rename(tmp, dst)
}

// ParseChecksums mengurai format keluaran `sha256sum` ("<hex>  <nama>" atau "<hex> *<nama>").
func ParseChecksums(data []byte) map[string]string {
	sums := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != sha256.Size*2 {
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			continue
		}
		sums[strings.TrimPrefix(fields[1], "*")] = sum
	}
	return sums
}

// FileSHA256 menghitung checksum SHA-256 (hex) sebuah berkas.
func FileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ExtractBinary mengekstrak satu berkas reguler bernama name dari arsip tar.gz ke dst (mode 0755).
// Entri lain diabaikan, sehingga path traversal di dalam arsip tidak pernah ditulis ke disk.
func ExtractBinary(archivePath, name, dst string, maxBytes int64) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("arsip rilis bukan gzip yang valid: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("berkas %q tidak ditemukan di dalam arsip rilis", name)
		}
		if err != nil {
			return fmt.Errorf("arsip rilis rusak: %w", err)
		}
		if path.Clean(strings.TrimPrefix(hdr.Name, "./")) != name {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("entri %q di arsip bukan berkas reguler", hdr.Name)
		}
		if hdr.Size <= 0 || hdr.Size > maxBytes {
			return fmt.Errorf("ukuran biner %q tidak wajar (%d byte)", hdr.Name, hdr.Size)
		}

		_ = os.Remove(dst)
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(tr, maxBytes+1))
		syncErr := out.Sync()
		closeErr := out.Close()
		if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
			_ = os.Remove(dst)
			return fmt.Errorf("gagal mengekstrak biner: %w", err)
		}
		if n != hdr.Size {
			_ = os.Remove(dst)
			return fmt.Errorf("biner di arsip terpotong (%d dari %d byte)", n, hdr.Size)
		}
		return os.Chmod(dst, 0o755)
	}
}
