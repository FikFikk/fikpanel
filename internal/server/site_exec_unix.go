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

// configureSiteCmdForSite menurunkan hak akses eksekusi perintah proyek situs ke pengguna Unix terisolasi situs
// (atau fallback www-data), menghapus grup tambahan root, menyaring environment daemon root dengan allowlist ketat,
// serta mengarahkan HOME/cache build ke direktori privat situs agar tidak pernah berjalan sebagai root maupun
// membocorkan rahasia host lintas situs.
func configureSiteCmdForSite(cmd *exec.Cmd, domain string) {
	// Selalu saring environment agar rahasia daemon (GITHUB_TOKEN, CLOUDFLARE_*, AWS_*, dll.) tidak diwariskan ke proses situs
	baseEnv := cmd.Env
	if len(baseEnv) == 0 {
		baseEnv = os.Environ()
	}
	env := sanitizeSiteExecEnv(baseEnv)

	if os.Geteuid() != 0 {
		cmd.Env = env
		return
	}
	targetUser := resolveSiteRuntimeUser(domain)
	u, err := user.Lookup(targetUser)
	if err != nil {
		if targetUser != "www-data" {
			u, err = user.Lookup("www-data")
		}
		if err != nil {
			cmd.Env = env
			return
		}
		targetUser = "www-data"
	}
	uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
	if err1 != nil || err2 != nil {
		cmd.Env = env
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid:    uint32(uid),
			Gid:    uint32(gid),
			Groups: []uint32{}, // Kosongkan supplementary groups agar tidak mewarisi grup root
		},
	}

	// Bila berjalan sebagai pengguna khusus situs, arahkan HOME dan cache build ke direktori 0700 miliknya
	if targetUser != "www-data" && strings.TrimSpace(domain) != "" {
		homeDir := sites.SiteHomeDir(domain)
		if st, statErr := os.Stat(homeDir); statErr == nil && st.IsDir() {
			env = setEnvOverride(env, "HOME", homeDir)
			env = setEnvOverride(env, "XDG_CACHE_HOME", filepath.Join(homeDir, ".cache"))
			env = setEnvOverride(env, "COMPOSER_HOME", filepath.Join(homeDir, ".composer"))
			env = setEnvOverride(env, "NPM_CONFIG_CACHE", filepath.Join(homeDir, ".npm"))
			env = setEnvOverride(env, "GOPATH", filepath.Join(homeDir, "go"))
			env = setEnvOverride(env, "GOCACHE", filepath.Join(homeDir, ".cache", "go-build"))
			env = setEnvOverride(env, "PIP_CACHE_DIR", filepath.Join(homeDir, ".cache", "pip"))
		}
	}
	cmd.Env = env
}

// configureSiteCmdAsWebUser menurunkan hak akses eksekusi perintah proyek situs ke www-data
func configureSiteCmdAsWebUser(cmd *exec.Cmd) {
	configureSiteCmdForSite(cmd, "")
}
