package mail

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	gomail "github.com/emersion/go-message/mail"
)

func fromIMAPAddrs(list []imap.Address) []Address {
	out := make([]Address, 0, len(list))
	for i := range list {
		a := &list[i]
		if a.IsGroupStart() || a.IsGroupEnd() {
			continue
		}
		out = append(out, Address{Name: a.Name, Email: a.Addr()})
	}
	return out
}

func hasFlag(flags []imap.Flag, want imap.Flag) bool {
	for _, f := range flags {
		if strings.EqualFold(string(f), string(want)) {
			return true
		}
	}
	return false
}

// hasAttachment mendeteksi lampiran dari BODYSTRUCTURE tanpa mengunduh isi pesan
func hasAttachment(bs imap.BodyStructure) bool {
	if bs == nil {
		return false
	}
	found := false
	bs.Walk(func(_ []int, part imap.BodyStructure) bool {
		sp, ok := part.(*imap.BodyStructureSinglePart)
		if !ok {
			return true
		}
		d := sp.Disposition()
		if d != nil && strings.EqualFold(d.Value, "attachment") {
			found = true
		} else if sp.Filename() != "" && (d == nil || !strings.EqualFold(d.Value, "inline")) {
			found = true
		}
		return true
	})
	return found
}

func toEnvelope(m *imapclient.FetchMessageBuffer) Envelope {
	e := Envelope{UID: uint32(m.UID), Size: m.RFC822Size, From: []Address{}, To: []Address{}, HasAttachment: hasAttachment(m.BodyStructure)}
	if !m.InternalDate.IsZero() {
		e.Date = m.InternalDate.Unix()
	}
	if env := m.Envelope; env != nil {
		e.Subject = env.Subject
		e.From = fromIMAPAddrs(env.From)
		e.To = fromIMAPAddrs(env.To)
		if !env.Date.IsZero() {
			e.Date = env.Date.Unix()
		}
	}
	e.Seen = hasFlag(m.Flags, imap.FlagSeen)
	e.Flagged = hasFlag(m.Flags, imap.FlagFlagged)
	e.Answered = hasFlag(m.Flags, imap.FlagAnswered)
	e.Draft = hasFlag(m.Flags, imap.FlagDraft)
	return e
}

// buildCriteria: pencarian default pada header (cepat, ter-index Dovecot); Deep=true memakai TEXT
func buildCriteria(q ListQuery) *imap.SearchCriteria {
	crit := &imap.SearchCriteria{}
	if q.UnreadOnly {
		crit.NotFlag = []imap.Flag{imap.FlagSeen}
	}
	if q.StarredOnly {
		crit.Flag = []imap.Flag{imap.FlagFlagged}
	}
	if q.Search != "" {
		if q.Deep {
			crit.Text = []string{q.Search}
		} else {
			hdr := func(k string) imap.SearchCriteria {
				return imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: k, Value: q.Search}}}
			}
			crit.Or = [][2]imap.SearchCriteria{{hdr("From"), {Or: [][2]imap.SearchCriteria{{hdr("Subject"), hdr("To")}}}}}
		}
	}
	return crit
}

