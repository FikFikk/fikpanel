package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"fikpanel/internal/database"
	"fikpanel/internal/discovery"
	"fikpanel/internal/sites"
	"fikpanel/internal/store"
)

// GitHubRepoItem merepresentasikan repositori GitHub untuk dropdown pemilih
type GitHubRepoItem struct {
	FullName      string `json:"full_name"`
	Name          string `json:"name"`
	Private       bool   `json:"private"`
	HTMLURL       string `json:"html_url"`
	CloneURL      string `json:"clone_url"`
	SSHURL        string `json:"ssh_url"`
	DefaultBranch string `json:"default_branch"`
	Language      string `json:"language"`
	Description   string `json:"description"`
	UpdatedAt     string `json:"updated_at"`
}

// BackupArchiveItem merepresentasikan berkas cadangan lokal yang dapat dipakai untuk membuat situs
type BackupArchiveItem struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	UpdatedAt int64  `json:"updated_at"`
}

// readOrGenerateSSHDeployKey membaca kunci SSH publik server atau membuat kunci ed25519 baru jika diminta
func readOrGenerateSSHDeployKey(generate bool) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "/root"
	}
	sshDir := filepath.Join(home, ".ssh")
	keyPath := filepath.Join(sshDir, "id_ed25519")
	pubPath := keyPath + ".pub"

	if data, err := os.ReadFile(pubPath); err == nil && len(strings.TrimSpace(string(data))) > 0 {
		return strings.TrimSpace(string(data)), nil
	}
	// Cek fallback id_rsa.pub jika belum generate
	if !generate {
		if data, err := os.ReadFile(filepath.Join(sshDir, "id_rsa.pub")); err == nil && len(strings.TrimSpace(string(data))) > 0 {
			return strings.TrimSpace(string(data)), nil
		}
		return "", nil
	}

	if runtime.GOOS == "windows" {
		return "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFikPanelDeployKeyMock fikpanel@server", nil
	}

	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		return "", fmt.Errorf("gagal membuat direktori .ssh: %w", err)
	}
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "fikpanel-server"
	}
	cmd := exec.Command("ssh-keygen", "-t", "ed25519", "-C", "fikpanel-deploy@"+hostname, "-f", keyPath, "-N", "")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("gagal membuat SSH deploy key: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	data, err := os.ReadFile(pubPath)
	if err != nil {
		return "", fmt.Errorf("gagal membaca SSH public key: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

// handleGitStatus mengambil status koneksi akun GitHub dan SSH Deploy Key server
func (s *Server) handleGitStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token, _ := s.store.GetSetting(ctx, "github_token")
	username, _ := s.store.GetSetting(ctx, "github_username")
	avatar, _ := s.store.GetSetting(ctx, "github_avatar")
	mode, _ := s.store.GetSetting(ctx, "github_mode")
	clientID, _ := s.store.GetSetting(ctx, "github_oauth_client_id")
	sshKey, _ := readOrGenerateSSHDeployKey(false)

	connected := username != "" && (mode == "token" && token != "" || mode == "public")
	avatarProxy := avatar
	if username != "" {
		avatarProxy = "/api/sites/git/avatar?u=" + url.QueryEscape(username)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":              true,
		"connected":       connected,
		"username":        username,
		"avatar_url":      avatarProxy,
		"mode":            mode, // "token" (Public + Private) atau "public" (Public repos saja)
		"has_token":       token != "",
		"oauth_client_id": clientID,
		"ssh_public_key":  sshKey,
	})
}

var githubSlugSegmentRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// isSafeGitHubSlugSegment memastikan segmen owner atau nama repo GitHub bebas karakter traversal dan query
func isSafeGitHubSlugSegment(seg string, maxLen int) bool {
	if seg == "" || len(seg) > maxLen || seg == "." || seg == ".." || strings.Contains(seg, "..") || strings.HasPrefix(seg, "-") {
		return false
	}
	return githubSlugSegmentRe.MatchString(seg)
}

// parseGitHubRepoSlug memvalidasi slug repositori GitHub agar tepat berformat owner/name yang aman
func parseGitHubRepoSlug(repo string) (string, string, bool) {
	parts := strings.Split(strings.TrimSpace(repo), "/")
	if len(parts) != 2 {
		return "", "", false
	}
	if !isSafeGitHubSlugSegment(parts[0], 39) || !isSafeGitHubSlugSegment(parts[1], 100) {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// validateGitHubAvatarURL memastikan URL avatar hanya menunjuk ke host HTTPS resmi milik GitHub
func validateGitHubAvatarURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return "", false
	}
	if p := u.Port(); p != "" && p != "443" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	allowed := host == "github.com" || host == "avatars.githubusercontent.com" || (strings.HasSuffix(host, ".githubusercontent.com") && !strings.HasPrefix(host, "."))
	if !allowed {
		return "", false
	}
	return u.String(), true
}

// sanitizeAvatarContentType membatasi MIME avatar pada gambar raster aman agar tidak dapat mengeksekusi SVG/HTML
func sanitizeAvatarContentType(raw string) string {
	base := strings.ToLower(strings.TrimSpace(strings.Split(raw, ";")[0]))
	switch base {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return base
	default:
		return "image/png"
	}
}

// handleGitAvatar mem-proxy foto profil GitHub melalui origin panel sendiri agar lolos aturan CSP ketat
func (s *Server) handleGitAvatar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	storedAvatar, _ := s.store.GetSetting(ctx, "github_avatar")
	targetURL, ok := validateGitHubAvatarURL(storedAvatar)
	u := strings.TrimSpace(r.URL.Query().Get("u"))
	if !ok && isSafeGitHubSlugSegment(u, 39) {
		targetURL = "https://github.com/" + url.PathEscape(u) + ".png?size=96"
		ok = true
	}
	if !ok || targetURL == "" {
		http.NotFound(w, r)
		return
	}

	// Klien anti-SSRF yang memblokir IP privat/metadata dan membatasi redirect hanya ke host avatar GitHub
	client := newSSRFSafeClient(8*time.Second, true, true)
	baseCheckRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if _, valid := validateGitHubAvatarURL(req.URL.String()); !valid {
			return fmt.Errorf("redirect avatar ke host di luar GitHub diblokir")
		}
		if baseCheckRedirect != nil {
			return baseCheckRedirect(req, via)
		}
		return nil
	}

	// #nosec G704 -- URL avatar divalidasi hanya ke host HTTPS GitHub dan dilindungi klien anti-SSRF
	req, err := http.NewRequestWithContext(ctx, "GET", targetURL, nil)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	req.Header.Set("User-Agent", "FikPanel-Server")
	// #nosec G704 -- klien anti-SSRF memblokir IP internal/metadata dan membatasi redirect ke host GitHub
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		http.NotFound(w, r)
		return
	}
	defer resp.Body.Close()

	w.Header().Set("Content-Type", sanitizeAvatarContentType(resp.Header.Get("Content-Type")))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 2*1024*1024))
}

// handleGitConnect menghubungkan akun GitHub via Personal Access Token (mendukung repo Private & Public) atau Username Publik
func (s *Server) handleGitConnect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode     string `json:"mode"`     // "token" atau "public"
		Token    string `json:"token"`    // ghp_... / github_pat_...
		Username string `json:"username"` // username/org publik jika mode == "public"
	}
	if !decodeNginxBody(w, r, &req) {
		return
	}

	req.Mode = strings.TrimSpace(strings.ToLower(req.Mode))
	req.Token = strings.TrimSpace(req.Token)
	req.Username = strings.TrimSpace(req.Username)

	client := &http.Client{Timeout: 10 * time.Second}

	if req.Mode == "public" || (req.Token == "" && req.Username != "") {
		if req.Username == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "masukkan username atau organisasi GitHub"})
			return
		}
		apiReq, _ := http.NewRequestWithContext(r.Context(), "GET", "https://api.github.com/users/"+url.PathEscape(req.Username), nil)
		apiReq.Header.Set("Accept", "application/vnd.github+json")
		apiReq.Header.Set("User-Agent", "FikPanel-Server")
		resp, err := client.Do(apiReq)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "gagal menghubungi API GitHub: " + err.Error()})
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("akun GitHub '%s' tidak ditemukan (HTTP %d)", req.Username, resp.StatusCode)})
			return
		}
		var profile struct {
			Login     string `json:"login"`
			AvatarURL string `json:"avatar_url"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&profile)
		if profile.Login == "" {
			profile.Login = req.Username
		}
		_ = s.store.SetSetting(r.Context(), "github_mode", "public")
		_ = s.store.SetSetting(r.Context(), "github_username", profile.Login)
		_ = s.store.SetSetting(r.Context(), "github_avatar", profile.AvatarURL)
		_ = s.store.SetSetting(r.Context(), "github_token", "")
		s.auditSite(r, "git.connect", profile.Login, true, "Menghubungkan akun GitHub mode publik")
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok":         true,
			"connected":  true,
			"mode":       "public",
			"username":   profile.Login,
			"avatar_url": profile.AvatarURL,
		})
		return
	}

	if req.Token == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "token akses GitHub (PAT) tidak boleh kosong"})
		return
	}

	apiReq, _ := http.NewRequestWithContext(r.Context(), "GET", "https://api.github.com/user", nil)
	apiReq.Header.Set("Accept", "application/vnd.github+json")
	apiReq.Header.Set("Authorization", "Bearer "+req.Token)
	apiReq.Header.Set("User-Agent", "FikPanel-Server")

	resp, err := client.Do(apiReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "gagal menghubungi API GitHub: " + err.Error()})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "token GitHub tidak valid atau kedaluwarsa"})
		return
	}

	var profile struct {
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&profile); err != nil || profile.Login == "" {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal membaca profil akun GitHub"})
		return
	}

	_ = s.store.SetSetting(r.Context(), "github_mode", "token")
	_ = s.store.SetSetting(r.Context(), "github_token", req.Token)
	_ = s.store.SetSetting(r.Context(), "github_username", profile.Login)
	_ = s.store.SetSetting(r.Context(), "github_avatar", profile.AvatarURL)
	s.syncGitGlobalCredentials(r.Context(), "")
	s.auditSite(r, "git.connect", profile.Login, true, "Menghubungkan akun GitHub dengan akses penuh (Public & Private)")

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":         true,
		"connected":  true,
		"mode":       "token",
		"username":   profile.Login,
		"avatar_url": profile.AvatarURL,
	})
}

// handleGitDeviceStart memulai alur GitHub OAuth Device Flow resmi (persetujuan browser 1-klik tanpa callback URL)
func (s *Server) handleGitDeviceStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClientID string `json:"client_id"`
	}
	if !decodeNginxBody(w, r, &req) {
		return
	}
	clientID := strings.TrimSpace(req.ClientID)
	if clientID == "" {
		clientID, _ = s.store.GetSetting(r.Context(), "github_oauth_client_id")
	}
	if clientID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "Masukkan Client ID GitHub OAuth App Anda, atau gunakan mode Token Akses 1-Klik di sebelahnya",
		})
		return
	}
	_ = s.store.SetSetting(r.Context(), "github_oauth_client_id", clientID)

	form := url.Values{}
	form.Set("client_id", clientID)
	form.Set("scope", "repo read:user")

	apiReq, _ := http.NewRequestWithContext(r.Context(), "POST", "https://github.com/login/device/code", strings.NewReader(form.Encode()))
	apiReq.Header.Set("Accept", "application/json")
	apiReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	apiReq.Header.Set("User-Agent", "FikPanel-Server")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(apiReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "gagal menghubungi GitHub OAuth: " + err.Error()})
		return
	}
	defer resp.Body.Close()

	var data map[string]interface{}
	_ = json.NewDecoder(resp.Body).Decode(&data)
	if errMsg, ok := data["error_description"].(string); ok && errMsg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errMsg})
		return
	}
	if _, ok := data["device_code"].(string); !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "pastikan Device Flow sudah diaktifkan pada pengaturan GitHub OAuth App Anda"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":               true,
		"device_code":      data["device_code"],
		"user_code":        data["user_code"],
		"verification_uri": data["verification_uri"],
		"expires_in":       data["expires_in"],
		"interval":         data["interval"],
	})
}

// handleGitDevicePoll memeriksa apakah pengguna sudah menekan tombol Authorize di GitHub
func (s *Server) handleGitDevicePoll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClientID   string `json:"client_id"`
		DeviceCode string `json:"device_code"`
	}
	if !decodeNginxBody(w, r, &req) {
		return
	}
	clientID := strings.TrimSpace(req.ClientID)
	if clientID == "" {
		clientID, _ = s.store.GetSetting(r.Context(), "github_oauth_client_id")
	}
	if clientID == "" || strings.TrimSpace(req.DeviceCode) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "parameter client_id dan device_code wajib diisi"})
		return
	}

	form := url.Values{}
	form.Set("client_id", clientID)
	form.Set("device_code", strings.TrimSpace(req.DeviceCode))
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")

	apiReq, _ := http.NewRequestWithContext(r.Context(), "POST", "https://github.com/login/oauth/access_token", strings.NewReader(form.Encode()))
	apiReq.Header.Set("Accept", "application/json")
	apiReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	apiReq.Header.Set("User-Agent", "FikPanel-Server")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(apiReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	defer resp.Body.Close()

	var tokenRes struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		ErrorDesc   string `json:"error_description"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&tokenRes)
	if tokenRes.AccessToken == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok":      true,
			"pending": tokenRes.Error == "authorization_pending" || tokenRes.Error == "slow_down",
			"status":  tokenRes.Error,
			"message": tokenRes.ErrorDesc,
		})
		return
	}

	// Ambil profil user dengan access_token baru
	uReq, _ := http.NewRequestWithContext(r.Context(), "GET", "https://api.github.com/user", nil)
	uReq.Header.Set("Accept", "application/vnd.github+json")
	uReq.Header.Set("Authorization", "Bearer "+tokenRes.AccessToken)
	uReq.Header.Set("User-Agent", "FikPanel-Server")
	uResp, err := client.Do(uReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	defer uResp.Body.Close()
	var profile struct {
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
	}
	_ = json.NewDecoder(uResp.Body).Decode(&profile)

	_ = s.store.SetSetting(r.Context(), "github_mode", "token")
	_ = s.store.SetSetting(r.Context(), "github_token", tokenRes.AccessToken)
	_ = s.store.SetSetting(r.Context(), "github_username", profile.Login)
	_ = s.store.SetSetting(r.Context(), "github_avatar", profile.AvatarURL)
	s.syncGitGlobalCredentials(r.Context(), "")
	s.auditSite(r, "git.connect.oauth", profile.Login, true, "Otorisasi GitHub OAuth Device Flow berhasil")

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":         true,
		"pending":    false,
		"connected":  true,
		"mode":       "token",
		"username":   profile.Login,
		"avatar_url": profile.AvatarURL,
	})
}

