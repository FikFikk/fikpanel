package mail

import (
	"bytes"
	"fmt"
	"html"
	"io"
	netmail "net/mail"
	"regexp"
	"strings"
	"time"

	gomail "github.com/emersion/go-message/mail"
)

const (
	MaxOutgoingBytes = 25 << 20
	maxRecipients    = 50
	maxAttachments   = 20
	maxSubjectLen    = 998
	maxBodyBytes     = 2 << 20
)

// linkRe bekerja pada teks yang SUDAH di-escape (& menjadi &amp;)
var linkRe = regexp.MustCompile(`https?://[^\s<>&"']+(?:&amp;[^\s<>&"']+)*`)

// BuildMessage menyusun email RFC 5322 multipart/alternative (+lampiran); Bcc tidak pernah ditulis ke header
func BuildMessage(out Outgoing, now time.Time, hostname string) ([]byte, string, error) {
	return buildMessage(out, now, hostname, false)
}

func buildMessage(out Outgoing, now time.Time, hostname string, draft bool) ([]byte, string, error) {
	if err := validateOutgoing(out, draft); err != nil {
		return nil, "", err
	}
	var h gomail.Header
	h.SetDate(now)
	h.SetAddressList("From", toMailAddrs([]Address{out.From}))
	if len(out.To) > 0 {
		h.SetAddressList("To", toMailAddrs(out.To))
	}
	if len(out.Cc) > 0 {
		h.SetAddressList("Cc", toMailAddrs(out.Cc))
	}
	h.SetSubject(out.Subject)
	if err := h.GenerateMessageIDWithHostname(hostname); err != nil {
		return nil, "", fmt.Errorf("gagal membuat Message-ID: %w", err)
	}
	if out.InReplyTo != "" {
		h.SetMsgIDList("In-Reply-To", []string{out.InReplyTo})
	}
	if len(out.References) > 0 {
		h.SetMsgIDList("References", out.References)
	}
	msgID, _ := h.MessageID()

	var buf bytes.Buffer
	if len(out.Attachments) == 0 {
		iw, err := gomail.CreateInlineWriter(&buf, h)
		if err != nil {
			return nil, "", fmt.Errorf("gagal menyusun email: %w", err)
		}
		if err := writeBodies(iw, out.Text); err != nil {
			return nil, "", err
		}
		if err := iw.Close(); err != nil {
			return nil, "", fmt.Errorf("gagal menutup email: %w", err)
		}
		return buf.Bytes(), msgID, nil
	}

	mw, err := gomail.CreateWriter(&buf, h)
	if err != nil {
		return nil, "", fmt.Errorf("gagal menyusun email: %w", err)
	}
	iw, err := mw.CreateInline()
	if err != nil {
		return nil, "", fmt.Errorf("gagal membuat bagian isi: %w", err)
	}
	if err := writeBodies(iw, out.Text); err != nil {
		return nil, "", err
	}
	if err := iw.Close(); err != nil {
		return nil, "", fmt.Errorf("gagal menutup bagian isi: %w", err)
	}
	for i, att := range out.Attachments {
		var ah gomail.AttachmentHeader
		ah.SetContentType(safeContentType(att.ContentType), nil)
		ah.SetFilename(safeFilename(att.Filename, i))
		ah.Set("Content-Transfer-Encoding", "base64")
		w, err := mw.CreateAttachment(ah)
		if err != nil {
			return nil, "", fmt.Errorf("gagal membuat lampiran: %w", err)
		}
		if _, err := w.Write(att.Data); err != nil {
			_ = w.Close()
			return nil, "", fmt.Errorf("gagal menulis lampiran: %w", err)
		}
		if err := w.Close(); err != nil {
			return nil, "", fmt.Errorf("gagal menutup lampiran: %w", err)
		}
	}
	if err := mw.Close(); err != nil {
		return nil, "", fmt.Errorf("gagal menutup email: %w", err)
	}
	return buf.Bytes(), msgID, nil
}

