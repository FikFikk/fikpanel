//go:build windows

package server

import "os/exec"

// configureSiteCmdAsWebUser adalah no-op aman untuk mode pengembangan Windows
func configureSiteCmdAsWebUser(_ *exec.Cmd) {}