// handleGitDisconnect menghapus kredensial akun GitHub dari server termasuk sisa file .git-credentials
func (s *Server) handleGitDisconnect(w http.ResponseWriter, r *http.Request) {
	_ = s.store.SetSetting(r.Context(), "github_mode", "")
	_ = s.store.SetSetting(r.Context(), "github_token", "")
	_ = s.store.SetSetting(r.Context(), "github_username", "")
	_ = s.store.SetSetting(r.Context(), "github_avatar", "")
	if runtime.GOOS != "windows" {
		_ = os.Remove("/root/.git-credentials")
		_ = exec.CommandContext(r.Context(), "git", "config", "--global", "--unset-all", "credential.helper").Run()
	}
	s.auditSite(r, "git.disconnect", "github", true, "Memutuskan koneksi akun GitHub")
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

// handleGitListRepos mengambil daftar repositori GitHub milik akun terhubung
func (s *Server) handleGitListRepos(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token, _ := s.store.GetSetting(ctx, "github_token")
	username, _ := s.store.GetSetting(ctx, "github_username")
	mode, _ := s.store.GetSetting(ctx, "github_mode")

	var apiURL string
	if mode == "token" && token != "" {
		apiURL = "https://api.github.com/user/repos?per_page=100&sort=updated&affiliation=owner,collaborator,organization_member"
	} else if username != "" {
		apiURL = fmt.Sprintf("https://api.github.com/users/%s/repos?per_page=100&sort=updated", url.PathEscape(username))
	} else {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "akun GitHub belum dihubungkan"})
		return
	}

	apiReq, _ := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	apiReq.Header.Set("Accept", "application/vnd.github+json")
	apiReq.Header.Set("User-Agent", "FikPanel-Server")
	if mode == "token" && token != "" {
		apiReq.Header.Set("Authorization", "Bearer "+token)
	}

	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(apiReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "gagal mengambil repositori GitHub: " + err.Error()})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("GitHub API mengembalikan status %d", resp.StatusCode)})
		return
	}

	var repos []GitHubRepoItem
	if err := json.NewDecoder(resp.Body).Decode(&repos); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal membaca daftar repositori"})
		return
	}
	if repos == nil {
		repos = []GitHubRepoItem{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":    true,
		"repos": repos,
	})
}

// handleGitListBranches mengambil daftar branch dari repositori GitHub tertentu
func (s *Server) handleGitListBranches(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	owner, repoName, validSlug := parseGitHubRepoSlug(r.URL.Query().Get("repo"))
	if !validSlug {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format repo harus owner/name yang valid"})
		return
	}
	safeRepoPath := url.PathEscape(owner) + "/" + url.PathEscape(repoName)

	token, _ := s.store.GetSetting(ctx, "github_token")
	apiURL := "https://api.github.com/repos/" + safeRepoPath + "/branches?per_page=100"
	// #nosec G704 -- host tetap api.github.com dengan slug owner/name tervalidasi ketat
	apiReq, err := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "permintaan API GitHub tidak valid"})
		return
	}
	apiReq.Header.Set("Accept", "application/vnd.github+json")
	apiReq.Header.Set("User-Agent", "FikPanel-Server")
	if token != "" {
		apiReq.Header.Set("Authorization", "Bearer "+token)
	}

	// Nonaktifkan redirect agar token Bearer GitHub tidak pernah bocor ke host pihak ketiga
	client := newSSRFSafeClient(10*time.Second, true, false)
	// #nosec G704 -- permintaan ke host tetap api.github.com dilindungi klien anti-SSRF tanpa redirect
	resp, err := client.Do(apiReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	defer resp.Body.Close()

	var raw []struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&raw)
	branches := make([]string, 0, len(raw))
	for _, b := range raw {
		if b.Name != "" {
			branches = append(branches, b.Name)
		}
	}
	if len(branches) == 0 {
		branches = []string{"main", "master"}
	}

	// Inspeksi struktur berkas root repositori agar deteksi runtime, framework, dan SPA akurat
	detectedKind := ""
	detectedFramework := ""
	detectedPostCmd := ""
	packageManager := "npm"
	isStaticSPA := false
	needsDB := false
	isLaravel := false
	isFilament := false

	contentsURL := "https://api.github.com/repos/" + safeRepoPath + "/contents"
	// #nosec G704 -- host tetap api.github.com dengan slug owner/name tervalidasi ketat
	cReq, cReqErr := http.NewRequestWithContext(ctx, "GET", contentsURL, nil)
	if cReqErr == nil {
		cReq.Header.Set("Accept", "application/vnd.github+json")
		cReq.Header.Set("User-Agent", "FikPanel-Server")
		if token != "" {
			cReq.Header.Set("Authorization", "Bearer "+token)
		}
	}
	// #nosec G704 -- permintaan ke host tetap api.github.com dilindungi klien anti-SSRF tanpa redirect
	if cReqErr == nil {
		if cResp, err := client.Do(cReq); err == nil {
			defer cResp.Body.Close()
			var files []struct {
				Name string `json:"name"`
			}
			if json.NewDecoder(cResp.Body).Decode(&files) == nil && len(files) > 0 {
				fileSet := make(map[string]bool, len(files))
				for _, f := range files {
					fileSet[strings.ToLower(f.Name)] = true
				}
				switch {
				case fileSet["pnpm-lock.yaml"]:
					packageManager = "pnpm"
				case fileSet["yarn.lock"]:
					packageManager = "yarn"
				case fileSet["bun.lockb"] || fileSet["bun.lock"]:
					packageManager = "bun"
				}

				fetchRawFile := func(relPath string) []byte {
					// Batasi pembacaan berkas mentah hanya pada manifest yang diizinkan
					if relPath != "composer.json" && relPath != "package.json" {
						return nil
					}
					fURL := "https://api.github.com/repos/" + safeRepoPath + "/contents/" + relPath
					// #nosec G704 -- host tetap api.github.com dengan slug & nama berkas allowlist ketat
					fReq, fErr := http.NewRequestWithContext(ctx, "GET", fURL, nil)
					if fErr != nil {
						return nil
					}
					fReq.Header.Set("Accept", "application/vnd.github.raw")
					fReq.Header.Set("User-Agent", "FikPanel-Server")
					if token != "" {
						fReq.Header.Set("Authorization", "Bearer "+token)
					}
					// #nosec G704 -- permintaan ke host tetap api.github.com dilindungi klien anti-SSRF tanpa redirect
					fResp, err := client.Do(fReq)
					if err != nil {
						return nil
					}
					defer fResp.Body.Close()
					rawBytes, _ := io.ReadAll(io.LimitReader(fResp.Body, 128*1024))
					return rawBytes
				}

				switch {
				case fileSet["composer.json"] || fileSet["artisan"]:
					detectedKind = "php"
					detectedFramework = "PHP"
					needsDB = true
					if fileSet["artisan"] {
						isLaravel = true
						detectedFramework = "Laravel"
						detectedPostCmd = laravelDefaultCmd
					} else {
						detectedPostCmd = "composer install --no-interaction --prefer-dist"
					}
					if fileSet["composer.json"] {
						compStr := strings.ToLower(string(fetchRawFile("composer.json")))
						if strings.Contains(compStr, "filament/filament") {
							isFilament = true
							isLaravel = true
							detectedFramework = "Filament"
						} else if strings.Contains(compStr, "laravel/framework") {
							isLaravel = true
							detectedFramework = "Laravel"
						}
					}
				case fileSet["wp-config-sample.php"] || fileSet["wp-includes"]:
					detectedKind = "php"
					detectedFramework = "WordPress"
					needsDB = true
				case fileSet["go.mod"]:
					detectedKind = "go"
					detectedFramework = "Go"
					detectedPostCmd = "Auto: go build + systemd service"
				case fileSet["requirements.txt"] || fileSet["pyproject.toml"] || fileSet["manage.py"]:
					detectedKind = "python"
					detectedFramework = "Python"
					if fileSet["manage.py"] {
						detectedFramework = "Django"
						needsDB = true
					}
					detectedPostCmd = "Auto: .venv pip install + Uvicorn/Gunicorn systemd"
				case fileSet["package.json"] || fileSet["ecosystem.config.cjs"] || fileSet["ecosystem.config.js"]:
					if fileSet["drizzle.config.ts"] || fileSet["drizzle.config.js"] || fileSet["prisma"] {
						needsDB = true
					}
					if fileSet["package.json"] {
						rawPkg := fetchRawFile("package.json")
						fw, spa, _, _, _, _, hasPrisma, hasDrizzle := inspectPackageJSON(rawPkg)
						detectedFramework = fw
						isStaticSPA = spa
						if hasPrisma || hasDrizzle {
							needsDB = true
						}
					}
					if isStaticSPA {
						detectedKind = "static"
						detectedPostCmd = fmt.Sprintf("Auto: %s install && %s run build → Nginx Static SPA", packageManager, packageManager)
					} else {
						detectedKind = "node"
						if detectedFramework == "" {
							detectedFramework = "Node.js"
						}
						detectedPostCmd = fmt.Sprintf("Auto: %s install && build + PM2 startOrReload", packageManager)
					}
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":                 true,
		"branches":           branches,
		"detected_kind":      detectedKind,
		"detected_framework": detectedFramework,
		"detected_post_cmd":  detectedPostCmd,
		"package_manager":    packageManager,
		"is_static_spa":      isStaticSPA,
		"needs_db":           needsDB,
		"is_laravel":         isLaravel,
		"is_filament":        isFilament,
	})
}

// handleGitSSHKey menghasilkan atau mengembalikan SSH Deploy Key publik milik server
func (s *Server) handleGitSSHKey(w http.ResponseWriter, r *http.Request) {
	key, err := readOrGenerateSSHDeployKey(true)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":             true,
		"ssh_public_key": key,
	})
}

// handleListSiteBackupArchives memindai berkas arsip cadangan lokal (.tar.gz, .tgz, .zip) di server
func (s *Server) handleListSiteBackupArchives(w http.ResponseWriter, r *http.Request) {
	searchDirs := []string{
		"/var/backups/fikpanel",
		"/home/fikpanel/backups",
		"/www/backup/site",
		"/var/backups",
		"/root",
	}

	seen := map[string]bool{}
	var archives []BackupArchiveItem

	for _, dir := range searchDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			lower := strings.ToLower(name)
			if !strings.HasSuffix(lower, ".tar.gz") && !strings.HasSuffix(lower, ".tgz") && !strings.HasSuffix(lower, ".zip") {
				continue
			}
			fullPath := filepath.ToSlash(filepath.Join(dir, name))
			if seen[fullPath] {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			seen[fullPath] = true
			archives = append(archives, BackupArchiveItem{
				Name:      name,
				Path:      fullPath,
				SizeBytes: info.Size(),
				UpdatedAt: info.ModTime().Unix(),
			})
		}
	}
	if archives == nil {
		archives = []BackupArchiveItem{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":       true,
		"archives": archives,
	})
}