// writeBodies menulis bagian text/plain dan text/html (hasil konversi aman) dengan quoted-printable
func writeBodies(iw *gomail.InlineWriter, text string) error {
	parts := []struct{ ct, body string }{
		{"text/plain", normalizeNewlines(text)},
		{"text/html", textToHTML(text)},
	}
	for _, p := range parts {
		var ih gomail.InlineHeader
		ih.SetContentType(p.ct, map[string]string{"charset": "utf-8"})
		ih.Set("Content-Transfer-Encoding", "quoted-printable")
		w, err := iw.CreatePart(ih)
		if err != nil {
			return fmt.Errorf("gagal membuat bagian %s: %w", p.ct, err)
		}
		if _, err := io.WriteString(w, p.body); err != nil {
			_ = w.Close()
			return fmt.Errorf("gagal menulis bagian %s: %w", p.ct, err)
		}
		if err := w.Close(); err != nil {
			return fmt.Errorf("gagal menutup bagian %s: %w", p.ct, err)
		}
	}
	return nil
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// textToHTML mengubah teks polos menjadi HTML aman: escape → linkify → <br>
func textToHTML(text string) string {
	esc := html.EscapeString(normalizeNewlines(text))
	esc = linkRe.ReplaceAllStringFunc(esc, func(u string) string {
		return `<a href="` + u + `">` + u + `</a>`
	})
	return `<div style="font-family:Arial,Helvetica,sans-serif;font-size:14px;line-height:1.5">` +
		strings.ReplaceAll(esc, "\r\n", "<br>\r\n") + `</div>`
}

func toMailAddrs(list []Address) []*gomail.Address {
	out := make([]*gomail.Address, 0, len(list))
	for _, a := range list {
		out = append(out, &gomail.Address{Name: a.Name, Address: a.Email})
	}
	return out
}

func attachmentsSize(atts []OutgoingAttachment) int {
	n := 0
	for _, a := range atts {
		n += len(a.Data)
	}
	return n
}

// recipientEmails mengembalikan daftar RCPT unik (To+Cc+Bcc) untuk SMTP
func recipientEmails(out Outgoing) []string {
	seen := map[string]bool{}
	var list []string
	for _, group := range [][]Address{out.To, out.Cc, out.Bcc} {
		for _, a := range group {
			k := strings.ToLower(a.Email)
			if !seen[k] {
				seen[k] = true
				list = append(list, a.Email)
			}
		}
	}
	return list
}

// withBccHeader menambahkan header Bcc (ter-fold per alamat) khusus untuk salinan Sent/Drafts
func withBccHeader(raw []byte, bcc []Address) []byte {
	if len(bcc) == 0 {
		return raw
	}
	parts := make([]string, 0, len(bcc))
	for _, a := range bcc {
		parts = append(parts, (&netmail.Address{Name: a.Name, Address: a.Email}).String())
	}
	hdr := "Bcc: " + strings.Join(parts, ",\r\n ") + "\r\n"
	return append([]byte(hdr), raw...)
}

// validateOutgoing menolak header injection, alamat rusak, dan pelanggaran batas ukuran
func validateOutgoing(out Outgoing, draft bool) error {
	all := make([]Address, 0, len(out.To)+len(out.Cc)+len(out.Bcc)+1)
	all = append(append(append(all, out.To...), out.Cc...), out.Bcc...)
	if (!draft && len(all) == 0) || len(all) > maxRecipients {
		return invalidf("jumlah penerima harus 1-%d", maxRecipients)
	}
	for _, a := range append(all, out.From) {
		if hasControl(a.Name) || hasControl(a.Email) || len(a.Name) > 128 {
			return invalidf("alamat %q mengandung karakter terlarang", a.Email)
		}
		if _, err := netmail.ParseAddress(a.Email); err != nil || strings.ContainsAny(a.Email, "<> ") {
			return invalidf("alamat %q tidak valid", a.Email)
		}
	}
	if hasControl(out.Subject) || len(out.Subject) > maxSubjectLen {
		return invalidf("subjek tidak valid")
	}
	if len(out.Text) > maxBodyBytes {
		return fmt.Errorf("%w: isi pesan melebihi 2 MB", ErrTooLarge)
	}
	if len(out.Attachments) > maxAttachments {
		return invalidf("maksimal %d lampiran", maxAttachments)
	}
	if attachmentsSize(out.Attachments) > MaxOutgoingBytes {
		return fmt.Errorf("%w: total lampiran melebihi 25 MB", ErrTooLarge)
	}
	for _, id := range append([]string{out.InReplyTo}, out.References...) {
		if hasControl(id) || strings.ContainsAny(id, "<> \t") || len(id) > 998 {
			return invalidf("Message-ID referensi tidak valid")
		}
	}
	return nil
}
