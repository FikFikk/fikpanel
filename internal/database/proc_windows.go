//go:build windows

package database

import "os/exec"

// configureUnprivilegedPHPProc adalah no-op aman untuk lingkungan pengembangan Windows
func configureUnprivilegedPHPProc(_ *exec.Cmd) {}