// handleUploadSiteBackupArchive menerima unggahan arsip (.zip / .tar.gz) dari browser ke /var/backups/fikpanel
func (s *Server) handleUploadSiteBackupArchive(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(256 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "gagal membaca berkas unggahan (maksimal 256 MB)"})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "berkas arsip tidak ditemukan pada form"})
		return
	}
	defer file.Close()

	baseName := filepath.Base(header.Filename)
	lower := strings.ToLower(baseName)
	if !strings.HasSuffix(lower, ".tar.gz") && !strings.HasSuffix(lower, ".tgz") && !strings.HasSuffix(lower, ".zip") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "hanya mendukung format arsip .tar.gz, .tgz, atau .zip"})
		return
	}

	targetDir := "/var/backups/fikpanel"
	if runtime.GOOS == "windows" {
		targetDir = os.TempDir()
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal menyiapkan direktori cadangan: " + err.Error()})
		return
	}

	dstPath := filepath.Join(targetDir, baseName)
	out, err := os.Create(dstPath)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal menyimpan berkas arsip: " + err.Error()})
		return
	}
	defer out.Close()

	written, err := io.Copy(out, file)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal menulis berkas arsip: " + err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok": true,
		"archive": BackupArchiveItem{
			Name:      baseName,
			Path:      filepath.ToSlash(dstPath),
			SizeBytes: written,
			UpdatedAt: time.Now().Unix(),
		},
	})
}

// applyPostSiteProvisioning menjalankan langkah tambahan setelah situs dibuat:
// 1. Pembuatan Database MySQL Otomatis (dijalankan lebih awal agar siap saat build/migrate Git berjalan)
// 2. Deploy Template (Laravel, WordPress, Express, Gin, FastAPI, SPA)
// 3. Git Clone (termasuk repositori privat), injeksi .env otomatis, sinkronisasi port ecosystem.config.cjs, & Post-Clone Build Command
// 4. Ekstraksi Arsip Backup (.tar.gz / .zip)
// 5. Penerbitan SSL Let's Encrypt Otomatis
func (s *Server) applyPostSiteProvisioning(ctx context.Context, created *store.Site, in SiteInput, uid *int64) map[string]string {
	notes := map[string]string{}
	// Gunakan context background agar tahapan pasca-clone (seperti Auto-SSL setelah composer install yang memakan waktu > 60 detik)
	// tidak batal akibat timeout HTTP request dari browser/proxy
	if s.bgCtx != nil {
		ctx = s.bgCtx
	} else {
		ctx = context.Background()
	}

	dbName := strings.TrimSpace(in.DBName)
	dbUser := strings.TrimSpace(in.DBUser)
	dbPass := strings.TrimSpace(in.DBPass)

	// Jika situs dibuat ulang tanpa centang CreateDB namun database domain ini sudah terdaftar di panel, gunakan kembali kredensialnya
	if !in.CreateDB {
		base := strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				return r
			}
			return '_'
		}, strings.ToLower(created.Domain))
		base = strings.Trim(base, "_")
		if len(base) > 12 {
			base = base[:12]
		}
		if existingDB, err := s.store.GetDatabaseByName(ctx, "mysql", base+"_db"); err == nil && existingDB != nil {
			in.CreateDB = true
			dbName = existingDB.Name
			dbUser = existingDB.Username
			dbPass = existingDB.Password
		}
	}

	// 1. Auto-Create Database MySQL terlebih dahulu agar skema tersedia saat proses build / migrasi Git
	if in.CreateDB && dbName != "" && dbUser != "" && dbPass != "" {
		updateSiteDeployProgress(created.Domain, 18, "database", "Menyiapkan database MySQL ("+dbName+") & kredensial user...")
		if err := database.ProvisionDatabase(ctx, "mysql", dbName, dbUser, dbPass, "localhost"); err != nil {
			notes["db_warning"] = err.Error()
		} else {
			_, _ = s.store.CreateDatabase(ctx, store.DatabaseRecord{
				Engine:    "mysql",
				Name:      dbName,
				Username:  dbUser,
				Password:  dbPass,
				SizeBytes: 4096,
				Location:  "localhost",
				Note:      "Dibuat otomatis bersama situs " + created.Domain,
			})
			notes["database"] = dbName
		}
	}

	// 2. One-Click Deploy Template Nyata (Laravel, WordPress, Express PM2, Go systemd, FastAPI .venv, Static SPA)
	if tpl := strings.TrimSpace(strings.ToLower(in.DeployTemplate)); tpl != "" && created.RootPath != "" && runtime.GOOS != "windows" {
		updateSiteDeployProgress(created.Domain, 45, "template", "Menyiapkan & membangun proyek template "+tpl+"...")
		if err := s.provisionRealDeployTemplate(ctx, created, tpl, dbName, dbUser, dbPass, notes); err != nil {
			notes["template_warning"] = err.Error()
		} else {
			notes["template"] = tpl
		}
	}

	// 3. Git Clone Repository + Auto .env + Sinkronisasi Port Ecosystem PM2 + Build
	if repoURL := strings.TrimSpace(in.GitRepoURL); repoURL != "" && created.RootPath != "" && runtime.GOOS != "windows" {
		updateSiteDeployProgress(created.Domain, 28, "git_clone", "Mengkloning repositori Git dari GitHub...")
		token, _ := s.store.GetSetting(ctx, "github_token")
		if err := s.cloneGitRepoToSite(ctx, created, repoURL, strings.TrimSpace(in.GitBranch), strings.TrimSpace(in.GitPostCmd), token, in.CreateDB, in.AutoSSL, dbName, dbUser, dbPass, notes); err != nil {
			notes["git_warning"] = err.Error()
		} else {
			notes["git"] = "cloned"
		}
	}

	// 4. Restore dari Arsip Backup
	if archivePath := strings.TrimSpace(in.BackupArchive); archivePath != "" && created.RootPath != "" && runtime.GOOS != "windows" {
		updateSiteDeployProgress(created.Domain, 55, "backup", "Mengekstrak arsip backup & memulihkan database...")
		if err := s.extractBackupToSite(ctx, created, archivePath, dbName); err != nil {
			notes["backup_warning"] = err.Error()
		} else {
			notes["backup"] = "restored"
		}
	}

	// 4b. Buat Akun Super Admin Laravel / Filament hanya bila diminta eksplisit oleh admin (tanpa sandi bawaan lemah)
	if created.Kind == "php" && created.RootPath != "" && runtime.GOOS != "windows" && in.CreateAdmin {
		targetDir := created.RootPath
		if filepath.Base(targetDir) == "public" {
			targetDir = filepath.Dir(targetDir)
		}
		_, errArtisan := os.Stat(filepath.Join(targetDir, "artisan"))

		if errArtisan == nil {
			adminName := strings.TrimSpace(in.AdminName)
			if adminName == "" {
				adminName = "Super Admin"
			}
			adminEmail := strings.TrimSpace(in.AdminEmail)
			if adminEmail == "" {
				adminEmail = "admin@" + created.Domain
			}
			adminPass := strings.TrimSpace(in.AdminPass)
			generatedPass := false
			if adminPass == "" {
				adminPass = "Fik_" + randomSecretHex(10)
				generatedPass = true
			}
			updateSiteDeployProgress(created.Domain, 90, "admin", "Membuat akun Super Admin ("+adminEmail+") & role super_admin...")
			if err := s.provisionLaravelSuperAdmin(ctx, created, adminName, adminEmail, adminPass); err != nil {
				notes["admin_warning"] = err.Error()
			} else {
				notes["admin_email"] = adminEmail
				if generatedPass {
					notes["admin_password_generated"] = "true"
				}
			}
		}
	}

	// 5. Auto-Issue Let's Encrypt SSL
	if in.AutoSSL {
		updateSiteDeployProgress(created.Domain, 96, "ssl", "Menerbitkan & memasang sertifikat SSL HTTPS...")
		created.SSLMode = "letsencrypt"
		created.ForceHTTPS = 1
		_ = s.store.UpdateSite(ctx, created)
		_ = s.sites.Apply(ctx, created, "")
		domain := created.Domain
		_ = s.sites.IssueSSL(ctx, created.ID, true, func(ok bool, msg string) {
			_ = s.store.RecordAudit(s.bgCtx, "user", "ssl.issue", domain, ok, msg, uid)
		})
		notes["ssl"] = "issuing"
	}

	// 6. Uji Kesehatan HTTP Lokal Pasca-Deploy (Smoke Test)
	if runtime.GOOS != "windows" {
		updateSiteDeployProgress(created.Domain, 98, "health", "Menjalankan uji kesehatan HTTP origin lokal...")
		hc := runPostDeploySmokeTest(ctx, created)
		notes["health_check"] = hc.Summary
		if hc.OK {
			notes["health_ok"] = "true"
		} else {
			notes["health_ok"] = "false"
		}
	}

	updateSiteDeployProgress(created.Domain, 100, "done", "Deployment selesai! Situs siap digunakan.")
	return notes
}

var ecosystemPortRegex = regexp.MustCompile(`(?i)\bPORT\s*:\s*['"]?(\d{2,5})['"]?`)

