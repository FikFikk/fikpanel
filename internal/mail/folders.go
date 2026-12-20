package mail

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// Tebakan role berdasarkan nama folder umum (fallback bila server tanpa SPECIAL-USE)
var roleByName = map[string]FolderRole{
	"sent": RoleSent, "sent items": RoleSent, "sent messages": RoleSent, "sent mail": RoleSent, "terkirim": RoleSent,
	"drafts": RoleDrafts, "draft": RoleDrafts, "draf": RoleDrafts,
	"trash": RoleTrash, "deleted items": RoleTrash, "deleted messages": RoleTrash, "bin": RoleTrash, "sampah": RoleTrash,
	"junk": RoleJunk, "spam": RoleJunk, "junk e-mail": RoleJunk,
	"archive": RoleArchive, "archives": RoleArchive, "arsip": RoleArchive,
}

var roleOrder = map[FolderRole]int{RoleInbox: 0, RoleDrafts: 1, RoleSent: 2, RoleArchive: 3, RoleJunk: 4, RoleTrash: 5, RoleNone: 6}

func hasAttr(attrs []imap.MailboxAttr, want imap.MailboxAttr) bool {
	for _, a := range attrs {
		if strings.EqualFold(string(a), string(want)) {
			return true
		}
	}
	return false
}

// Urutan pencocokan SPECIAL-USE dibuat deterministik agar tidak bergantung urutan iterasi map
var specialUseRoles = []struct {
	attr imap.MailboxAttr
	role FolderRole
}{
	{imap.MailboxAttrSent, RoleSent},
	{imap.MailboxAttrDrafts, RoleDrafts},
	{imap.MailboxAttrTrash, RoleTrash},
	{imap.MailboxAttrJunk, RoleJunk},
	{imap.MailboxAttrArchive, RoleArchive},
}

func roleOf(l *imap.ListData) FolderRole {
	if strings.EqualFold(l.Mailbox, "INBOX") {
		return RoleInbox
	}
	for _, sr := range specialUseRoles {
		if hasAttr(l.Attrs, sr.attr) {
			return sr.role
		}
	}
	name := strings.ToLower(l.Mailbox)
	if l.Delim != 0 {
		if idx := strings.IndexRune(name, l.Delim); idx >= 0 {
			// Fallback nama hanya berlaku untuk folder tingkat atas atau anak langsung INBOX
			parent := name[:idx]
			child := name[idx+1:]
			if parent != "inbox" || strings.ContainsRune(child, l.Delim) {
				return RoleNone
			}
			name = child
		}
	}
	return roleByName[name]
}

// fetchFolders menjalankan IMAP LIST dengan atau tanpa ekstensi LIST-STATUS untuk dukungan fallback lintas server.
func (s *Service) fetchFolders(ctx context.Context, a Account, useListStatus bool) ([]Folder, error) {
	var out []Folder
	err := s.pool.With(ctx, a, func(c *imapclient.Client) error {
		caps := c.Caps()
		var opts *imap.ListOptions
		withStatus := false
		if useListStatus {
			opts = &imap.ListOptions{ReturnSpecialUse: caps.Has(imap.CapSpecialUse)}
			withStatus = caps.Has(imap.CapListStatus) || caps.Has(imap.CapIMAP4rev2)
			if withStatus {
				opts.ReturnStatus = &imap.StatusOptions{NumMessages: true, NumUnseen: true}
			}
		}
		list, err := c.List("", "*", opts).Collect()
		if err != nil {
			return fmt.Errorf("LIST folder gagal: %w", err)
		}
		out = make([]Folder, 0, len(list))
		for _, l := range list {
			f := Folder{
				Name:     l.Mailbox,
				Role:     roleOf(l),
				NoSelect: hasAttr(l.Attrs, imap.MailboxAttrNoSelect) || hasAttr(l.Attrs, imap.MailboxAttrNonExistent),
			}
			if l.Delim != 0 {
				f.Delim = string(l.Delim)
			}
			st := l.Status
			if st == nil && !withStatus && !f.NoSelect {
				var serr error
				if st, serr = c.Status(l.Mailbox, &imap.StatusOptions{NumMessages: true, NumUnseen: true}).Wait(); serr != nil {
					if isConnBroken(serr) {
						return serr
					}
					st = nil
				}
			}
			if st != nil {
				if st.NumMessages != nil {
					f.Total = *st.NumMessages
				}
				if st.NumUnseen != nil {
					f.Unseen = *st.NumUnseen
				}
			}
			out = append(out, f)
		}
		return nil
	})
	return out, err
}

