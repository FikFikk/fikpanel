package mail

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// prepareOutgoing memaksa From = akun (anti-spoofing) dan menggabungkan lampiran pesan yang diteruskan
func (s *Service) prepareOutgoing(ctx context.Context, a Account, req *SendRequest) error {
	req.Out.From = Address{Name: a.DisplayName, Email: a.Email}
	if req.Forward == nil {
		return nil
	}
	budget := MaxOutgoingBytes - attachmentsSize(req.Out.Attachments)
	if budget <= 0 {
		return fmt.Errorf("%w: total lampiran melebihi 25 MB", ErrTooLarge)
	}
	folder, err := NormalizeFolder(req.Forward.Folder)
	if err != nil {
		return err
	}
	if req.Forward.UID == 0 {
		return invalidf("UID pesan yang diteruskan tidak valid")
	}
	var atts []OutgoingAttachment
	err = s.pool.WithAbort(ctx, a, 2*time.Minute, func(c *imapclient.Client, abort func()) error {
		if _, err := selectFolder(c, folder); err != nil {
			return err
		}
		return withRawBody(c, abort, imap.UIDSetNum(imap.UID(req.Forward.UID)), maxMessageBytes, func(r io.Reader) error {
			var cerr error
			atts, cerr = collectAttachments(r, budget)
			return cerr
		})
	})
	if err != nil {
		return err
	}
	req.Out.Attachments = append(req.Out.Attachments, atts...)
	return nil
}

// appendToRole menyimpan raw email ke folder dengan role tertentu (Sent/Drafts)
func (s *Service) appendToRole(ctx context.Context, a Account, role FolderRole, raw []byte, flags []imap.Flag) (uint32, error) {
	folder, err := s.roleFolder(ctx, a, role)
	if err != nil {
		return 0, err
	}
	if folder == "" {
		return 0, fmt.Errorf("%w: folder %s tidak ditemukan", ErrNotFound, role)
	}
	var uid uint32
	err = s.pool.With(ctx, a, func(c *imapclient.Client) error {
		var aerr error
		uid, aerr = appendRaw(c, folder, raw, flags)
		if aerr == nil {
			s.invalidateFolder(a, folder)
		}
		return aerr
	})
	return uid, err
}

// Send mengirim email via SMTP lalu menjalankan langkah lanjutan best-effort
func (s *Service) Send(ctx context.Context, a Account, req SendRequest) (*SendResult, error) {
	if !s.allowSend(a.ID) {
		return nil, ErrRateLimited
	}
	if err := s.prepareOutgoing(ctx, a, &req); err != nil {
		return nil, err
	}
	raw, msgID, err := BuildMessage(req.Out, time.Now(), s.opts.Hostname)
	if err != nil {
		return nil, err
	}
	if err := sendSMTP(ctx, s.dialer, s.opts.Hostname, a, a.Email, recipientEmails(req.Out), raw); err != nil {
		return nil, err
	}

	res := &SendResult{MessageID: msgID, Warnings: []string{}}
	// Email SUDAH terkirim: langkah lanjutan tetap jalan walau klien memutus koneksi
	post, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if req.SaveSent {
		if _, err := s.appendToRole(post, a, RoleSent, withBccHeader(raw, req.Out.Bcc), []imap.Flag{imap.FlagSeen}); err != nil {
			res.Warnings = append(res.Warnings, "Terkirim, tetapi salinan gagal disimpan ke Sent: "+err.Error())
		}
	}
	if req.Reply != nil {
		if err := s.SetFlags(post, a, req.Reply.Folder, []uint32{req.Reply.UID}, []imap.Flag{imap.FlagAnswered}, nil); err != nil {
			res.Warnings = append(res.Warnings, "Terkirim, tetapi pesan asal gagal ditandai dibalas")
		}
	}
	if req.DraftUID > 0 {
		if drafts, err := s.roleFolder(post, a, RoleDrafts); err == nil && drafts != "" {
			if err := s.Delete(post, a, drafts, []uint32{req.DraftUID}, true); err != nil {
				res.Warnings = append(res.Warnings, "Terkirim, tetapi draf lama gagal dihapus")
			}
		}
	}
	return res, nil
}

// SaveDraft menyimpan draf ke folder Drafts dan menghapus versi sebelumnya bila DraftUID diisi
func (s *Service) SaveDraft(ctx context.Context, a Account, req SendRequest) (uint32, error) {
	if err := s.prepareOutgoing(ctx, a, &req); err != nil {
		return 0, err
	}
	raw, _, err := buildMessage(req.Out, time.Now(), s.opts.Hostname, true)
	if err != nil {
		return 0, err
	}
	uid, err := s.appendToRole(ctx, a, RoleDrafts, withBccHeader(raw, req.Out.Bcc), []imap.Flag{imap.FlagDraft, imap.FlagSeen})
	if err != nil {
		return 0, err
	}
	if req.DraftUID > 0 && req.DraftUID != uid {
		drafts, err := s.roleFolder(ctx, a, RoleDrafts)
		if err == nil && drafts != "" {
			if err := s.Delete(ctx, a, drafts, []uint32{req.DraftUID}, true); err != nil {
				return uid, fmt.Errorf("draf baru tersimpan, tetapi draf lama gagal dihapus: %w", err)
			}
		}
	}
	return uid, nil
}