// cloneGitRepoToSite mengkloning repositori Git ke direktori proyek situs, menyiapkan .env aman, menyelaraskan port PM2, dan menjalankan build
func (s *Server) cloneGitRepoToSite(ctx context.Context, site *store.Site, repoURL, branch, postCmd, githubToken string, createDB, autoSSL bool, dbName, dbUser, dbPass string, notes map[string]string) error {
	deployStart := time.Now()
	targetDir := site.RootPath
	if filepath.Base(targetDir) == "public" {
		targetDir = filepath.Dir(targetDir)
	}

	// Bersihkan file placeholder sambutan bawaan agar git clone tidak gagal karena folder tidak kosong
	_ = os.Remove(filepath.Join(site.RootPath, "index.html"))
	_ = os.Remove(filepath.Join(site.RootPath, "index.php"))
	_ = os.Remove(filepath.Join(site.RootPath, "package.json"))
	_ = os.Remove(filepath.Join(site.RootPath, "server.js"))
	_ = os.Remove(filepath.Join(site.RootPath, "main.go"))
	_ = os.Remove(filepath.Join(site.RootPath, "main.py"))

	if branch != "" && !isSafeGitBranch(branch) {
		return fmt.Errorf("nama branch Git tidak valid: %q", branch)
	}
	if strings.HasPrefix(strings.TrimSpace(repoURL), "-") {
		return fmt.Errorf("URL repositori Git tidak valid")
	}

	tmpDir := targetDir + "_git_tmp"
	_ = os.RemoveAll(tmpDir)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return fmt.Errorf("gagal menyiapkan direktori clone sementara: %w", err)
	}
	siteUser := resolveSiteRuntimeUser(site.Domain)
	_ = exec.CommandContext(ctx, "chown", siteUser+":"+siteUser, tmpDir).Run()

	// Matikan hooks & fsmonitor dan teruskan token melalui header sementara di environment (bukan di argumen URL)
	args := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"clone", "--depth", "1",
	}
	if branch != "" {
		args = append(args, "-b", branch)
	}
	args = append(args, "--", repoURL, tmpDir)

	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	baseGitEnv := append(sanitizeSiteExecEnv(os.Environ()), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o StrictHostKeyChecking=accept-new", "HOME=/var/www")
	if githubToken != "" && strings.HasPrefix(repoURL, "https://github.com/") {
		baseGitEnv = buildGitAuthEnv(baseGitEnv, githubToken)
	}

	cmd := exec.CommandContext(cctx, "git", args...)
	cmd.Env = baseGitEnv
	configureSiteCmdForSite(cmd, site.Domain)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(tmpDir)
		cleanOut := strings.ReplaceAll(string(out), githubToken, "***")
		return fmt.Errorf("git clone gagal: %s", strings.TrimSpace(cleanOut))
	}

	// Pindahkan seluruh isi tmpDir ke targetDir tanpa melalui shell
	_ = os.MkdirAll(targetDir, 0o755)
	cpCmd := exec.CommandContext(cctx, "cp", "-a", tmpDir+"/.", targetDir+"/")
	if out, err := cpCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(tmpDir)
		return fmt.Errorf("gagal menyalin hasil clone: %s", strings.TrimSpace(string(out)))
	}
	_ = os.RemoveAll(tmpDir)

	// Deteksi otomatis PORT pada ecosystem.config.cjs / ecosystem.config.js dengan batasan rentang aman (3000-9999, bukan port panel/terpakai)
	appPort := "3000"
	if u, err := url.Parse(site.Upstream); err == nil && u.Port() != "" {
		appPort = u.Port()
	}
	for _, ecoName := range []string{"ecosystem.config.cjs", "ecosystem.config.js"} {
		if raw, err := readRegularFileNoSymlink(filepath.Join(targetDir, ecoName), 512*1024); err == nil {
			if m := ecosystemPortRegex.FindStringSubmatch(string(raw)); len(m) == 2 && m[1] != "" {
				if pNum, pErr := strconv.Atoi(m[1]); pErr == nil && pNum >= 3000 && pNum <= 9999 && pNum != 1405 {
					newUpstream := "http://127.0.0.1:" + m[1]
					if !s.isUpstreamPortTaken(ctx, newUpstream, site.ID) {
						appPort = m[1]
						if site.Upstream != newUpstream && (site.Kind == "node" || site.Kind == "proxy") {
							site.Upstream = newUpstream
							_ = s.store.UpdateSite(ctx, site)
							_ = s.sites.Apply(ctx, site, "")
						}
					}
				}
				break
			}
		}
	}

	// Injeksi & sinkronisasi file .env otomatis (anti symlink)
	envPath := filepath.Join(targetDir, ".env")
	existingAppKey := ""
	if rawOldEnv, err := readRegularFileNoSymlink(envPath, 2*1024*1024); err == nil {
		for _, line := range strings.Split(string(rawOldEnv), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "APP_KEY=") && len(trimmed) > len("APP_KEY=") {
				existingAppKey = strings.TrimPrefix(trimmed, "APP_KEY=")
				break
			}
		}
	}
	if existingAppKey == "" {
		keyBytes := make([]byte, 32)
		if _, err := rand.Read(keyBytes); err == nil {
			existingAppKey = "base64:" + base64.StdEncoding.EncodeToString(keyBytes)
		}
	}
	{
		// Pertahankan APP_ENV=production demi keamanan; tampilkan peringatan apabila User belum mengimplementasikan FilamentUser
		appEnvValue := "production"
		if rawComp, err := readRegularFileNoSymlink(filepath.Join(targetDir, "composer.json"), 2*1024*1024); err == nil && strings.Contains(string(rawComp), "filament/filament") {
			if rawUserModel, err := readRegularFileNoSymlink(filepath.Join(targetDir, "app", "Models", "User.php"), 512*1024); err == nil {
				if !strings.Contains(string(rawUserModel), "FilamentUser") && !strings.Contains(string(rawUserModel), "canAccessPanel") {
					if notes != nil {
						notes["filament_user_warning"] = "Model User.php belum mengimplementasikan FilamentUser; tambahkan implementasi FilamentUser::canAccessPanel() agar login Filament diizinkan pada APP_ENV=production."
					}
				}
			}
		}

		// Buat nama cookie sesi dengan prefiks unik tanpa karakter titik (.) agar tidak bertabrakan dengan cookie lama di browser
		sessionCookieName := "fikpanel_" + sanitizeCookieSlug(site.Domain) + "_session"
		appURL := resolveAppURL(ctx, site, autoSSL)
		if notes != nil {
			notes["app_url"] = appURL
		}

		// Hormati Redis bila .env.example memintanya dan Redis aktif di 127.0.0.1:6379; selain itu pakai driver file yang aman
		sessionDriver := "file"
		cacheStore := "file"
		if rawEx, exErr := readRegularFileNoSymlink(filepath.Join(targetDir, ".env.example"), 1*1024*1024); exErr == nil && isLocalRedisListening() {
			exStr := string(rawEx)
			if strings.Contains(exStr, "SESSION_DRIVER=redis") {
				sessionDriver = "redis"
			}
			if strings.Contains(exStr, "CACHE_STORE=redis") || strings.Contains(exStr, "CACHE_DRIVER=redis") {
				cacheStore = "redis"
			}
		}

		var envLines []string
		envLines = append(envLines, fmt.Sprintf("PORT=%s", appPort))
		envLines = append(envLines, "NODE_ENV=production")
		envLines = append(envLines, fmt.Sprintf("APP_NAME=%s", quoteEnvValue(site.Domain)))
		envLines = append(envLines, fmt.Sprintf("APP_ENV=%s", appEnvValue))
		envLines = append(envLines, "APP_DEBUG=false")
		envLines = append(envLines, fmt.Sprintf("APP_URL=%s", appURL))
		envLines = append(envLines, fmt.Sprintf("APP_KEY=%s", existingAppKey))
		envLines = append(envLines, "SESSION_DRIVER="+sessionDriver)
		envLines = append(envLines, fmt.Sprintf("SESSION_COOKIE=%s", sessionCookieName))
		envLines = append(envLines, "CACHE_STORE="+cacheStore)
		if createDB && dbName != "" && dbUser != "" {
			envLines = append(envLines, fmt.Sprintf("DATABASE_URL=\"mysql://%s:%s@127.0.0.1:3306/%s\"", url.QueryEscape(dbUser), url.QueryEscape(dbPass), dbName))
			envLines = append(envLines, "DB_CONNECTION=mysql")
			envLines = append(envLines, "DB_HOST=127.0.0.1")
			envLines = append(envLines, "DB_PORT=3306")
			envLines = append(envLines, fmt.Sprintf("DB_DATABASE=%s", dbName))
			envLines = append(envLines, fmt.Sprintf("DB_USERNAME=%s", dbUser))
			envLines = append(envLines, fmt.Sprintf("DB_PASSWORD=%s", quoteEnvValue(dbPass)))
		}
		// Pertahankan variabel tambahan dari .env.example yang belum didefinisikan di atas (anti symlink)
		if rawExample, err := readRegularFileNoSymlink(filepath.Join(targetDir, ".env.example"), 1*1024*1024); err == nil {
			definedKeys := map[string]bool{
				"PORT": true, "NODE_ENV": true, "APP_NAME": true, "APP_ENV": true,
				"APP_DEBUG": true, "APP_URL": true, "APP_KEY": true, "SESSION_DRIVER": true, "SESSION_COOKIE": true,
				"CACHE_STORE": true, "DATABASE_URL": true, "DB_CONNECTION": true,
				"DB_HOST": true, "DB_PORT": true, "DB_DATABASE": true, "DB_USERNAME": true, "DB_PASSWORD": true,
			}
			for _, line := range strings.Split(string(rawExample), "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || strings.HasPrefix(trimmed, "#") {
					continue
				}
				if eqIdx := strings.IndexByte(trimmed, '='); eqIdx > 0 {
					k := strings.TrimSpace(trimmed[:eqIdx])
					if !definedKeys[k] {
						envLines = append(envLines, trimmed)
						definedKeys[k] = true
					}
				}
			}
		}
		// Simpan .env secara atomik anti-symlink dengan izin ketat 0640 (tidak world-readable)
		_ = writeFileAtomicNoSymlink(envPath, []byte(strings.Join(envLines, "\n")+"\n"), 0o640)
	}

	updateSiteDeployProgress(site.Domain, 44, "env", "Menyuntikkan variabel .env & menyelaraskan struktur direktori...")

	// Siapkan struktur folder wajib Laravel / Filament (storage & bootstrap/cache)
	hasArtisan := false
	if _, err := os.Stat(filepath.Join(targetDir, "artisan")); err == nil {
		hasArtisan = true
		for _, sub := range []string{
			"storage/framework/sessions",
			"storage/framework/views",
			"storage/framework/cache/data",
			"storage/logs",
			"storage/app/public",
			"bootstrap/cache",
		} {
			_ = os.MkdirAll(filepath.Join(targetDir, sub), 0o775)
		}
	}

	// Penyesuaian otomatis Web Root antara proyek berstruktur /public (Laravel/Filament/Symfony) dan PHP biasa (native index.php di root)
	if site.Kind == "php" || site.Kind == "static" {
		hasPubIndex := false
		if st, err := os.Stat(filepath.Join(targetDir, "public", "index.php")); err == nil && !st.IsDir() {
			hasPubIndex = true
		} else if st, err := os.Stat(filepath.Join(targetDir, "public", "index.html")); err == nil && !st.IsDir() {
			hasPubIndex = true
		}
		hasRootIndex := false
		if st, err := os.Stat(filepath.Join(targetDir, "index.php")); err == nil && !st.IsDir() {
			hasRootIndex = true
		} else if st, err := os.Stat(filepath.Join(targetDir, "index.html")); err == nil && !st.IsDir() {
			hasRootIndex = true
		}

		desiredRoot := site.RootPath
		if hasArtisan || hasPubIndex {
			desiredRoot = filepath.ToSlash(filepath.Join(targetDir, "public"))
			_ = os.MkdirAll(desiredRoot, 0o755)
		} else if hasRootIndex && strings.HasSuffix(filepath.ToSlash(site.RootPath), "/public") {
			// Proyek PHP biasa / WordPress yang meletakkan index.php langsung di root proyek (bukan di /public)
			desiredRoot = filepath.ToSlash(targetDir)
			_ = os.Remove(filepath.Join(targetDir, "public"))
		}

		if desiredRoot != "" && desiredRoot != site.RootPath {
			site.RootPath = desiredRoot
			_ = s.store.UpdateSite(ctx, site)
			_ = s.sites.Apply(ctx, site, "")
		}
	}

	hasComposer := false
	if _, err := os.Stat(filepath.Join(targetDir, "composer.json")); err == nil {
		hasComposer = true
	}

	insp := inspectLocalProject(targetDir)
	isNonPHPStack := !hasArtisan && !hasComposer && (site.Kind == "node" || site.Kind == "go" || site.Kind == "python" || insp.IsStaticSPA || insp.Kind == "node" || insp.Kind == "go" || insp.Kind == "python")

	if postCmd != "" || hasArtisan || hasComposer || isNonPHPStack {
		// Pastikan seluruh berkas hasil clone dan .env sudah dimiliki pengguna situs sebelum tahap build berjalan
		if runtime.GOOS != "windows" {
			_ = sites.ApplySitePermissions(ctx, site.Domain, targetDir)
		}
		bctx, bcancel := context.WithTimeout(ctx, 300*time.Second)
		defer bcancel()
		phpBin := resolvePHPBinary(site.PHPVersion)
		compCmd := resolveComposerCommand(phpBin)
		buildEnv := fullRuntimeExecEnv()

		var deployWarnings []string
		var combinedLog []byte
		appendCombined := func(title, out string) {
			combinedLog = append(combinedLog, []byte("==> "+title+"\n")...)
			if trimmed := strings.TrimSpace(out); trimmed != "" {
				combinedLog = append(combinedLog, []byte(trimmed+"\n\n")...)
			} else {
				combinedLog = append(combinedLog, []byte("OK\n\n")...)
			}
		}

		// Otomasi penuh proyek PHP Biasa, Laravel, & Laravel Filament dalam tahapan terukur agar persentase progress akurat
		if hasArtisan {
			// Pastikan ekstensi wajib Filament (php<ver>-intl & bcmath) terpasang sebelum composer install
			if insp.IsFilament {
				updateSiteDeployProgress(site.Domain, 50, "composer", "Memeriksa ekstensi PHP wajib Filament (intl, bcmath)...")
				ensureLaravelPHPExtensions(bctx, site.PHPVersion, appendCombined)
			}

			runStage := func(pct int, stage, label, script string) error {
				updateSiteDeployProgress(site.Domain, pct, stage, label)
				c := exec.CommandContext(bctx, "sh", "-c", script)
				c.Dir = targetDir
				c.Env = buildEnv
				configureSiteCmdForSite(c, site.Domain)
				out, err := c.CombinedOutput()
				combinedLog = append(combinedLog, []byte("==> ["+stage+"] "+label+"\n")...)
				combinedLog = append(combinedLog, out...)
				combinedLog = append(combinedLog, '\n')
				return err
			}

			compInstall := fmt.Sprintf("(%s install --no-interaction --prefer-dist --optimize-autoloader || %s install --no-interaction --prefer-dist --optimize-autoloader --ignore-platform-reqs || %s install --no-interaction --prefer-dist --ignore-platform-reqs --no-scripts)", compCmd, compCmd, compCmd)
			viteBuild := "if [ -f package.json ] && [ ! -f public/build/manifest.json ]; then (if [ -f package-lock.json ]; then (npm ci --no-audit --no-fund || npm install --no-audit --no-fund); else npm install --no-audit --no-fund; fi && npm run build); fi"
			if err := runStage(56, "composer", "Menginstal dependensi Composer ("+phpBin+") & membangun aset Vite...", compInstall+"; "+viteBuild); err != nil {
				deployWarnings = append(deployWarnings, "Tahap composer/build mengembalikan galat; periksa fikpanel-deploy.log")
			}
			if _, statErr := os.Stat(filepath.Join(targetDir, "vendor", "autoload.php")); statErr != nil {
				deployWarnings = append(deployWarnings, "vendor/autoload.php belum terbentuk — cek kecocokan ekstensi PHP pada "+phpBin)
			}

			migErr := runStage(72, "migrate", "Menjalankan migrasi skema database & seeder ("+phpBin+" artisan migrate)...", strings.Join([]string{
				fmt.Sprintf("(%s artisan key:generate --force || true)", phpBin),
				fmt.Sprintf("if ! %s artisan migrate --force; then if [ -f bootstrap/providers.php ]; then cp bootstrap/providers.php bootstrap/providers.php.fikbak && printf '<?php return [];\\n' > bootstrap/providers.php && (%s artisan migrate --force || true); mv bootstrap/providers.php.fikbak bootstrap/providers.php; fi; fi", phpBin, phpBin),
				fmt.Sprintf("(%s artisan package:discover --ansi || true)", phpBin),
				fmt.Sprintf("(%s artisan migrate --force --seed || %s artisan migrate --force)", phpBin, phpBin),
			}, "; "))
			if migErr != nil {
				deployWarnings = append(deployWarnings, "Migrasi database melaporkan peringatan; cek koneksi DB dan fikpanel-deploy.log")
			}

			_ = runStage(84, "filament", "Menyiapkan aset Filament, Shield permission & optimasi cache produksi...", strings.Join([]string{
				fmt.Sprintf("(%s artisan storage:link --force || true)", phpBin),
				fmt.Sprintf("(%s artisan filament:upgrade || %s artisan filament:assets || true)", phpBin, phpBin),
				fmt.Sprintf("(%s artisan shield:generate --all --panel=admin --no-interaction 2>/dev/null || %s artisan shield:generate --all --no-interaction 2>/dev/null || true)", phpBin, phpBin),
				fmt.Sprintf("(%s artisan shield:super-admin --user=1 --panel=admin --no-interaction 2>/dev/null || %s artisan shield:super-admin --user=1 --no-interaction 2>/dev/null || true)", phpBin, phpBin),
				fmt.Sprintf("(%s artisan optimize:clear || true)", phpBin),
				fmt.Sprintf("(%s artisan optimize || (%s artisan config:cache && %s artisan view:cache) || true)", phpBin, phpBin, phpBin),
				fmt.Sprintf("(%s artisan filament:optimize 2>/dev/null || true)", phpBin),
			}, "; "))

			// Hormati perintah post-deploy kustom yang ditulis user bila berbeda dari preset bawaan Laravel
			trimmedPost := strings.TrimSpace(postCmd)
			if trimmedPost != "" && trimmedPost != laravelDefaultCmd && !strings.HasPrefix(trimmedPost, "Auto:") {
				if err := runStage(88, "custom_cmd", "Menjalankan perintah post-deploy kustom...", trimmedPost); err != nil {
					deployWarnings = append(deployWarnings, "Perintah post-deploy kustom selesai dengan error")
				}
			}

			// Bersihkan placeholder stub '{{ ViewAny }}' pada app/Policies/*.php hasil shield:generate
			sanitizeFilamentShieldPolicies(targetDir)

			_ = writeFileAtomicNoSymlink(filepath.Join(targetDir, "fikpanel-deploy.log"), combinedLog, 0o600)
		} else if isNonPHPStack {
			// Pipeline universal zero-config untuk Node.js (PM2), Static SPA (Nginx dist/), Golang (systemd), & Python (.venv + systemd)
			updateSiteDeployProgress(site.Domain, 62, "build", "Membangun proyek "+insp.Framework+" & menyalakan layanan terkelola...")
			nonPHPWarns := s.buildAndStartNonPHPProject(bctx, site, targetDir, buildEnv, appendCombined)
			deployWarnings = append(deployWarnings, nonPHPWarns...)

			trimmedPost := strings.TrimSpace(postCmd)
			isAutoPlaceholder := trimmedPost == "" || strings.HasPrefix(trimmedPost, "Auto:") ||
				trimmedPost == "npm install && npm run build" ||
				trimmedPost == "go build -o app ." ||
				trimmedPost == "pip install -r requirements.txt"
			if !isAutoPlaceholder {
				updateSiteDeployProgress(site.Domain, 86, "custom_cmd", "Menjalankan perintah post-deploy kustom...")
				cCmd := exec.CommandContext(bctx, "sh", "-c", trimmedPost)
				cCmd.Dir = targetDir
				cCmd.Env = buildEnv
				configureSiteCmdForSite(cCmd, site.Domain)
				cOut, cErr := cCmd.CombinedOutput()
				appendCombined(trimmedPost, string(cOut))
				if cErr != nil {
					deployWarnings = append(deployWarnings, "Perintah post-deploy kustom melaporkan galat")
				}
			}
			_ = writeFileAtomicNoSymlink(filepath.Join(targetDir, "fikpanel-deploy.log"), combinedLog, 0o600)
		} else {
			if hasComposer && (postCmd == "" || strings.Contains(postCmd, "composer install")) {
				postCmd = fmt.Sprintf("(%s install --no-interaction --prefer-dist --optimize-autoloader || %s install --no-interaction --prefer-dist --ignore-platform-reqs || %s install --no-interaction --prefer-dist --ignore-platform-reqs --no-scripts)", compCmd, compCmd, compCmd)
			}
			updateSiteDeployProgress(site.Domain, 65, "build", "Menjalankan perintah build & instalasi dependensi proyek...")
			buildCmd := exec.CommandContext(bctx, "sh", "-c", postCmd+"; (command -v pm2 >/dev/null 2>&1 && pm2 save || true)")
			buildCmd.Dir = targetDir
			buildCmd.Env = buildEnv
			configureSiteCmdForSite(buildCmd, site.Domain)
			out, buildErr := buildCmd.CombinedOutput()
			combinedLog = out
			if buildErr != nil {
				deployWarnings = append(deployWarnings, "Perintah build melaporkan galat; periksa fikpanel-deploy.log")
			}
			_ = writeFileAtomicNoSymlink(filepath.Join(targetDir, "fikpanel-deploy.log"), out, 0o600)
		}

		if len(deployWarnings) > 0 && notes != nil {
			notes["deploy_warnings"] = strings.Join(deployWarnings, " | ")
		}

		// Catat riwayat initial deployment ke SQLite agar tampil di Riwayat Deploy & siap di-rollback
		_, branchNow, _, commitNow := inspectProjectGitMeta(targetDir)
		commitMsgBytes, _ := exec.CommandContext(ctx, "git", "-C", targetDir, "log", "-1", "--pretty=%s").Output()
		statusStr := "success"
		if len(deployWarnings) > 0 {
			statusStr = "warning"
		}
		_, _ = s.store.RecordSiteDeployment(ctx, &store.SiteDeployment{
			SiteID:        site.ID,
			Trigger:       "initial",
			Branch:        branchNow,
			OldCommit:     "",
			NewCommit:     commitNow,
			CommitMessage: strings.TrimSpace(string(commitMsgBytes)),
			Status:        statusStr,
			DurationMs:    time.Since(deployStart).Milliseconds(),
			Output:        string(combinedLog),
		})
	}

	// Langkah akhir mutlak untuk seluruh proyek: terapkan kepemilikan terisolasi situs, .env 0600/0640, & izin storage/cache
	if runtime.GOOS != "windows" {
		pctx, pcancel := context.WithTimeout(ctx, 30*time.Second)
		defer pcancel()
		fixSiteWebPermissions(pctx, targetDir, site)
	}

	return nil
}