// Folders mengembalikan daftar folder + jumlah total/belum dibaca (LIST-STATUS bila didukung, fallback ke LIST+STATUS standar)
func (s *Service) Folders(ctx context.Context, a Account) ([]Folder, error) {
	key := a.poolKey() + "|folders"
	if f, ok := s.folders.Get(key); ok {
		return f, nil
	}
	out, err := s.fetchFolders(ctx, a, true)
	if err != nil && ctx.Err() == nil {
		// Fallback ke LIST standar + STATUS per folder bila server memutuskan/menolak ekstensi LIST-STATUS.
		if fallback, ferr := s.fetchFolders(ctx, a, false); ferr == nil {
			out, err = fallback, nil
		}
	}
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if roleOrder[out[i].Role] != roleOrder[out[j].Role] {
			return roleOrder[out[i].Role] < roleOrder[out[j].Role]
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	s.folders.Put(key, out, int64(len(out))*160)
	return out, nil
}

// roleFolder mencari nama folder untuk role tertentu; string kosong bila tidak ada
func (s *Service) roleFolder(ctx context.Context, a Account, role FolderRole) (string, error) {
	folders, err := s.Folders(ctx, a)
	if err != nil {
		return "", err
	}
	for _, f := range folders {
		if f.Role == role && !f.NoSelect {
			return f.Name, nil
		}
	}
	return "", nil
}

// CreateFolder membuat folder IMAP baru dan menginvalidasi cache daftar folder akun
func (s *Service) CreateFolder(ctx context.Context, a Account, name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", invalidf("nama folder wajib diisi")
	}
	folder, err := NormalizeFolder(name)
	if err != nil {
		return "", err
	}
	if strings.EqualFold(folder, "INBOX") {
		return "", invalidf("folder INBOX sudah ada dan tidak dapat dibuat ulang")
	}
	err = s.pool.With(ctx, a, func(c *imapclient.Client) error {
		if err := c.Create(folder, nil).Wait(); err != nil {
			if isConnBroken(err) {
				return err
			}
			return fmt.Errorf("%w: gagal membuat folder %q: %v", ErrInvalid, folder, err)
		}
		s.invalidateFolder(a, folder)
		return nil
	})
	if err != nil {
		return "", err
	}
	return folder, nil
}

// DeleteFolder menghapus folder IMAP selain INBOX dan membersihkan cache folder/pesan terkait
func (s *Service) DeleteFolder(ctx context.Context, a Account, name string) error {
	if strings.TrimSpace(name) == "" {
		return invalidf("nama folder wajib diisi")
	}
	folder, err := NormalizeFolder(name)
	if err != nil {
		return err
	}
	if strings.EqualFold(folder, "INBOX") {
		return invalidf("folder INBOX tidak dapat dihapus")
	}
	return s.pool.With(ctx, a, func(c *imapclient.Client) error {
		if err := c.Delete(folder).Wait(); err != nil {
			if isConnBroken(err) {
				return err
			}
			return fmt.Errorf("%w: gagal menghapus folder %q: %v", ErrNotFound, folder, err)
		}
		s.invalidateFolder(a, folder)
		s.msgs.DeletePrefix(a.poolKey() + "|m|" + folder + "|")
		return nil
	})
}
