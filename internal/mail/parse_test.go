package mail

import (
	"io"
	"strings"
	"testing"

	gomail "github.com/emersion/go-message/mail"
)

// crlf mengubah fixture berakhiran LF menjadi CRLF sesuai RFC 5322
func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

const fixtureAlternative = `From: Bob <bob@example.test>
To: alice@example.test
Subject: Halo
MIME-Version: 1.0
Content-Type: multipart/alternative; boundary="b1"

--b1
Content-Type: text/plain; charset=utf-8

Halo Alice
--b1
Content-Type: text/html; charset=utf-8

<p>Halo <b>Alice</b></p>
--b1--
`

const fixtureMixed = `From: bob@example.test
To: alice@example.test
Subject: Lampiran
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary="m1"

--m1
Content-Type: text/plain; charset=utf-8

Lihat lampiran
--m1
Content-Type: text/plain; name="hello.txt"
Content-Disposition: attachment; filename="../../etc/hello.txt"
Content-Transfer-Encoding: base64

aGVsbG8=
--m1--
`

const fixtureRelated = `From: bob@example.test
To: alice@example.test
Subject: Logo
MIME-Version: 1.0
Content-Type: multipart/related; boundary="r1"

--r1
Content-Type: text/html; charset=utf-8

<img src="cid:logo@x">
--r1
Content-Type: image/png
Content-ID: <logo@x>
Content-Transfer-Encoding: base64

iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==
--r1--
`

const fixtureLatin1 = `From: bob@example.test
To: alice@example.test
Subject: Kafe
MIME-Version: 1.0
Content-Type: text/plain; charset=iso-8859-1
Content-Transfer-Encoding: quoted-printable

Caf=E9
`

func TestParseAlternative(t *testing.T) {
	pm, err := parseMessage(strings.NewReader(crlf(fixtureAlternative)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(pm.Text) != "Halo Alice" || !strings.Contains(pm.HTML, "<b>Alice</b>") || len(pm.Attachments) != 0 {
		t.Fatalf("hasil parse salah: %+v", pm)
	}
}

func TestParseAttachmentAndFindPart(t *testing.T) {
	pm, err := parseMessage(strings.NewReader(crlf(fixtureMixed)))
	if err != nil {
		t.Fatal(err)
	}
	if len(pm.Attachments) != 1 {
		t.Fatalf("harus 1 lampiran: %+v", pm.Attachments)
	}
	a := pm.Attachments[0]
	if a.Filename != "hello.txt" || a.Size != 5 || a.PartID != "1" || a.Inline {
		t.Fatalf("metadata lampiran salah (nama harus tanpa traversal): %+v", a)
	}
	var body string
	err = findPart(strings.NewReader(crlf(fixtureMixed)), 1, func(h gomail.PartHeader, r io.Reader) error {
		b, err := io.ReadAll(r)
		body = string(b)
		return err
	})
	if err != nil || body != "hello" {
		t.Fatalf("findPart salah: %q %v", body, err)
	}
	if err := findPart(strings.NewReader(crlf(fixtureMixed)), 9, func(gomail.PartHeader, io.Reader) error { return nil }); err != ErrNotFound {
		t.Fatalf("part tidak ada harus ErrNotFound, dapat %v", err)
	}
}

func TestParseInlineCID(t *testing.T) {
	pm, err := parseMessage(strings.NewReader(crlf(fixtureRelated)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pm.Inline["logo@x"], "data:image/png;base64,") {
		t.Fatalf("cid harus menjadi data URI: %v", pm.Inline)
	}
	if len(pm.Attachments) != 1 || !pm.Attachments[0].Inline {
		t.Fatalf("gambar inline harus tercatat sebagai lampiran inline: %+v", pm.Attachments)
	}
}

func TestParseLegacyCharset(t *testing.T) {
	pm, err := parseMessage(strings.NewReader(crlf(fixtureLatin1)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(pm.Text) != "Café" {
		t.Fatalf("decode ISO-8859-1 gagal: %q", pm.Text)
	}
}

func TestCollectAttachmentsForForward(t *testing.T) {
	atts, err := collectAttachments(strings.NewReader(crlf(fixtureMixed)), 1<<20)
	if err != nil || len(atts) != 1 || string(atts[0].Data) != "hello" || atts[0].Filename != "hello.txt" {
		t.Fatalf("collectAttachments salah: %+v %v", atts, err)
	}
	if _, err := collectAttachments(strings.NewReader(crlf(fixtureMixed)), 2); err == nil {
		t.Fatal("melebihi budget harus error")
	}
}
