//go:build !windows

package database

import (
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// configureUnprivilegedPHPProc menurunkan hak akses proses server PHP phpMyAdmin ke user www-data saat daemon berjalan sebagai root
func configureUnprivilegedPHPProc(cmd *exec.Cmd) {
	if os.Geteuid() != 0 {
		return
	}
	u, err := user.Lookup("www-data")
	if err != nil {
		// Fallback ke nobody bila www-data belum ada
		u, err = user.Lookup("nobody")
		if err != nil {
			return
		}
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
}