// provisionDeployTemplate menyiapkan struktur berkas starter sesuai template One-Click Deploy
func provisionDeployTemplate(site *store.Site, tpl, dbName, dbUser, dbPass string) error {
	root := site.RootPath
	projectDir := root
	if filepath.Base(root) == "public" {
		projectDir = filepath.Dir(root)
	}
	_ = os.MkdirAll(root, 0o755)

	switch tpl {
	case "laravel":
		sessionCookieName := sanitizeCookieSlug(site.Domain) + "_session"
		envContent := fmt.Sprintf("APP_NAME=\"%s\"\nAPP_ENV=production\nAPP_DEBUG=false\nAPP_URL=https://%s\nSESSION_COOKIE=%s\n\nDB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_PORT=3306\nDB_DATABASE=%s\nDB_USERNAME=%s\nDB_PASSWORD=%s\n",
			site.Domain, site.Domain, sessionCookieName, dbName, dbUser, dbPass)
		_ = os.WriteFile(filepath.Join(projectDir, ".env"), []byte(envContent), 0o640)
		laravelIndex := fmt.Sprintf(`<?php
// Laravel Starter Point — %s
header('Content-Type: text/html; charset=utf-8');
?>
<!doctype html>
<html lang="id">
<head><meta charset="utf-8"><title>%s — Laravel Ready</title>
<style>body{background:#090d16;color:#f8fafc;font-family:system-ui,sans-serif;display:grid;place-items:center;min-height:100vh;margin:0}.card{background:#111827;border:1px solid #1f2937;border-radius:12px;padding:2rem 2.5rem;max-width:520px}h1{margin:0 0 .5rem;font-size:1.35rem;color:#10b981}p{color:#94a3b8;line-height:1.6;font-size:.92rem}code{background:#090d16;padding:.2rem .45rem;border-radius:4px;color:#e2e8f0}</style>
</head>
<body><div class="card"><h1>Laravel Environment Siap</h1><p>Domain <b>%s</b> dengan PHP <code>%s</code> dan struktur <code>/public</code> siap digunakan. Jalankan <code>composer create-project laravel/laravel .</code> di Terminal atau tarik repositori Git Anda.</p></div></body></html>`, site.Domain, site.Domain, site.Domain, phpVersionLabel(site.PHPVersion))
		_ = os.WriteFile(filepath.Join(root, "index.php"), []byte(laravelIndex), 0o644)
	case "wordpress":
		wpConfig := fmt.Sprintf(`<?php
// Konfigurasi Database WordPress Otomatis — %s
define('DB_NAME', '%s');
define('DB_USER', '%s');
define('DB_PASSWORD', '%s');
define('DB_HOST', 'localhost');
define('DB_CHARSET', 'utf8mb4');
define('DB_COLLATE', '');
$table_prefix = 'wp_';
define('WP_DEBUG', false);
`, site.Domain, dbName, dbUser, dbPass)
		_ = os.WriteFile(filepath.Join(root, "wp-config-sample-fikpanel.php"), []byte(wpConfig), 0o640)
	case "spa":
		spaHTML := fmt.Sprintf(`<!doctype html>
<html lang="id">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>
<style>body{background:#090d16;color:#f8fafc;font-family:system-ui,sans-serif;display:grid;place-items:center;min-height:100vh;margin:0}.box{background:#111827;border:1px solid #1f2937;border-radius:12px;padding:2rem 2.5rem;max-width:500px}</style>
</head>
<body><div id="app" class="box"><h2>%s</h2><p>SPA Routing (React / Vue / Vite / Svelte) aktif dengan fallback <code>index.html</code>.</p></div></body></html>`, site.Domain, site.Domain)
		_ = os.WriteFile(filepath.Join(root, "index.html"), []byte(spaHTML), 0o644)
	}
	return nil
}

func phpVersionLabel(v string) string {
	if v == "" {
		return "FPM Default"
	}
	return v
}

// extractBackupToSite mengekstrak arsip .tar.gz / .tgz / .zip secara aman dari direktori backup tepercaya
func (s *Server) extractBackupToSite(ctx context.Context, site *store.Site, archivePath, dbName string) error {
	cleanPath := filepath.Clean(archivePath)
	// Batasi lokasi arsip hanya dari direktori backup tepercaya (menolak /tmp dan symlink)
	allowedRoots := []string{"/var/backups/fikpanel", "/home/fikpanel/backups", "/www/backup/site", "/var/backups", "/root"}
	allowed := false
	for _, root := range allowedRoots {
		if rel, err := filepath.Rel(root, cleanPath); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			allowed = true
			break
		}
	}
	if !allowed {
		return fmt.Errorf("lokasi berkas arsip tidak diizinkan: %s", cleanPath)
	}
	lst, err := os.Lstat(cleanPath)
	if err != nil || !lst.Mode().IsRegular() {
		return fmt.Errorf("berkas arsip tidak ditemukan atau bukan berkas reguler: %s", cleanPath)
	}
	targetDir := site.RootPath
	if filepath.Base(targetDir) == "public" {
		targetDir = filepath.Dir(targetDir)
	}
	_ = os.MkdirAll(targetDir, 0o755)
	_ = os.Remove(filepath.Join(site.RootPath, "index.html"))
	_ = os.Remove(filepath.Join(site.RootPath, "index.php"))
	_ = sites.ApplySitePermissions(ctx, site.Domain, targetDir)

	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	lower := strings.ToLower(cleanPath)
	var cmd *exec.Cmd
	if strings.HasSuffix(lower, ".zip") {
		cmd = exec.CommandContext(cctx, "unzip", "-o", "-d", targetDir, "--", cleanPath)
	} else {
		cmd = exec.CommandContext(cctx, "tar", "--no-same-owner", "--no-same-permissions", "-xzf", cleanPath, "-C", targetDir)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("gagal mengekstrak arsip: %s", strings.TrimSpace(string(out)))
	}

	// Jika hasil ekstraksi merupakan proyek Laravel/Symfony dengan subfolder public/index.php, arahkan root_path ke /public
	pubIndex := filepath.Join(targetDir, "public", "index.php")
	if st, err := os.Lstat(pubIndex); err == nil && st.Mode().IsRegular() {
		newRoot := filepath.ToSlash(filepath.Join(targetDir, "public"))
		if site.RootPath != newRoot {
			site.RootPath = newRoot
			_ = s.store.UpdateSite(ctx, site)
			_ = s.sites.Apply(ctx, site, "")
		}
	}
	fixSiteWebPermissions(cctx, targetDir, site)

	// Jika ada berkas dump SQL reguler di dalam arsip dan nama database valid, impor secara aman
	if dbName != "" && database.IsValidIdentifier(dbName) {
		if matches, err := filepath.Glob(filepath.Join(targetDir, "database-backup-*.sql")); err == nil && len(matches) > 0 {
			if st, sErr := os.Lstat(matches[0]); sErr == nil && st.Mode().IsRegular() {
				sqlFile, err := os.Open(matches[0])
				if err == nil {
					var importCmd *exec.Cmd
					if _, err := os.Stat("/etc/mysql/debian.cnf"); err == nil {
						importCmd = exec.CommandContext(cctx, "mysql", "--defaults-file=/etc/mysql/debian.cnf", "--", dbName)
					} else {
						importCmd = exec.CommandContext(cctx, "mysql", "-u", "root", "--", dbName)
					}
					importCmd.Stdin = sqlFile
					_ = importCmd.Run()
					_ = sqlFile.Close()
				}
			}
		}
	}
	return nil
}