// ListMessages mengembalikan satu halaman envelope terbaru dengan kursor UID
func (s *Service) ListMessages(ctx context.Context, a Account, q ListQuery) (*ListPage, error) {
	q, err := q.normalized()
	if err != nil {
		return nil, err
	}
	page := &ListPage{Items: []Envelope{}}
	err = s.pool.With(ctx, a, func(c *imapclient.Client) error {
		sel, err := selectFolder(c, q.Folder)
		if err != nil {
			return err
		}
		page.UIDValidity = sel.UIDValidity
		key := fmt.Sprintf("%s|%s|%d|%d|%d|%s|%t|%t|%t", a.poolKey(), q.Folder, sel.UIDValidity, sel.UIDNext, sel.NumMessages, q.Search, q.Deep, q.UnreadOnly, q.StarredOnly)
		uids, ok := s.uids.Get(key)
		if !ok {
			data, err := c.UIDSearch(buildCriteria(q), nil).Wait()
			if err != nil {
				return fmt.Errorf("pencarian IMAP gagal: %w", err)
			}
			uids = data.AllUIDs()
			slices.SortFunc(uids, func(x, y imap.UID) int { return cmp.Compare(y, x) })
			s.uids.Put(key, uids, int64(len(uids))*4+64)
		}
		page.Total = len(uids)
		start := 0
		if q.Before > 0 {
			start = sort.Search(len(uids), func(i int) bool { return uids[i] < imap.UID(q.Before) })
		}
		end := min(start+q.Limit, len(uids))
		slice := uids[start:end]
		if len(slice) == 0 {
			return nil
		}
		if end < len(uids) {
			page.NextCursor = uint32(slice[len(slice)-1])
		}
		bufs, err := c.Fetch(imap.UIDSetNum(slice...), &imap.FetchOptions{
			UID: true, Flags: true, Envelope: true, InternalDate: true, RFC822Size: true,
			BodyStructure: &imap.FetchItemBodyStructure{Extended: true},
		}).Collect()
		if err != nil {
			return fmt.Errorf("FETCH daftar pesan gagal: %w", err)
		}
		byUID := make(map[imap.UID]*imapclient.FetchMessageBuffer, len(bufs))
		for _, b := range bufs {
			byUID[b.UID] = b
		}
		for _, uid := range slice {
			if b, ok := byUID[uid]; ok {
				page.Items = append(page.Items, toEnvelope(b))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return page, nil
}

// withRawBody menjalankan fn atas stream BODY.PEEK[] satu pesan dengan batas ukuran maksimum
func withRawBody(c *imapclient.Client, abort func(), set imap.UIDSet, maxBytes int64, fn func(r io.Reader) error) error {
	cmd := c.Fetch(set, &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{{Peek: true}}})
	fm := cmd.Next()
	if fm == nil {
		if err := cmd.Close(); err != nil {
			return fmt.Errorf("FETCH isi pesan gagal: %w", err)
		}
		return ErrNotFound
	}
	var ferr error
	handled := false
	for item := fm.Next(); item != nil; item = fm.Next() {
		bs, ok := item.(imapclient.FetchItemDataBodySection)
		if !ok || bs.Literal == nil || handled {
			continue
		}
		handled = true
		abortOversized := func() error {
			// Putus socket mentah lalu kuras sisa buffer lokal agar fetchLiteralReader menutup channel internal (cegah deadlock c.Close)
			if abort != nil {
				abort()
			}
			_, _ = io.Copy(io.Discard, bs.Literal)
			return fmt.Errorf("%w: pesan melebihi batas %d MB", ErrTooLarge, maxBytes>>20)
		}
		if maxBytes > 0 && bs.Literal.Size() > maxBytes {
			return abortOversized()
		}
		if maxBytes > 0 {
			lr := &io.LimitedReader{R: bs.Literal, N: maxBytes + 1}
			ferr = fn(lr)
			_, _ = io.Copy(io.Discard, lr) // kuras sisa literal hanya hingga batas aman
			if lr.N <= 0 {
				return abortOversized()
			}
		} else {
			ferr = fn(bs.Literal)
			_, _ = io.Copy(io.Discard, bs.Literal) // kuras sisa literal agar stream IMAP tetap sinkron
		}
	}
	if err := cmd.Close(); err != nil && ferr == nil {
		ferr = fmt.Errorf("FETCH isi pesan gagal: %w", err)
	}
	if ferr == nil && !handled {
		return ErrNotFound
	}
	return ferr
}

func assembleMessage(m *imapclient.FetchMessageBuffer, pm *parsedMessage) *Message {
	msg := &Message{
		Envelope: toEnvelope(m), Cc: []Address{}, Bcc: []Address{}, ReplyTo: []Address{}, References: pm.References,
		Text: pm.Text, TextTruncated: pm.TextTruncated, Attachments: pm.Attachments,
	}
	msg.HasAttachment = false
	for _, att := range pm.Attachments {
		if !att.Inline {
			msg.HasAttachment = true
			break
		}
	}
	if env := m.Envelope; env != nil {
		msg.Cc = fromIMAPAddrs(env.Cc)
		msg.Bcc = fromIMAPAddrs(env.Bcc)
		msg.ReplyTo = fromIMAPAddrs(env.ReplyTo)
		msg.MessageID = env.MessageID
		if len(env.InReplyTo) > 0 {
			msg.InReplyTo = env.InReplyTo[0]
		}
	}
	return msg
}

// GetMessage memuat satu pesan (cache isi terparse), opsional menandai terbaca, lalu mensanitasi HTML
func (s *Service) GetMessage(ctx context.Context, a Account, o GetOptions) (*Message, error) {
	folder, err := NormalizeFolder(o.Folder)
	if err != nil {
		return nil, err
	}
	if o.UID == 0 {
		return nil, invalidf("UID pesan tidak valid")
	}
	var meta *imapclient.FetchMessageBuffer
	var pm *parsedMessage
	err = s.pool.WithAbort(ctx, a, s.pool.opTimeout, func(c *imapclient.Client, abort func()) error {
		sel, err := selectFolder(c, folder)
		if err != nil {
			return err
		}
		set := imap.UIDSetNum(imap.UID(o.UID))
		bufs, err := c.Fetch(set, &imap.FetchOptions{UID: true, Flags: true, Envelope: true, InternalDate: true, RFC822Size: true}).Collect()
		if err != nil {
			return fmt.Errorf("FETCH metadata gagal: %w", err)
		}
		if len(bufs) == 0 {
			return ErrNotFound
		}
		meta = bufs[0]
		if meta.RFC822Size > maxMessageBytes {
			return fmt.Errorf("%w: pesan %d MB melebihi batas %d MB", ErrTooLarge, meta.RFC822Size>>20, maxMessageBytes>>20)
		}
		key := fmt.Sprintf("%s|m|%s|%d|%d", a.poolKey(), folder, sel.UIDValidity, o.UID)
		var ok bool
		if pm, ok = s.msgs.Get(key); !ok {
			if err := withRawBody(c, abort, set, maxMessageBytes, func(r io.Reader) error {
				var perr error
				pm, perr = parseMessage(r)
				return perr
			}); err != nil {
				return err
			}
			s.msgs.Put(key, pm, pm.cost())
		}
		if o.MarkSeen && !hasFlag(meta.Flags, imap.FlagSeen) {
			if err := c.Store(set, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagSeen}}, nil).Close(); err != nil {
				return fmt.Errorf("gagal menandai pesan terbaca: %w", err)
			}
			meta.Flags = append(meta.Flags, imap.FlagSeen)
			s.invalidateFolder(a, folder)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Sanitasi setelah koneksi kembali ke pool agar pool cepat tersedia
	msg := assembleMessage(meta, pm)
	msg.HTML, msg.RemoteBlocked = SanitizeHTML(SanitizeInput{
		HTML: pm.HTML, Inline: pm.Inline, Mode: o.Images,
		Proxy: func(raw string) string { return s.proxy.SignedPath(raw, time.Now()) },
	})
	return msg, nil
}

// invalidateFolder membuang cache daftar UID folder & hitungan folder setelah mutasi
func (s *Service) invalidateFolder(a Account, folder string) {
	s.uids.DeletePrefix(a.poolKey() + "|" + folder + "|")
	s.folders.DeletePrefix(a.poolKey() + "|folders")
}

// SetFlags menambah/menghapus flag (seen/flagged/answered) untuk banyak pesan sekaligus
func (s *Service) SetFlags(ctx context.Context, a Account, folder string, uids []uint32, add, remove []imap.Flag) error {
	folder, err := NormalizeFolder(folder)
	if err != nil {
		return err
	}
	set, err := uidSetOf(uids)
	if err != nil {
		return err
	}
	if len(add) == 0 && len(remove) == 0 {
		return invalidf("tidak ada flag yang diubah")
	}
	return s.pool.With(ctx, a, func(c *imapclient.Client) error {
		if _, err := selectFolder(c, folder); err != nil {
			return err
		}
		if len(add) > 0 {
			if err := c.Store(set, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: add}, nil).Close(); err != nil {
				return fmt.Errorf("gagal menambah flag: %w", err)
			}
		}
		if len(remove) > 0 {
			if err := c.Store(set, &imap.StoreFlags{Op: imap.StoreFlagsDel, Silent: true, Flags: remove}, nil).Close(); err != nil {
				return fmt.Errorf("gagal menghapus flag: %w", err)
			}
		}
		s.invalidateFolder(a, folder)
		return nil
	})
}

// expungeUIDs menghapus permanen; UID EXPUNGE (UIDPLUS) agar pesan \Deleted lain tidak ikut terhapus
func expungeUIDs(c *imapclient.Client, set imap.UIDSet) error {
	if err := c.Store(set, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
		return fmt.Errorf("gagal menandai \\Deleted: %w", err)
	}
	caps := c.Caps()
	if caps.Has(imap.CapUIDPlus) || caps.Has(imap.CapIMAP4rev2) {
		return c.UIDExpunge(set).Close()
	}
	return c.Expunge().Close()
}

// Move memindahkan pesan antar folder (MOVE, fallback COPY + expunge)
func (s *Service) Move(ctx context.Context, a Account, folder string, uids []uint32, target string) error {
	folder, err := NormalizeFolder(folder)
	if err != nil {
		return err
	}
	target, err = NormalizeFolder(target)
	if err != nil {
		return err
	}
	if folder == target {
		return invalidf("folder tujuan sama dengan folder asal")
	}
	set, err := uidSetOf(uids)
	if err != nil {
		return err
	}
	return s.pool.With(ctx, a, func(c *imapclient.Client) error {
		if _, err := selectFolder(c, folder); err != nil {
			return err
		}
		caps := c.Caps()
		if caps.Has(imap.CapMove) || caps.Has(imap.CapIMAP4rev2) {
			if _, err := c.Move(set, target).Wait(); err != nil {
				if isConnBroken(err) {
					return err
				}
				return fmt.Errorf("%w: gagal memindahkan ke folder %q: %v", ErrNotFound, target, err)
			}
		} else {
			if _, err := c.Copy(set, target).Wait(); err != nil {
				if isConnBroken(err) {
					return err
				}
				return fmt.Errorf("%w: gagal memindahkan ke folder %q: %v", ErrNotFound, target, err)
			}
			if err := expungeUIDs(c, set); err != nil {
				return err
			}
		}
		s.invalidateFolder(a, folder)
		s.invalidateFolder(a, target)
		return nil
	})
}

// Delete memindahkan ke Trash, atau menghapus permanen bila permanent / sudah berada di Trash
func (s *Service) Delete(ctx context.Context, a Account, folder string, uids []uint32, permanent bool) error {
	folder, err := NormalizeFolder(folder)
	if err != nil {
		return err
	}
	set, err := uidSetOf(uids)
	if err != nil {
		return err
	}
	if !permanent {
		trash, err := s.roleFolder(ctx, a, RoleTrash)
		if err != nil {
			return err
		}
		if trash == "" {
			return fmt.Errorf("%w: folder Trash tidak ditemukan, gunakan hapus permanen", ErrNotFound)
		}
		if trash != folder {
			return s.Move(ctx, a, folder, uids, trash)
		}
	}
	return s.pool.With(ctx, a, func(c *imapclient.Client) error {
		if _, err := selectFolder(c, folder); err != nil {
			return err
		}
		if err := expungeUIDs(c, set); err != nil {
			return fmt.Errorf("hapus permanen gagal: %w", err)
		}
		s.invalidateFolder(a, folder)
		return nil
	})
}

// StreamAttachment mengalirkan satu lampiran (didekode) ke write tanpa menyimpan seluruhnya di memori
func (s *Service) StreamAttachment(ctx context.Context, a Account, folder string, uid uint32, partID string, write func(filename, contentType string, body io.Reader) error) error {
	folder, err := NormalizeFolder(folder)
	if err != nil {
		return err
	}
	idx, err := strconv.Atoi(partID)
	if err != nil || idx < 0 || idx >= maxParts || uid == 0 {
		return invalidf("ID lampiran tidak valid")
	}
	return s.pool.WithAbort(ctx, a, 10*time.Minute, func(c *imapclient.Client, abort func()) error {
		if _, err := selectFolder(c, folder); err != nil {
			return err
		}
		return withRawBody(c, abort, imap.UIDSetNum(imap.UID(uid)), maxMessageBytes, func(r io.Reader) error {
			return findPart(r, idx, func(h gomail.PartHeader, body io.Reader) error {
				name, ct := partMeta(h, idx)
				return write(name, ct, body)
			})
		})
	})
}

// appendRaw menyimpan raw email ke folder; UID dikembalikan bila server mendukung UIDPLUS
func appendRaw(c *imapclient.Client, folder string, raw []byte, flags []imap.Flag) (uint32, error) {
	cmd := c.Append(folder, int64(len(raw)), &imap.AppendOptions{Flags: flags, Time: time.Now()})
	if _, err := cmd.Write(raw); err != nil {
		_ = cmd.Close()
		return 0, fmt.Errorf("APPEND ke %q gagal: %w", folder, err)
	}
	if err := cmd.Close(); err != nil {
		return 0, fmt.Errorf("APPEND ke %q gagal: %w", folder, err)
	}
	data, err := cmd.Wait()
	if err != nil {
		return 0, fmt.Errorf("APPEND ke %q ditolak: %w", folder, err)
	}
	return uint32(data.UID), nil
}
