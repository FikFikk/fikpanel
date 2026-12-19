package mail

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

// startFakeSMTP menjalankan server SMTP minimal di loopback dan mengirim setiap DATA ke channel
func startFakeSMTP(t *testing.T) (Endpoint, <-chan []byte) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	got := make(chan []byte, 8)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFakeSMTP(conn, got)
		}
	}()
	return Endpoint{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Security: SecurityNone}, got
}

func serveFakeSMTP(conn net.Conn, got chan<- []byte) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	fmt.Fprint(conn, "220 fake ESMTP\r\n")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			fmt.Fprint(conn, "250-fake\r\n250 8BITMIME\r\n")
		case cmd == "DATA":
			fmt.Fprint(conn, "354 lanjut\r\n")
			var buf bytes.Buffer
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				buf.WriteString(strings.TrimPrefix(l, "."))
			}
			got <- buf.Bytes()
			fmt.Fprint(conn, "250 queued\r\n")
		case cmd == "QUIT":
			fmt.Fprint(conn, "221 bye\r\n")
			return
		default:
			fmt.Fprint(conn, "250 ok\r\n")
		}
	}
}

// newTestService membuat Service tanpa guard IP (loopback diizinkan) untuk pengujian
func newTestService(t *testing.T) *Service {
	t.Helper()
	svc, err := NewService(Options{HTTPClient: &http.Client{Timeout: 5 * time.Second}, Hostname: "panel.test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	return svc
}

type testEnv struct {
	svc     *Service
	user    *imapmemserver.User
	acct    Account
	smtpGot <-chan []byte
}

// newTestEnv menjalankan IMAP in-memory nyata (go-imap imapmemserver) + SMTP palsu di loopback
func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	mem := imapmemserver.New()
	user := imapmemserver.NewUser("alice", "secret")
	_ = user.Create("INBOX", nil) // INBOX bisa jadi sudah dibuat otomatis
	for _, name := range []string{"Sent", "Drafts", "Trash", "Archive"} {
		if err := user.Create(name, nil); err != nil {
			t.Fatalf("gagal membuat folder %s: %v", name, err)
		}
	}
	mem.AddUser(user)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIMAP4rev2: {}},
		InsecureAuth: true,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	smtpEP, got := startFakeSMTP(t)
	acct := Account{
		ID: 7, Email: "alice@example.test", DisplayName: "Alice", Username: "alice", Password: "secret",
		IMAP: Endpoint{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Security: SecurityNone},
		SMTP: smtpEP,
	}
	return &testEnv{svc: newTestService(t), user: user, acct: acct, smtpGot: got}
}

// seed menambahkan satu email HTML ke folder langsung di server
func (e *testEnv) seed(t *testing.T, folder, subject, body string) {
	t.Helper()
	raw := crlf(fmt.Sprintf("From: Bob <bob@example.test>\nTo: alice@example.test\nSubject: %s\n"+
		"Date: Mon, 01 Jan 2024 10:00:00 +0000\nMessage-ID: <%s@example.test>\nMIME-Version: 1.0\n"+
		"Content-Type: text/html; charset=utf-8\n\n%s\n", subject, strings.ReplaceAll(subject, " ", "-"), body))
	e.seedRaw(t, folder, raw)
}

func (e *testEnv) seedRaw(t *testing.T, folder, raw string) {
	t.Helper()
	if _, err := e.user.Append(folder, bytes.NewReader([]byte(raw)), &imap.AppendOptions{Time: time.Now()}); err != nil {
		t.Fatalf("gagal seed pesan: %v", err)
	}
}
