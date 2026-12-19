package mail

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestSendSMTPDeliversToServer(t *testing.T) {
	ep, got := startFakeSMTP(t)
	a := Account{ID: 1, Email: "alice@example.test", Username: "alice", Password: "x", SMTP: ep, IMAP: ep}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw := []byte("Subject: uji\r\n\r\nhalo dunia\r\n")
	if err := sendSMTP(ctx, newDialer(nil), "panel.test", a, a.Email, []string{"bob@example.test"}, raw); err != nil {
		t.Fatalf("kirim gagal: %v", err)
	}
	select {
	case data := <-got:
		if !bytes.Contains(data, []byte("halo dunia")) {
			t.Fatalf("isi DATA salah: %q", data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server SMTP tidak menerima DATA")
	}
}
