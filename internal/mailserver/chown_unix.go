//go:build unix

package mailserver

import (
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
)

// chownToAnyGroup mengatur kepemilikan grup berkas/direktori secara best-effort ke grup sistem pertama yang tersedia.
// Mengembalikan nil saat proses tidak berjalan sebagai root atau paket mail belum terpasang sehingga grup belum ada.
func chownToAnyGroup(path string, groups ...string) {
	if path == "" || len(groups) == 0 {
		return
	}
	for _, name := range groups {
		grp, err := user.LookupGroup(name)
		if err != nil {
			continue
		}
		gid, err := strconv.Atoi(grp.Gid)
		if err != nil {
			continue
		}
		_ = os.Chown(path, -1, gid)
		return
	}
}

// chownToUserAndGroup mengatur kepemilikan user dan grup berkas secara best-effort (mis. postfix:postfix untuk sasl_passwd.db).
func chownToUserAndGroup(path, userName, groupName string) {
	if path == "" || userName == "" || groupName == "" {
		return
	}
	usr, err := user.Lookup(userName)
	if err != nil {
		return
	}
	grp, err := user.LookupGroup(groupName)
	if err != nil {
		return
	}
	uid, uerr := strconv.Atoi(usr.Uid)
	gid, gerr := strconv.Atoi(grp.Gid)
	if uerr != nil || gerr != nil {
		return
	}
	_ = os.Chown(path, uid, gid)
}

// chownVmailPath mengatur kepemilikan UID/GID 5000:5000 (vmail) pada satu path tanpa menimpa izin mode berkas.
func chownVmailPath(path string) {
	if path == "" {
		return
	}
	_ = os.Chown(path, 5000, 5000)
}

// chownVmailRecursive mengubah kepemilikan seluruh direktori dan berkas di bawah root ke vmail (5000:5000) tanpa mengikuti symlink.
func chownVmailRecursive(root string) {
	if root == "" {
		return
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		_ = os.Chown(p, 5000, 5000)
		return nil
	})
}