// handleBatchCreateSites memproses pembuatan banyak situs sekaligus (Batch Create)
func (s *Server) handleBatchCreateSites(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Lines   string `json:"lines"`
		AutoSSL bool   `json:"auto_ssl"`
	}
	if !decodeNginxBody(w, r, &req) {
		return
	}

	rawLines := strings.Split(req.Lines, "\n")
	if len(rawLines) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "masukkan minimal satu baris definisi situs"})
		return
	}

	type BatchResultItem struct {
		Line    string `json:"line"`
		Domain  string `json:"domain"`
		Kind    string `json:"kind"`
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}

	var uid *int64
	if u := GetUserFromContext(r.Context()); u != nil {
		uid = &u.ID
	}

	phpVersions := s.sites.PHPVersions()
	defaultPHP := "8.3"
	if len(phpVersions) > 0 {
		defaultPHP = phpVersions[0]
	}

	var results []BatchResultItem
	createdCount := 0

	for _, raw := range rawLines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Format fleksibel: domain|root_path|kind|php_or_port|create_db
		// Juga mendukung format aaPanel: domain|root_path|ftp|db|php_version
		parts := strings.Split(line, "|")
		domainPart := strings.ReplaceAll(strings.TrimSpace(parts[0]), ",", "\n")
		rootPart := ""
		kindPart := "php"
		phpVer := defaultPHP
		upstream := ""
		createDB := false

		if len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" && strings.TrimSpace(parts[1]) != "1" && strings.TrimSpace(parts[1]) != "0" {
			rootPart = strings.TrimSpace(parts[1])
		}
		if len(parts) >= 3 {
			p2 := strings.TrimSpace(strings.ToLower(parts[2]))
			switch p2 {
			case "php", "static", "node", "go", "python", "proxy":
				kindPart = p2
			}
		}
		if len(parts) >= 4 {
			p3 := strings.TrimSpace(parts[3])
			if p3 == "1" {
				createDB = true
			} else if p3 == "0" || p3 == "static" {
				if len(parts) == 4 {
					kindPart = "static"
				}
			} else if strings.HasPrefix(p3, "http://") || strings.HasPrefix(p3, "https://") {
				upstream = p3
			} else if len(p3) == 2 && p3[0] >= '5' && p3[0] <= '8' {
				// Format aaPanel misal "83" -> "8.3"
				phpVer = fmt.Sprintf("%c.%c", p3[0], p3[1])
			} else if strings.Contains(p3, ".") {
				phpVer = p3
			}
		}
		if len(parts) >= 5 {
			p4 := strings.TrimSpace(parts[4])
			if p4 == "1" {
				createDB = true
			} else if p4 == "0" || strings.EqualFold(p4, "static") {
				kindPart = "static"
			} else if len(p4) == 2 && p4[0] >= '5' && p4[0] <= '8' {
				phpVer = fmt.Sprintf("%c.%c", p4[0], p4[1])
			} else if strings.Contains(p4, ".") {
				phpVer = p4
			}
		}

		in := SiteInput{
			Domains:    domainPart,
			AddWWW:     false,
			Kind:       kindPart,
			RootPath:   rootPart,
			PHPVersion: phpVer,
			Upstream:   upstream,
			AutoSSL:    req.AutoSSL,
			CreateDB:   createDB,
		}
		if createDB {
			cleanDom := strings.NewReplacer(".", "_", "-", "_").Replace(strings.Split(domainPart, "\n")[0])
			if len(cleanDom) > 16 {
				cleanDom = cleanDom[:16]
			}
			in.DBName = cleanDom + "_db"
			in.DBUser = cleanDom + "_u"
			in.DBPass = "Fik_" + randomSecretHex(12)
		}

		siteObj, err := s.buildSite(r, in, &store.Site{SSLMode: "none", ForceHTTPS: 1, Enabled: 1})
		if err != nil {
			results = append(results, BatchResultItem{Line: line, Domain: domainPart, Kind: kindPart, OK: false, Message: err.Error()})
			continue
		}

		created, err := s.store.CreateSite(r.Context(), siteObj)
		if err != nil {
			results = append(results, BatchResultItem{Line: line, Domain: siteObj.Domain, Kind: kindPart, OK: false, Message: err.Error()})
			continue
		}

		if err := s.sites.EnsureRoot(created); err != nil {
			_ = s.store.DeleteSite(r.Context(), created.ID)
			results = append(results, BatchResultItem{Line: line, Domain: created.Domain, Kind: kindPart, OK: false, Message: err.Error()})
			continue
		}
		if err := s.sites.Apply(r.Context(), created, ""); err != nil {
			_ = s.store.DeleteSite(r.Context(), created.ID)
			results = append(results, BatchResultItem{Line: line, Domain: created.Domain, Kind: kindPart, OK: false, Message: err.Error()})
			continue
		}

		_ = s.applyPostSiteProvisioning(r.Context(), created, in, uid)
		createdCount++
		results = append(results, BatchResultItem{
			Line:    line,
			Domain:  created.Domain,
			Kind:    created.Kind,
			OK:      true,
			Message: "Situs aktif di Nginx (" + sites.DefaultRoot(created.Domain, created.Kind, "fikpanel") + ")",
		})
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":            createdCount > 0,
		"created_count": createdCount,
		"total_lines":   len(results),
		"results":       results,
	})
}

// LaravelAdminUserItem merepresentasikan ringkasan akun pengguna di tabel users proyek Laravel / Filament
type LaravelAdminUserItem struct {
	ID    int64    `json:"id"`
	Name  string   `json:"name"`
	Email string   `json:"email"`
	Roles []string `json:"roles"`
}

// findGitRootDir mencari direktori akar proyek yang memuat folder .git dengan menelusuri ke atas (maksimal 4 level direktori induk)
func findGitRootDir(startDir string) string {
	cur := filepath.Clean(strings.TrimSpace(startDir))
	if cur == "" || cur == "." || cur == "/" {
		return ""
	}

	for i := 0; i < 5; i++ {
		gitPath := filepath.Join(cur, ".git")
		if _, err := os.Stat(gitPath); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur || parent == "/" || parent == "." {
			break
		}
		cur = parent
	}
	return ""
}

// candidateProjectDirsForDomain mencari direktori proyek potensial berdasarkan nama domain dan subdomain
func candidateProjectDirsForDomain(domain string) []string {
	domain = strings.TrimSpace(strings.ToLower(domain))
	if domain == "" {
		return nil
	}
	parts := strings.Split(domain, ".")
	sub := parts[0] // contoh: "tools", "kostash", "wa", "vault", "qr", "porto"

	var candidates []string

	// Jalur langsung di /var/www
	candidates = append(candidates,
		filepath.Join("/var/www", domain),
		filepath.Join("/var/www", sub),
	)

	// Cari di /home/*/(projects|apps|web|node)/*
	if entries, err := os.ReadDir("/home"); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			userHome := filepath.Join("/home", e.Name())
			subfolders := []string{"projects/web", "projects/node", "projects", "apps", "web", "node"}
			for _, sf := range subfolders {
				candidates = append(candidates,
					filepath.Join(userHome, sf, sub),
					filepath.Join(userHome, sf, domain),
				)
			}
			// Cek workspace actions-runner jika ada
			runnerWork := filepath.Join(userHome, "actions-runner", "_work")
			if repoEntries, err := os.ReadDir(runnerWork); err == nil {
				for _, re := range repoEntries {
					if re.IsDir() {
						candidates = append(candidates,
							filepath.Join(runnerWork, re.Name(), sub),
							filepath.Join(runnerWork, re.Name(), re.Name()),
						)
					}
				}
			}
		}
	}

	return candidates
}

// resolveProjectDir menentukan direktori induk proyek dari RootPath situs
func resolveProjectDir(rootPath string) string {
	dir := strings.TrimSpace(rootPath)
	if dir == "" {
		return ""
	}
	// Telusuri hierarki direktori untuk menemukan root repositori Git jika ada
	if gitRoot := findGitRootDir(dir); gitRoot != "" {
		return gitRoot
	}
	if filepath.Base(dir) == "public" {
		parent := filepath.Dir(dir)
		if gitRoot := findGitRootDir(parent); gitRoot != "" {
			return gitRoot
		}
		return parent
	}
	return dir
}

// resolveSiteProjectDir menentukan direktori root proyek untuk situs baik statis/PHP maupun proxy
func resolveSiteProjectDir(site *store.Site) string {
	if site == nil {
		return ""
	}
	projectDir := resolveProjectDir(site.RootPath)
	if projectDir == "" && site.Kind == "proxy" {
		for _, cand := range candidateProjectDirsForDomain(site.Domain) {
			if st, err := os.Stat(cand); err == nil && st.IsDir() {
				if gitRoot := findGitRootDir(cand); gitRoot != "" {
					return gitRoot
				}
				return cand
			}
		}
	}
	return projectDir
}

