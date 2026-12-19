package mail

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // registrasi decoder charset non-UTF-8 (ISO-8859-x, Windows-125x, GBK, dll.)
	gomail "github.com/emersion/go-message/mail"
)

// Batas parsing agar satu email raksasa tidak menghabiskan memori panel
const (
	maxMessageBytes     = 50 << 20
	maxTextBytes        = 1 << 20
	maxHTMLBytes        = 2 << 20
	maxInlineImageBytes = 1 << 20
	maxInlineTotalBytes = 5 << 20
	maxParts            = 1000
	maxReferences       = 20
)

var contentTypeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]*/[a-z0-9][a-z0-9.+-]*$`)

// parsedMessage adalah hasil parse yang di-cache (belum disanitasi, tidak bergantung mode gambar)
type parsedMessage struct {
	Text          string
	TextTruncated bool
	HTML          string
	Inline        map[string]string // Content-ID huruf kecil tanpa <> → data URI
	Attachments   []Attachment
	References    []string
}

// cost memperkirakan pemakaian memori untuk anggaran LRU
func (pm *parsedMessage) cost() int64 {
	n := int64(len(pm.Text)+len(pm.HTML)) + 1024
	for _, v := range pm.Inline {
		n += int64(len(v))
	}
	return n + int64(len(pm.Attachments))*128
}

// IsInlineSafeImage memeriksa apakah tipe gambar aman ditampilkan langsung (raster, bukan SVG)
func IsInlineSafeImage(ct string) bool {
	switch strings.ToLower(ct) {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// safeContentType menormalkan tipe MIME; nilai aneh jatuh ke application/octet-stream
func safeContentType(ct string) string {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if !contentTypeRe.MatchString(ct) {
		return "application/octet-stream"
	}
	return ct
}

// safeFilename membuang path traversal & karakter kontrol dari nama lampiran
func safeFilename(name string, idx int) string {
	name = filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == "/" || name == ".." {
		return "lampiran-" + strconv.Itoa(idx)
	}
	if r := []rune(name); len(r) > 200 {
		name = string(r[:200])
	}
	return name
}

// readCapped membaca maksimal max byte sebagai UTF-8 valid dan menguras sisanya
func readCapped(r io.Reader, max int) (string, bool, error) {
	b, err := io.ReadAll(io.LimitReader(r, int64(max)+1))
	if err != nil {
		return "", false, fmt.Errorf("gagal membaca isi pesan: %w", err)
	}
	truncated := len(b) > max
	if truncated {
		b = b[:max]
		if _, err := io.Copy(io.Discard, r); err != nil {
			return "", true, fmt.Errorf("gagal menguras isi pesan: %w", err)
		}
	}
	return strings.ToValidUTF8(string(b), "\uFFFD"), truncated, nil
}

// openReader membuka reader MIME; charset header asing tidak menggagalkan parse
func openReader(r io.Reader) (*gomail.Reader, error) {
	mr, err := gomail.CreateReader(r)
	if err != nil && (mr == nil || !message.IsUnknownCharset(err)) {
		return nil, fmt.Errorf("gagal mengurai header email: %w", err)
	}
	return mr, nil
}

// partVisitor dipanggil per leaf part secara berurutan; idx stabil antara parse, unduh, dan forward
type partVisitor func(idx int, h gomail.PartHeader, body io.Reader) (stop bool, err error)

// walkParts menelusuri seluruh leaf part MIME secara streaming
func walkParts(mr *gomail.Reader, fn partVisitor) error {
	for idx := 0; ; idx++ {
		if idx >= maxParts {
			return fmt.Errorf("%w: jumlah part MIME melebihi %d", ErrTooLarge, maxParts)
		}
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			// Charset/encoding asing pada satu part tidak boleh menggagalkan seluruh email
			if !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
				return fmt.Errorf("gagal membaca part MIME: %w", err)
			}
			if p == nil {
				continue
			}
		}
		stop, err := fn(idx, p.Header, p.Body)
		if err != nil || stop {
			return err
		}
	}
}

// parseMessage mengurai email secara streaming: teks & HTML dibatasi, lampiran hanya dihitung ukurannya
func parseMessage(r io.Reader) (*parsedMessage, error) {
	mr, err := openReader(r)
	if err != nil {
		return nil, err
	}
	defer mr.Close()

	pm := &parsedMessage{Inline: map[string]string{}, Attachments: []Attachment{}, References: []string{}}
	if refs, err := mr.Header.MsgIDList("References"); err == nil {
		if len(refs) > maxReferences {
			refs = refs[len(refs)-maxReferences:]
		}
		pm.References = refs
	}

	inlineTotal := 0
	err = walkParts(mr, func(idx int, h gomail.PartHeader, body io.Reader) (bool, error) {
		return false, pm.consume(idx, h, body, &inlineTotal)
	})
	if err != nil {
		return nil, err
	}
	return pm, nil
}

// consume mengklasifikasikan satu part: badan teks, badan HTML, gambar cid, atau lampiran
func (pm *parsedMessage) consume(idx int, h gomail.PartHeader, body io.Reader, inlineTotal *int) error {
	partID := strconv.Itoa(idx)
	switch ph := h.(type) {
	case *gomail.InlineHeader:
		rawCT, params, _ := ph.ContentType()
		ct := safeContentType(rawCT)
		cid := strings.ToLower(strings.Trim(ph.Get("Content-Id"), "<> \t"))
		switch {
		case ct == "text/plain" && pm.Text == "":
			s, truncated, err := readCapped(body, maxTextBytes)
			pm.Text, pm.TextTruncated = s, truncated
			return err
		case ct == "text/html" && pm.HTML == "":
			s, _, err := readCapped(body, maxHTMLBytes)
			pm.HTML = s
			return err
		case cid != "" && IsInlineSafeImage(ct):
			return pm.consumeInlineImage(partID, idx, params["name"], ct, cid, body, inlineTotal)
		default:
			n, err := io.Copy(io.Discard, body)
			pm.Attachments = append(pm.Attachments, Attachment{PartID: partID, Filename: safeFilename(params["name"], idx), ContentType: ct, Size: n})
			return err
		}
	case *gomail.AttachmentHeader:
		name, _ := ph.Filename()
		rawCT, _, _ := ph.ContentType()
		ct := safeContentType(rawCT)
		disp, _, _ := ph.ContentDisposition()
		cid := strings.ToLower(strings.Trim(ph.Get("Content-Id"), "<> \t"))
		// go-message/mail mengklasifikasikan bagian non-teks tanpa Content-Disposition sebagai AttachmentHeader
		if disp != "attachment" && cid != "" && IsInlineSafeImage(ct) {
			return pm.consumeInlineImage(partID, idx, name, ct, cid, body, inlineTotal)
		}
		n, err := io.Copy(io.Discard, body)
		pm.Attachments = append(pm.Attachments, Attachment{PartID: partID, Filename: safeFilename(name, idx), ContentType: ct, Size: n})
		return err
	}
	_, err := io.Copy(io.Discard, body)
	return err
}

// consumeInlineImage menyandikan gambar inline cid menjadi data URI selama masih dalam batas anggaran
func (pm *parsedMessage) consumeInlineImage(partID string, idx int, name, ct, cid string, body io.Reader, inlineTotal *int) error {
	data, err := io.ReadAll(io.LimitReader(body, maxInlineImageBytes+1))
	if err != nil {
		return fmt.Errorf("gagal membaca gambar inline: %w", err)
	}
	size := int64(len(data))
	if len(data) <= maxInlineImageBytes && *inlineTotal+len(data) <= maxInlineTotalBytes {
		pm.Inline[cid] = "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(data)
		*inlineTotal += len(data)
	} else {
		n, err := io.Copy(io.Discard, body)
		if err != nil {
			return fmt.Errorf("gagal menguras gambar inline: %w", err)
		}
		size += n
	}
	pm.Attachments = append(pm.Attachments, Attachment{PartID: partID, Filename: safeFilename(name, idx), ContentType: ct, Size: size, Inline: true})
	return nil
}

// partMeta mengembalikan nama file & tipe konten aman untuk header unduhan
func partMeta(h gomail.PartHeader, idx int) (string, string) {
	switch ph := h.(type) {
	case *gomail.AttachmentHeader:
		name, _ := ph.Filename()
		ct, _, _ := ph.ContentType()
		return safeFilename(name, idx), safeContentType(ct)
	case *gomail.InlineHeader:
		ct, params, _ := ph.ContentType()
		return safeFilename(params["name"], idx), safeContentType(ct)
	}
	return safeFilename("", idx), "application/octet-stream"
}

// findPart mengalirkan isi part ke-want (sudah didekode transfer-encoding) ke fn
func findPart(r io.Reader, want int, fn func(h gomail.PartHeader, body io.Reader) error) error {
	mr, err := openReader(r)
	if err != nil {
		return err
	}
	defer mr.Close()
	found := false
	err = walkParts(mr, func(idx int, h gomail.PartHeader, body io.Reader) (bool, error) {
		if idx != want {
			return false, nil
		}
		found = true
		return true, fn(h, body)
	})
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	return nil
}

// collectAttachments membaca semua lampiran (selain badan teks/HTML pertama) untuk diteruskan (forward)
func collectAttachments(r io.Reader, budget int) ([]OutgoingAttachment, error) {
	mr, err := openReader(r)
	if err != nil {
		return nil, err
	}
	defer mr.Close()
	out := []OutgoingAttachment{}
	total := 0
	seenText, seenHTML := false, false
	err = walkParts(mr, func(idx int, h gomail.PartHeader, body io.Reader) (bool, error) {
		name, ct := partMeta(h, idx)
		if _, inline := h.(*gomail.InlineHeader); inline {
			if ct == "text/plain" && !seenText {
				seenText = true
				return false, nil
			}
			if ct == "text/html" && !seenHTML {
				seenHTML = true
				return false, nil
			}
		}
		data, err := io.ReadAll(io.LimitReader(body, int64(budget-total)+1))
		if err != nil {
			return true, fmt.Errorf("gagal membaca lampiran asli: %w", err)
		}
		total += len(data)
		if total > budget {
			return true, fmt.Errorf("%w: total lampiran asli melebihi %d MB", ErrTooLarge, budget>>20)
		}
		out = append(out, OutgoingAttachment{Filename: name, ContentType: ct, Data: data})
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
