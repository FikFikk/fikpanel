package mail

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func sampleOutgoing() Outgoing {
	return Outgoing{
		From:    Address{"Alice", "alice@example.test"},
		To:      []Address{{"Bob", "bob@example.test"}},
		Cc:      []Address{{"", "carol@example.test"}},
		Bcc:     []Address{{"", "secret@example.test"}},
		Subject: "Laporan Mei ✓",
		Text:    "Halo Bob\nLihat https://example.test/a?b=1&c=2",
		Attachments: []OutgoingAttachment{
			{Filename: "data.csv", ContentType: "text/csv", Data: []byte("a,b\n1,2\n")},
		},
	}
}

func TestBuildMessageRoundTrip(t *testing.T) {
	raw, id, err := BuildMessage(sampleOutgoing(), time.Unix(1_700_000_000, 0), "panel.test")
	if err != nil || id == "" {
		t.Fatalf("build gagal: %v id=%q", err, id)
	}
	if bytes.Contains(raw, []byte("secret@example.test")) {
		t.Fatal("Bcc tidak boleh muncul di email kiriman")
	}
	pm, err := parseMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pm.Text, "Halo Bob") {
		t.Fatalf("teks hilang: %q", pm.Text)
	}
	if !strings.Contains(pm.HTML, `<a href="https://example.test/a?b=1&amp;c=2">`) {
		t.Fatalf("linkify HTML salah: %s", pm.HTML)
	}
	if len(pm.Attachments) != 1 || pm.Attachments[0].Filename != "data.csv" || pm.Attachments[0].Size != 8 {
		t.Fatalf("lampiran salah: %+v", pm.Attachments)
	}
}

func TestBuildMessageRejectsInjectionAndLimits(t *testing.T) {
	o := sampleOutgoing()
	o.Subject = "Hai\r\nBcc: x@evil.test"
	if _, _, err := BuildMessage(o, time.Now(), "panel.test"); !errors.Is(err, ErrInvalid) {
		t.Fatal("injeksi subjek harus ditolak")
	}
	o = sampleOutgoing()
	o.To = make([]Address, maxRecipients+1)
	for i := range o.To {
		o.To[i] = Address{Email: "x@example.test"}
	}
	if _, _, err := BuildMessage(o, time.Now(), "panel.test"); !errors.Is(err, ErrInvalid) {
		t.Fatal("penerima melebihi batas harus ditolak")
	}
	o = sampleOutgoing()
	o.To, o.Cc, o.Bcc = nil, nil, nil
	if _, _, err := BuildMessage(o, time.Now(), "panel.test"); !errors.Is(err, ErrInvalid) {
		t.Fatal("tanpa penerima harus ditolak")
	}
	if _, _, err := buildMessage(o, time.Now(), "panel.test", true); err != nil {
		t.Fatalf("draf boleh tanpa penerima: %v", err)
	}
}

func TestTextToHTMLEscapes(t *testing.T) {
	out := textToHTML("<script>alert(1)</script>\nbaris2")
	if strings.Contains(out, "<script>") || !strings.Contains(out, "<br>") {
		t.Fatalf("textToHTML tidak aman: %s", out)
	}
}

func TestWithBccHeader(t *testing.T) {
	out := withBccHeader([]byte("Subject: x\r\n\r\nbody"), []Address{{"", "a@example.test"}, {"", "b@example.test"}})
	if !bytes.HasPrefix(out, []byte("Bcc: <a@example.test>,\r\n <b@example.test>\r\n")) {
		t.Fatalf("header Bcc salah: %q", out)
	}
}