// provisionLaravelSuperAdmin membuat atau memperbarui akun di tabel users serta memberikan role super_admin & admin (Spatie Permission / Filament Shield)
func (s *Server) provisionLaravelSuperAdmin(ctx context.Context, site *store.Site, adminName, adminEmail, adminPass string) error {
	projectDir := resolveSiteProjectDir(site)
	if projectDir == "" {
		return fmt.Errorf("direktori proyek kosong")
	}
	if _, err := os.Stat(filepath.Join(projectDir, "artisan")); err != nil {
		return fmt.Errorf("file artisan tidak ditemukan di %s", projectDir)
	}

	phpBin := resolvePHPBinary(site.PHPVersion)
	// Jika proyek menggunakan bezhansalleh/filament-shield, jalankan sebagai pengguna terisolasi situs untuk membatasi privilege
	if rawComp, err := readRegularFileNoSymlink(filepath.Join(projectDir, "composer.json"), 2*1024*1024); err == nil && strings.Contains(strings.ToLower(string(rawComp)), "bezhansalleh/filament-shield") {
		sctx, scancel := context.WithTimeout(ctx, 45*time.Second)
		shieldCmd := exec.CommandContext(sctx, phpBin, "artisan", "shield:generate", "--all", "--panel=admin", "--no-interaction")
		shieldCmd.Dir = projectDir
		configureSiteCmdForSite(shieldCmd, site.Domain)
		if shieldCmd.Run() != nil {
			shieldCmd2 := exec.CommandContext(sctx, phpBin, "artisan", "shield:generate", "--all", "--no-interaction")
			shieldCmd2.Dir = projectDir
			configureSiteCmdForSite(shieldCmd2, site.Domain)
			_ = shieldCmd2.Run()
		}
		scancel()
	}

	phpScript := `
require "vendor/autoload.php";
$app = require_once "bootstrap/app.php";
$app->make(\Illuminate\Contracts\Console\Kernel::class)->bootstrap();
$name = getenv("FIK_ADMIN_NAME") ?: "Super Admin";
$email = getenv("FIK_ADMIN_EMAIL");
$pass = getenv("FIK_ADMIN_PASS");
$modelClass = "\\App\\Models\\User";
if (!class_exists($modelClass)) {
    fwrite(STDERR, "Model App\\Models\\User tidak ditemukan\n");
    exit(1);
}
$attrs = [
    "name" => $name,
    "password" => \Illuminate\Support\Facades\Hash::make($pass),
];
try {
    $table = (new $modelClass)->getTable();
    $cols = \Illuminate\Support\Facades\Schema::getColumnListing($table);
    if (in_array("email_verified_at", $cols)) { $attrs["email_verified_at"] = now(); }
    if (in_array("is_admin", $cols)) { $attrs["is_admin"] = 1; }
    if (in_array("is_active", $cols)) { $attrs["is_active"] = 1; }
    if (in_array("role", $cols)) { $attrs["role"] = "super_admin"; }
} catch (\Throwable $e) {}
$u = $modelClass::unguarded(fn () => $modelClass::updateOrCreate(["email" => $email], $attrs));
if (class_exists("\\Spatie\\Permission\\Models\\Role") && method_exists($u, "assignRole")) {
    $guard = config("auth.defaults.guard", "web");

    // Perbaiki otomatis placeholder stub Filament Shield (seperti '{{ ViewAny }}') yang tidak terganti
    // apabila sebagian permission_prefixes di config/filament-shield.php dikomentari oleh pengembang proyek.
    $policyDir = base_path("app/Policies");
    $discoveredPerms = [];
    if (is_dir($policyDir)) {
        foreach (glob($policyDir . "/*.php") as $file) {
            $code = @file_get_contents($file);
            if ($code === false) continue;
            $slug = "";
            if (preg_match("/->can\('view_([^'{]+)'\)/", $code, $m)) {
                $slug = $m[1];
            }
            if ($slug !== "" && str_contains($code, "{{")) {
                $replacements = [
                    "'{{ ViewAny }}'"        => "'view_{$slug}'",
                    "'{{ View }}'"           => "'view_{$slug}'",
                    "'{{ Create }}'"         => "'create_{$slug}'",
                    "'{{ Update }}'"         => "'update_{$slug}'",
                    "'{{ Delete }}'"         => "'delete_{$slug}'",
                    "'{{ DeleteAny }}'"      => "'delete_{$slug}'",
                    "'{{ ForceDelete }}'"    => "'delete_{$slug}'",
                    "'{{ ForceDeleteAny }}'" => "'delete_{$slug}'",
                    "'{{ Restore }}'"        => "'update_{$slug}'",
                    "'{{ RestoreAny }}'"     => "'update_{$slug}'",
                    "'{{ Replicate }}'"      => "'update_{$slug}'",
                    "'{{ Reorder }}'"        => "'update_{$slug}'",
                ];
                $code = strtr($code, $replacements);
                @file_put_contents($file, $code);
            }
            if (preg_match_all("/->can\('([^'{]+)'\)/", $code, $matches)) {
                foreach ($matches[1] as $pName) {
                    $discoveredPerms[$pName] = true;
                }
            }
        }
    }

    if (class_exists("\\Spatie\\Permission\\Models\\Permission")) {
        foreach (array_keys($discoveredPerms) as $pName) {
            try {
                \Spatie\Permission\Models\Permission::firstOrCreate(["name" => $pName, "guard_name" => $guard]);
            } catch (\Throwable $e) {}
        }
    }

    $r = \Spatie\Permission\Models\Role::findOrCreate("super_admin", $guard);
    if (class_exists("\\Spatie\\Permission\\Models\\Permission")) {
        $perms = \Spatie\Permission\Models\Permission::where("guard_name", $guard)->get();
        if ($perms->count() > 0) { $r->syncPermissions($perms); }
    }
    $u->assignRole($r);
    try {
        $rAdmin = \Spatie\Permission\Models\Role::findOrCreate("admin", $guard);
        if (isset($perms) && $perms->count() > 0) { $rAdmin->syncPermissions($perms); }
        $u->assignRole($rAdmin);
    } catch (\Throwable $e) {}
    try {
        app(\Spatie\Permission\PermissionRegistrar::class)->forgetCachedPermissions();
    } catch (\Throwable $e) {}
}
echo "OK:" . $u->id;
`
	pctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	cmd := exec.CommandContext(pctx, phpBin, "-r", phpScript)
	cmd.Dir = projectDir
	cmd.Env = append(sanitizeSiteExecEnv(os.Environ()),
		"FIK_ADMIN_NAME="+adminName,
		"FIK_ADMIN_EMAIL="+adminEmail,
		"FIK_ADMIN_PASS="+adminPass,
	)
	configureSiteCmdForSite(cmd, site.Domain)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("gagal membuat akun Super Admin: %s", strings.TrimSpace(string(out)))
	}

	// Pastikan permission cache & log tetap dimiliki oleh pengguna terisolasi situs tanpa mengikuti symlink
	_ = sites.ApplySitePermissions(pctx, site.Domain, projectDir)

	return nil
}

// listLaravelAdminUsers mengambil daftar pengguna beserta role-nya dari proyek Laravel / Filament
func listLaravelAdminUsers(ctx context.Context, domain, projectDir, phpVersion string) ([]LaravelAdminUserItem, bool, bool) {
	hasArtisan := false
	isFilament := false
	if _, err := os.Stat(filepath.Join(projectDir, "artisan")); err == nil {
		hasArtisan = true
	}
	if rawComp, err := os.ReadFile(filepath.Join(projectDir, "composer.json")); err == nil {
		compLower := strings.ToLower(string(rawComp))
		if strings.Contains(compLower, "filament/filament") {
			isFilament = true
			hasArtisan = true
		}
	}
	if !hasArtisan || runtime.GOOS == "windows" {
		return []LaravelAdminUserItem{}, hasArtisan, isFilament
	}

	phpScript := `
require "vendor/autoload.php";
$app = require_once "bootstrap/app.php";
$app->make(\Illuminate\Contracts\Console\Kernel::class)->bootstrap();
$modelClass = "\\App\\Models\\User";
if (!class_exists($modelClass)) { echo "[]"; exit(0); }
$users = $modelClass::query()->orderBy("id", "asc")->limit(25)->get();
$out = [];
foreach ($users as $u) {
    $roles = [];
    if (method_exists($u, "getRoleNames")) {
        try { $roles = $u->getRoleNames()->toArray(); } catch (\Throwable $e) {}
    }
    $out[] = [
        "id" => (int) $u->id,
        "name" => (string) ($u->name ?? ""),
        "email" => (string) ($u->email ?? ""),
        "roles" => array_values($roles),
    ];
}
echo json_encode($out);
`
	lctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(lctx, resolvePHPBinary(phpVersion), "-r", phpScript)
	cmd.Dir = projectDir
	configureSiteCmdForSite(cmd, domain)
	out, err := cmd.Output()
	if err != nil {
		return []LaravelAdminUserItem{}, hasArtisan, isFilament
	}
	var list []LaravelAdminUserItem
	if idx := strings.IndexByte(string(out), '['); idx >= 0 {
		_ = json.Unmarshal(out[idx:], &list)
	}
	if list == nil {
		list = []LaravelAdminUserItem{}
	}
	return list, hasArtisan, isFilament
}

// handleGetSiteLaravelAdmin mengembalikan status proyek Laravel/Filament dan daftar akun admin yang terdaftar di DB proyek
func (s *Server) handleGetSiteLaravelAdmin(w http.ResponseWriter, r *http.Request) {
	id, err := siteID(r)
	if err != nil {
		writeSiteError(w, err)
		return
	}
	site, err := s.store.GetSite(r.Context(), id)
	if err != nil {
		writeSiteError(w, err)
		return
	}
	projectDir := resolveSiteProjectDir(site)
	users, isLaravel, isFilament := listLaravelAdminUsers(r.Context(), site.Domain, projectDir, site.PHPVersion)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":          true,
		"is_laravel":  isLaravel,
		"is_filament": isFilament,
		"users":       users,
	})
}

// handleSaveSiteLaravelAdmin membuat atau memperbarui akun Super Admin pada proyek Laravel / Filament milik situs
func (s *Server) handleSaveSiteLaravelAdmin(w http.ResponseWriter, r *http.Request) {
	id, err := siteID(r)
	if err != nil {
		writeSiteError(w, err)
		return
	}
	site, err := s.store.GetSite(r.Context(), id)
	if err != nil {
		writeSiteError(w, err)
		return
	}
	var req struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decodeNginxBody(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Super Admin"
	}
	email := strings.TrimSpace(req.Email)
	pass := req.Password
	if email == "" || len(pass) < 4 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "email dan password (minimal 4 karakter) wajib diisi"})
		return
	}

	if err := s.provisionLaravelSuperAdmin(r.Context(), site, name, email, pass); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	s.auditSite(r, "site.laravel.admin", site.Domain, true, fmt.Sprintf("Super Admin dibuat/diperbarui: %s", email))
	projectDir := resolveSiteProjectDir(site)
	users, isLaravel, isFilament := listLaravelAdminUsers(r.Context(), site.Domain, projectDir, site.PHPVersion)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":          true,
		"is_laravel":  isLaravel,
		"is_filament": isFilament,
		"users":       users,
	})
}

// SiteDeployProgress merepresentasikan status persentase dan tahapan deployment situs secara real-time
type SiteDeployProgress struct {
	Domain    string `json:"domain"`
	Percent   int    `json:"percent"`
	Stage     string `json:"stage"`
	StepLabel string `json:"step_label"`
	UpdatedAt int64  `json:"updated_at"`
}

var siteDeployProgressMap sync.Map

// updateSiteDeployProgress memperbarui persentase dan deskripsi tahapan deployment untuk domain terkait
func updateSiteDeployProgress(domain string, percent int, stage, stepLabel string) {
	cleanDom := strings.ToLower(strings.TrimSpace(domain))
	prog := SiteDeployProgress{
		Domain:    cleanDom,
		Percent:   percent,
		Stage:     stage,
		StepLabel: stepLabel,
		UpdatedAt: time.Now().UnixMilli(),
	}
	if cleanDom != "" {
		siteDeployProgressMap.Store(cleanDom, prog)
	}
	siteDeployProgressMap.Store("__latest__", prog)
}

// handleGetSiteDeployProgress mengembalikan persentase deployment situs terkini untuk ditampilkan pada progress bar UI
func (s *Server) handleGetSiteDeployProgress(w http.ResponseWriter, r *http.Request) {
	dom := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("domain")))
	if dom != "" {
		if val, ok := siteDeployProgressMap.Load(dom); ok {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"ok":       true,
				"progress": val,
			})
			return
		}
	}
	if val, ok := siteDeployProgressMap.Load("__latest__"); ok {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok":       true,
			"progress": val,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok": true,
		"progress": SiteDeployProgress{
			Domain:    dom,
			Percent:   5,
			Stage:     "init",
			StepLabel: "Menyiapkan provisioning situs...",
			UpdatedAt: time.Now().UnixMilli(),
		},
	})
}

// sanitizeCookieSlug mengubah nama domain menjadi identifier aman tanpa titik (.) untuk nama cookie sesi PHP/Laravel
func sanitizeCookieSlug(domain string) string {
	slug := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return '_'
	}, strings.TrimSpace(domain))
	for strings.Contains(slug, "__") {
		slug = strings.ReplaceAll(slug, "__", "_")
	}
	slug = strings.Trim(slug, "_")
	if slug == "" {
		return "laravel"
	}
	return slug
}

// sanitizeFilamentShieldPolicies memperbaiki otomatis berkas app/Policies/*.php hasil shield:generate
// ketika sebagian permission_prefixes (seperti view_any / delete_any) dikomentari di config/filament-shield.php
// sehingga placeholder stub '{{ ViewAny }}' tidak menyebabkan menu resource hilang di sidebar Filament.
func sanitizeFilamentShieldPolicies(projectDir string) {
	policyDir := filepath.Join(projectDir, "app", "Policies")
	entries, err := os.ReadDir(policyDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".php") {
			continue
		}
		fullPath := filepath.Join(policyDir, entry.Name())
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		code := string(raw)
		if !strings.Contains(code, "{{") {
			continue
		}
		slug := ""
		const marker = "->can('view_"
		if idx := strings.Index(code, marker); idx >= 0 {
			rest := code[idx+len(marker):]
			if endIdx := strings.IndexByte(rest, '\''); endIdx > 0 {
				slug = rest[:endIdx]
			}
		}
		if slug == "" {
			continue
		}
		replacer := strings.NewReplacer(
			"'{{ ViewAny }}'", "'view_"+slug+"'",
			"'{{ View }}'", "'view_"+slug+"'",
			"'{{ Create }}'", "'create_"+slug+"'",
			"'{{ Update }}'", "'update_"+slug+"'",
			"'{{ Delete }}'", "'delete_"+slug+"'",
			"'{{ DeleteAny }}'", "'delete_"+slug+"'",
			"'{{ ForceDelete }}'", "'delete_"+slug+"'",
			"'{{ ForceDeleteAny }}'", "'delete_"+slug+"'",
			"'{{ Restore }}'", "'update_"+slug+"'",
			"'{{ RestoreAny }}'", "'update_"+slug+"'",
			"'{{ Replicate }}'", "'update_"+slug+"'",
			"'{{ Reorder }}'", "'update_"+slug+"'",
		)
		updated := replacer.Replace(code)
		if updated != code {
			_ = os.WriteFile(fullPath, []byte(updated), 0o644)
		}
	}
}

// countReaderLines menghitung jumlah baris pada stream secara efisien dengan buffer 32KB
func countReaderLines(r io.Reader) int64 {
	buf := make([]byte, 32*1024)
	var total int64
	var lastByte byte
	hasBytes := false
	for {
		n, err := r.Read(buf)
		if n > 0 {
			hasBytes = true
			lastByte = buf[n-1]
			total += int64(bytes.Count(buf[:n], []byte{'\n'}))
		}
		if err != nil {
			break
		}
	}
	if hasBytes && lastByte != '\n' {
		total++
	}
	return total
}

