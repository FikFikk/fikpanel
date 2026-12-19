package mail

import (
	"errors"
	"net"
	"net/http"
	"testing"
	"time"
)

func waitEvent(t *testing.T, ch <-chan Event, typ string, d time.Duration) {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("channel tertutup sebelum event %s", typ)
			}
			if ev.Type == typ {
				return
			}
		case <-deadline:
			t.Fatalf("timeout menunggu event %s", typ)
		}
	}
}

func waitClosed(t *testing.T, ch <-chan Event) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("channel harus tertutup setelah watcher berhenti")
		}
	}
}

func TestWatcherEmitsOnNewMail(t *testing.T) {
	env := newTestEnv(t)
	ch, cancel := env.svc.Watch(env.acct)
	defer cancel()
	waitEvent(t, ch, "ready", 5*time.Second)
	env.seed(t, "INBOX", "Baru masuk", "<p>x</p>")
	waitEvent(t, ch, "mailbox", 5*time.Second)
}

func TestWatcherSharesConnectionAndForgetClosesStreams(t *testing.T) {
	env := newTestEnv(t)
	ch1, c1 := env.svc.Watch(env.acct)
	ch2, c2 := env.svc.Watch(env.acct)
	defer c1()
	defer c2()
	env.svc.watcher.mu.Lock()
	n := len(env.svc.watcher.subs)
	env.svc.watcher.mu.Unlock()
	if n != 1 {
		t.Fatalf("dua tab harus berbagi satu koneksi IDLE, dapat %d watch", n)
	}
	env.svc.Forget(env.acct.ID)
	waitClosed(t, ch1)
	waitClosed(t, ch2)
}

func TestWatcherStopsOnAuthFailure(t *testing.T) {
	env := newTestEnv(t)
	bad := env.acct
	bad.Password = "salah-total"
	ch, cancel := env.svc.Watch(bad)
	defer cancel()
	waitEvent(t, ch, "error", 5*time.Second)
	waitClosed(t, ch)
	env.svc.watcher.mu.Lock()
	n := len(env.svc.watcher.subs)
	env.svc.watcher.mu.Unlock()
	if n != 0 {
		t.Fatalf("watch harus dihapus setelah gagal autentikasi, dapat %d", n)
	}
	// Panggil cancel dua kali harus aman (tidak panic double-close)
	cancel()
}

func TestWatcherStopsOnBlockedHost(t *testing.T) {
	svc, err := NewService(Options{
		Guard:      func(ip net.IP) error { return errors.New("diblokir untuk pengujian") },
		HTTPClient: &http.Client{Timeout: 5 * time.Second},
		Hostname:   "panel.test",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	acct := Account{
		ID: 8, Email: "alice@example.test", Username: "alice", Password: "secret",
		IMAP: Endpoint{Host: "127.0.0.1", Port: 143, Security: SecurityNone},
		SMTP: Endpoint{Host: "127.0.0.1", Port: 25, Security: SecurityNone},
	}
	ch, cancel := svc.Watch(acct)
	defer cancel()
	waitEvent(t, ch, "error", 5*time.Second)
	waitClosed(t, ch)
	svc.watcher.mu.Lock()
	n := len(svc.watcher.subs)
	svc.watcher.mu.Unlock()
	if n != 0 {
		t.Fatalf("watch harus dihapus setelah ErrBlockedHost, dapat %d", n)
	}
}

func TestWatcherCancelLastListenerCleansUp(t *testing.T) {
	env := newTestEnv(t)
	ch1, c1 := env.svc.Watch(env.acct)
	ch2, c2 := env.svc.Watch(env.acct)
	waitEvent(t, ch1, "ready", 5*time.Second)

	c1()
	waitClosed(t, ch1)
	// Panggil c1 dua kali harus aman
	c1()

	// Pendengar kedua tetap aktif sampai dibatalkan
	env.svc.watcher.mu.Lock()
	n := len(env.svc.watcher.subs)
	env.svc.watcher.mu.Unlock()
	if n != 1 {
		t.Fatalf("watch masih harus aktif untuk pendengar kedua, dapat %d", n)
	}

	c2()
	waitClosed(t, ch2)

	env.svc.watcher.mu.Lock()
	n = len(env.svc.watcher.subs)
	env.svc.watcher.mu.Unlock()
	if n != 0 {
		t.Fatalf("watch harus dihapus setelah pendengar terakhir pergi, dapat %d", n)
	}
}

func TestWatcherSubscribeAfterCloseReturnsClosed(t *testing.T) {
	env := newTestEnv(t)
	env.svc.Close()
	ch, cancel := env.svc.Watch(env.acct)
	defer cancel()
	waitClosed(t, ch)

	env.svc.watcher.mu.Lock()
	n := len(env.svc.watcher.subs)
	env.svc.watcher.mu.Unlock()
	if n != 0 {
		t.Fatalf("Watch setelah Close tidak boleh mendaftarkan watch baru, dapat %d", n)
	}
}
