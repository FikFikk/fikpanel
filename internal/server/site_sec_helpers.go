package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	reSafeGitBranch = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,128}$`)
	reSafeGoSubdir  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	reSafePyModName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
)

// setEnvOverride memperbarui atau menambahkan pasangan KEY=VALUE pada slice environment perintah
func setEnvOverride(env []string, key, val string) []string {
	prefix := key + "="
	for i, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			env[i] = prefix + val
			return env
		}
	}
	return append(env, prefix+val)
}

// isAllowedSiteExecEnvKey menentukan apakah nama variabel environment aman diteruskan ke proses build/situs tenant
func isAllowedSiteExecEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return false
	}
	switch upper {
	case "PATH", "LANG", "LANGUAGE", "TZ", "TERM", "COLORTERM", "SHELL", "USER", "LOGNAME",
		"HOME", "TMP", "TMPDIR", "TEMP",
		"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR",
		"CI", "DEBIAN_FRONTEND", "NO_COLOR", "FORCE_COLOR",
		"NODE_ENV", "NODE_OPTIONS", "YARN_CACHE_FOLDER", "PNPM_HOME", "BUN_INSTALL", "PM2_HOME",
		"GOPATH", "GOCACHE", "GOMODCACHE", "GOENV", "CGO_ENABLED", "GOOS", "GOARCH",
		"PIP_CACHE_DIR", "PIP_DISABLE_PIP_VERSION_CHECK", "PYTHONUNBUFFERED", "VIRTUAL_ENV",
		"PHP_INI_SCAN_DIR",
		"GIT_TERMINAL_PROMPT", "GIT_SSH_COMMAND", "GIT_CONFIG_COUNT",
		"NO_PROXY",
		"SYSTEMROOT", "COMSPEC", "WINDIR", "PATHEXT":
		return true
	}
	for _, pref := range []string{"LC_", "COMPOSER_", "NPM_CONFIG_", "GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_", "FIK_ADMIN_"} {
		if strings.HasPrefix(upper, pref) {
			return true
		}
	}
	return false
}

// sanitizeSiteExecEnv menyaring environment dengan allowlist ketat agar rahasia daemon root
// (seperti GITHUB_TOKEN, CLOUDFLARE_API_TOKEN, AWS_*, FIKPANEL_*, AI key) tidak pernah bocor ke proses tenant.
func sanitizeSiteExecEnv(env []string) []string {
	out := make([]string, 0, len(env))
	idxByKey := make(map[string]int, len(env))
	for _, kv := range env {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		k := kv[:eq]
		if !isAllowedSiteExecEnvKey(k) {
			continue
		}
		if prevIdx, exists := idxByKey[k]; exists {
			out[prevIdx] = kv
		} else {
			idxByKey[k] = len(out)
			out = append(out, kv)
		}
	}
	return out
}

// isSafeGitBranch memvalidasi nama branch Git agar tidak dapat menyisipkan flag CLI (seperti `--upload-pack`)
func isSafeGitBranch(b string) bool {
	s := strings.TrimSpace(b)
	if s == "" || strings.HasPrefix(s, "-") || strings.Contains(s, "..") {
		return false
	}
	return reSafeGitBranch.MatchString(s)
}

// buildGitAuthEnv menyuntikkan token GitHub secara ephemereal lewat GIT_CONFIG_COUNT (tidak pernah menyentuh .git/config atau /proc/cmdline)
func buildGitAuthEnv(baseEnv []string, githubToken string) []string {
	tok := strings.TrimSpace(githubToken)
	out := make([]string, 0, len(baseEnv)+4)
	for _, kv := range baseEnv {
		if strings.HasPrefix(kv, "GIT_CONFIG_COUNT=") ||
			strings.HasPrefix(kv, "GIT_CONFIG_KEY_") ||
			strings.HasPrefix(kv, "GIT_CONFIG_VALUE_") {
			continue
		}
		out = append(out, kv)
	}
	if tok == "" {
		return out
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + tok))
	out = append(out,
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.https://github.com/.extraheader",
		"GIT_CONFIG_VALUE_0=AUTHORIZATION: basic "+basic,
	)
	return out
}

// randomSecretHex membangkitkan string rahasia acak berbasis crypto/rand (CSPRNG)
func randomSecretHex(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "FikPanelFallbackErr000"
	}
	return hex.EncodeToString(b)
}

// readRegularFileNoSymlink membaca berkas reguler secara aman (menolak symlink & batas ukuran maksimum)
func readRegularFileNoSymlink(path string, maxBytes int64) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("berkas %s bukan berkas reguler yang aman (symlink/device ditolak)", filepath.Base(path))
	}
	if maxBytes > 0 && fi.Size() > maxBytes {
		return nil, fmt.Errorf("ukuran berkas %s melebihi batas maksimum", filepath.Base(path))
	}
	return os.ReadFile(path)
}

// writeFileAtomicNoSymlink menulis berkas secara atomik melalui temp file + rename agar tidak pernah mengikuti symlink milik tenant
func writeFileAtomicNoSymlink(targetPath string, data []byte, perm os.FileMode) error {
	if fi, err := os.Lstat(targetPath); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("penulisan ditolak: %s adalah symlink", filepath.Base(targetPath))
		}
	}
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".fikpanel-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
