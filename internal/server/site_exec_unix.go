//go:build !windows

package server

import (
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// configureSiteCmdAsWebUser menurunkan hak akses eksekusi perintah proyek situs ke www-data agar P7/repo Git tidak pernah dieksekusi sebagai root
func configureSiteCmdAsWebUser(cmd *exec.Cmd) {
	if os.Geteuid() != 0 {
		return
	}
	u, err := user.Lookup("www-data")
	if err != nil {
		return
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
