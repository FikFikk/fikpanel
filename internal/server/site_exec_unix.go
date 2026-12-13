//go:build !windows

package server

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"fikpanel/internal/sites"
)

// resolveSiteRuntimeUser mengembalikan nama pengguna Unix terisolasi khusus situs jika sudah tersedia,
// atau mundur aman ke www-data untuk situs lawas yang belum dimigrasi.
func resolveSiteRuntimeUser(domain string) string {
	if strings.TrimSpace(domain) != "" && sites.SiteUserExists(domain) {
		return sites.SiteUnixUser(domain)
	}
	return "www-data"
}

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

// configureSiteCmdForSite menurunkan hak akses eksekusi perintah proyek situs ke pengguna Unix terisolasi situs
// (atau fallback www-data) sekaligus mengarahkan HOME/cache build ke direktori privat situs agar tidak pernah
// berjalan sebagai root maupun saling berbagi cache antar situs.
func configureSiteCmdForSite(cmd *exec.Cmd, domain string) {
	if os.Geteuid() != 0 {
		return
	}
	targetUser := resolveSiteRuntimeUser(domain)
	u, err := user.Lookup(targetUser)
	if err != nil {
		if targetUser != "www-data" {
			u, err = user.Lookup("www-data")
		}
		if err != nil {
			return
		}
		targetUser = "www-data"
	}
	uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
	if err1 != nil || err2 != nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid: uint32(uid),
			Gid: uint32(gid),
		},
	}

	// Bila berjalan sebagai pengguna khusus situs, arahkan HOME dan cache build ke direktori 0700 miliknya
	if targetUser != "www-data" && strings.TrimSpace(domain) != "" {
		homeDir := sites.SiteHomeDir(domain)
		if st, statErr := os.Stat(homeDir); statErr == nil && st.IsDir() {
			env := cmd.Env
			if len(env) == 0 {
				env = os.Environ()
			} else {
				cp := make([]string, len(env))
				copy(cp, env)
				env = cp
			}
			env = setEnvOverride(env, "HOME", homeDir)
			env = setEnvOverride(env, "XDG_CACHE_HOME", filepath.Join(homeDir, ".cache"))
			env = setEnvOverride(env, "COMPOSER_HOME", filepath.Join(homeDir, ".composer"))
			env = setEnvOverride(env, "NPM_CONFIG_CACHE", filepath.Join(homeDir, ".npm"))
			env = setEnvOverride(env, "GOPATH", filepath.Join(homeDir, "go"))
			env = setEnvOverride(env, "GOCACHE", filepath.Join(homeDir, ".cache", "go-build"))
			env = setEnvOverride(env, "PIP_CACHE_DIR", filepath.Join(homeDir, ".cache", "pip"))
			cmd.Env = env
		}
	}
}

// configureSiteCmdAsWebUser menurunkan hak akses eksekusi perintah proyek situs ke www-data
func configureSiteCmdAsWebUser(cmd *exec.Cmd) {
	configureSiteCmdForSite(cmd, "")
}