// countDomainAccessLogRequests menghitung total permintaan HTTP riil dari log akses Nginx milik situs
func countDomainAccessLogRequests(domain string) int64 {
	if strings.TrimSpace(domain) == "" {
		return 0
	}
	logDir := "/var/log/nginx"
	if runtime.GOOS != "linux" {
		logDir = filepath.Join("dev-data", "nginx", "logs")
	}
	var total int64
	for _, name := range []string{domain + ".access.log", domain + ".access.log.1"} {
		if f, err := os.Open(filepath.Join(logDir, name)); err == nil {
			total += countReaderLines(f)
			_ = f.Close()
		}
	}
	if gzMatches, err := filepath.Glob(filepath.Join(logDir, domain+".access.log.*.gz")); err == nil {
		for _, gzPath := range gzMatches {
			if f, err := os.Open(gzPath); err == nil {
				if gr, err := gzip.NewReader(f); err == nil {
					total += countReaderLines(gr)
					_ = gr.Close()
				}
				_ = f.Close()
			}
		}
	}
	return total
}

// countDomainBackups menghitung jumlah berkas arsip cadangan (.tar.gz/.tgz/.zip) yang terkait dengan domain
func countDomainBackups(domain string) int {
	if strings.TrimSpace(domain) == "" {
		return 0
	}
	safeDom := strings.ToLower(strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_").Replace(domain))
	lowerDom := strings.ToLower(domain)
	dirs := siteBackupSearchDirs()
	count := 0
	seen := map[string]bool{}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := strings.ToLower(e.Name())
			if !strings.HasSuffix(name, ".tar.gz") && !strings.HasSuffix(name, ".tgz") && !strings.HasSuffix(name, ".zip") {
				continue
			}
			if strings.HasPrefix(name, lowerDom) || strings.HasPrefix(name, safeDom) {
				if !seen[name] {
					seen[name] = true
					count++
				}
			}
		}
	}
	return count
}

// inspectProjectGitMeta mendeteksi apakah direktori proyek situs merupakan clone Git serta membaca branch, repo, dan commit aktif
func inspectProjectGitMeta(projectDir string) (hasGit bool, branch, repoSlug, shortCommit string) {
	if strings.TrimSpace(projectDir) == "" {
		return false, "", "", ""
	}
	gitDir := filepath.Join(projectDir, ".git")
	st, err := os.Stat(gitDir)
	if err != nil || !st.IsDir() {
		return false, "", "", ""
	}
	hasGit = true
	branch = "main"

	// Baca branch atau commit dari .git/HEAD
	if headBytes, err := os.ReadFile(filepath.Join(gitDir, "HEAD")); err == nil {
		headStr := strings.TrimSpace(string(headBytes))
		if strings.HasPrefix(headStr, "ref:") {
			refPath := strings.TrimSpace(strings.TrimPrefix(headStr, "ref:"))
			branch = strings.TrimPrefix(refPath, "refs/heads/")
			if refBytes, err := os.ReadFile(filepath.Join(gitDir, filepath.FromSlash(refPath))); err == nil {
				hash := strings.TrimSpace(string(refBytes))
				if len(hash) >= 7 {
					shortCommit = hash[:7]
				}
			} else if packedBytes, err := os.ReadFile(filepath.Join(gitDir, "packed-refs")); err == nil {
				for _, line := range strings.Split(string(packedBytes), "\n") {
					line = strings.TrimSpace(line)
					if strings.HasSuffix(line, " "+refPath) {
						parts := strings.Fields(line)
						if len(parts) >= 2 && len(parts[0]) >= 7 {
							shortCommit = parts[0][:7]
							break
						}
					}
				}
			}
		} else if len(headStr) >= 7 {
			shortCommit = headStr[:7]
			branch = "HEAD"
		}
	}

	// Baca URL remote origin dari .git/config tanpa membocorkan kredensial token
	if cfgBytes, err := os.ReadFile(filepath.Join(gitDir, "config")); err == nil {
		for _, line := range strings.Split(string(cfgBytes), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "url") && strings.Contains(trimmed, "=") {
				parts := strings.SplitN(trimmed, "=", 2)
				rawURL := strings.TrimSpace(parts[1])
				repoSlug = extractCleanRepoSlug(rawURL)
				if repoSlug != "" {
					break
				}
			}
		}
	}
	return hasGit, branch, repoSlug, shortCommit
}

// extractCleanRepoSlug mengekstrak slug owner/repo bersih dari URL remote Git (HTTPS maupun SSH)
func extractCleanRepoSlug(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	if strings.HasPrefix(rawURL, "git@") {
		if idx := strings.IndexByte(rawURL, ':'); idx > 0 && idx+1 < len(rawURL) {
			return strings.TrimSuffix(rawURL[idx+1:], ".git")
		}
	}
	if u, err := url.Parse(rawURL); err == nil && u.Path != "" {
		cleanPath := strings.Trim(strings.TrimSuffix(u.Path, ".git"), "/")
		if cleanPath != "" {
			return cleanPath
		}
	}
	return strings.TrimSuffix(rawURL, ".git")
}

// syncGitGlobalCredentials dinonaktifkan demi keamanan: PAT tidak lagi ditulis ke /root/.git-credentials dan safe.directory "*" tidak digunakan
func (s *Server) syncGitGlobalCredentials(_ context.Context, _ string) {}

// inspectProjectCICDMeta mendeteksi apakah proyek menggunakan pipeline CI/CD (GitHub Actions, Action Runner, GitLab CI, dll.)
func inspectProjectCICDMeta(projectDir string) (hasCICD bool, provider string) {
	if strings.TrimSpace(projectDir) == "" {
		return false, ""
	}

	cleanDir := filepath.Clean(projectDir)

	// 1. Deteksi Self-Hosted Action Runner dari path direktori atau berkas .runner pada direktori induk
	lowerPath := strings.ToLower(filepath.ToSlash(cleanDir))
	if strings.Contains(lowerPath, "actions-runner") || strings.Contains(lowerPath, "/_work/") {
		return true, "actions-runner"
	}

	// Periksa apakah terdapat file .runner di folder induk (hingga 4 level ke atas)
	cur := cleanDir
	for i := 0; i < 4; i++ {
		runnerCfg := filepath.Join(cur, ".runner")
		if st, err := os.Stat(runnerCfg); err == nil && !st.IsDir() {
			return true, "actions-runner"
		}
		parent := filepath.Dir(cur)
		if parent == cur || parent == "/" || parent == "." {
			break
		}
		cur = parent
	}

	// 2. Deteksi GitHub Actions workflows (.github/workflows/*.yml atau *.yaml)
	workflowsDir := filepath.Join(cleanDir, ".github", "workflows")
	if entries, err := os.ReadDir(workflowsDir); err == nil && len(entries) > 0 {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := strings.ToLower(e.Name())
			if strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml") {
				return true, "github-actions"
			}
		}
	}

	// 3. Deteksi committer / commit message dari GitHub Actions bot jika git tersedia
	gitLogsHead := filepath.Join(cleanDir, ".git", "logs", "HEAD")
	if data, err := os.ReadFile(gitLogsHead); err == nil {
		lowerLogs := strings.ToLower(string(data))
		if strings.Contains(lowerLogs, "github-actions") || strings.Contains(lowerLogs, "github-actions[bot]") {
			return true, "github-actions"
		}
	}

	// 4. Deteksi GitLab CI (.gitlab-ci.yml)
	if st, err := os.Stat(filepath.Join(cleanDir, ".gitlab-ci.yml")); err == nil && !st.IsDir() {
		return true, "gitlab-ci"
	}

	// 5. Deteksi Jenkinsfile
	if st, err := os.Stat(filepath.Join(cleanDir, "Jenkinsfile")); err == nil && !st.IsDir() {
		return true, "jenkins"
	}

	return false, ""
}

// enrichSiteRuntimeMeta memperkaya objek Site dengan status hidup aktual, jumlah request log Nginx nyata, jumlah backup, metadata Git, dan pipeline CI/CD
func (s *Server) enrichSiteRuntimeMeta(ctx context.Context, site *store.Site, nginxRunning bool) {
	if site == nil {
		return
	}
	site.LiveStatus, site.LiveDetail = probeSiteLiveStatus(site, nginxRunning)
	site.RequestCount, site.RequestSource = s.countSiteRequests(ctx, site)
	site.BackupCount = countDomainBackups(site.Domain)
	projectDir := resolveSiteProjectDir(site)
	hasGit, branch, repoSlug, shortCommit := inspectProjectGitMeta(projectDir)
	site.HasGit = hasGit
	site.GitBranch = branch
	site.GitRepo = repoSlug
	site.GitCommit = shortCommit

	hasCICD, cicdProvider := inspectProjectCICDMeta(projectDir)
	site.HasCICD = hasCICD
	site.CICDProvider = cicdProvider

	// Deteksi status process manager terkelola (PM2 / systemd), Queue Worker Laravel, dan isolasi pengguna Unix/PHP-FPM
	site.ProcessManager, site.ProcessUnit, site.ProcessState, site.QueueWorkerEnabled = inspectSiteProcess(ctx, site)
	site.UnixUser, site.Isolated, site.PHPPoolSocket = sites.InspectSiteIsolation(site)

	// Lengkapi label framework saja tanpa mengubah kind/vhost secara diam-diam saat read-only listing
	rt := discovery.DetectProjectRuntime(site.RootPath, site.Upstream, site.Domain)
	if site.Framework == "" && rt.Framework != "" {
		site.Framework = rt.Framework
		if site.ID > 0 {
			_ = s.store.UpdateSite(context.Background(), site)
		}
	}
}

// handleSiteGitPull menarik perubahan terbaru dari repositori Git situs dengan maintenance mode, anti-OOM build, dan Laravel/Filament optimize
func (s *Server) handleSiteGitPull(w http.ResponseWriter, r *http.Request) {
	id, err := siteID(r)
	if err != nil {
		writeSiteError(w, err)
		return
	}
	site, err := s.store.GetSite(r.Context(), id)
	if err != nil {
		writeSiteError(w, err)
		return
	}

	cfg, _ := s.store.GetOrInitSiteDeployConfig(r.Context(), id)

	var req struct {
		Command         string `json:"command"`
		RunComposer     *bool  `json:"run_composer"`
		RunMigrate      *bool  `json:"run_migrate"`
		ClearCache      *bool  `json:"clear_cache"`
		AutoOptimize    *bool  `json:"auto_optimize"`
		MaintenanceMode *bool  `json:"maintenance_mode"`
		RebuildAssets   *bool  `json:"rebuild_assets"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	opts := siteDeployOptions{
		Trigger:         "manual",
		CustomCommand:   strings.TrimSpace(req.Command),
		RunComposer:     true,
		RunMigrate:      true,
		ClearCache:      true,
		AutoOptimize:    cfg == nil || cfg.AutoOptimize,
		MaintenanceMode: cfg == nil || cfg.MaintenanceMode,
		RebuildAssets:   cfg == nil || cfg.RebuildAssets,
	}
	if req.RunComposer != nil {
		opts.RunComposer = *req.RunComposer
	}
	if req.RunMigrate != nil {
		opts.RunMigrate = *req.RunMigrate
	}
	if req.ClearCache != nil {
		opts.ClearCache = *req.ClearCache
	}
	if req.AutoOptimize != nil {
		opts.AutoOptimize = *req.AutoOptimize
	}
	if req.MaintenanceMode != nil {
		opts.MaintenanceMode = *req.MaintenanceMode
	}
	if req.RebuildAssets != nil {
		opts.RebuildAssets = *req.RebuildAssets
	}

	// Nonaktifkan WriteDeadline agar pull + composer + vite build di ARM64 tidak terpotong 180s
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	res, err := s.executeSiteDeploy(r.Context(), site, opts)
	if err != nil {
		s.auditSite(r, "site.git.pull", site.Domain, false, err.Error())
		status := http.StatusBadGateway
		if strings.Contains(err.Error(), "tidak memiliki repositori Git") {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}

	s.auditSite(r, "site.git.pull", site.Domain, true, fmt.Sprintf("branch=%s commit=%s->%s (%dms)", res.Branch, res.OldCommit, res.NewCommit, res.DurationMs))
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":                true,
		"domain":            res.Domain,
		"branch":            res.Branch,
		"repo":              res.Repo,
		"old_commit":        res.OldCommit,
		"new_commit":        res.NewCommit,
		"commit_message":    res.CommitMessage,
		"updated":           res.Updated,
		"duration_ms":       res.DurationMs,
		"output":            res.Output,
		"health_ok":         res.HealthOK,
		"health_code":       res.HealthCode,
		"health_latency_ms": res.HealthLatencyMs,
		"health_summary":    res.HealthSummary,
	})
}
