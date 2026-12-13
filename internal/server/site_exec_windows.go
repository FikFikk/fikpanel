//go:build windows

package server

import "os/exec"

// resolveSiteRuntimeUser mengembalikan pengguna fallback standar untuk mode pengembangan Windows
func resolveSiteRuntimeUser(_ string) string { return "www-data" }

// configureSiteCmdForSite adalah no-op aman untuk mode pengembangan Windows
func configureSiteCmdForSite(_ *exec.Cmd, _ string) {}

// configureSiteCmdAsWebUser adalah no-op aman untuk mode pengembangan Windows
func configureSiteCmdAsWebUser(_ *exec.Cmd) {}
