package mail

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// Watcher menjaga satu koneksi IDLE per akun dan menyebarkan event ke semua pendengar (tab browser)
type Watcher struct {
	svc    *Service
	mu     sync.Mutex
	subs   map[string]*watch
	closed bool
}

type watch struct {
	listeners map[chan Event]struct{}
	cancel    context.CancelFunc
}

func newWatcher(s *Service) *Watcher {
	return &Watcher{svc: s, subs: map[string]*watch{}}
}

// Subscribe mendaftarkan pendengar; koneksi IDLE dibuat saat pendengar pertama dan ditutup saat terakhir pergi
func (w *Watcher) Subscribe(a Account) (<-chan Event, func()) {
	key := a.poolKey()
	ch := make(chan Event, 8)
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	wt, ok := w.subs[key]
	if !ok {
		ctx, cancel := context.WithCancel(context.Background())
		wt = &watch{listeners: map[chan Event]struct{}{}, cancel: cancel}
		w.subs[key] = wt
		go w.run(ctx, a, key, wt)
	}
	wt.listeners[ch] = struct{}{}
	w.mu.Unlock()

	return ch, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		cur, ok := w.subs[key]
		if !ok {
			return
		}
		if _, mine := cur.listeners[ch]; !mine {
			return // sudah ditutup oleh drop() atau close()
		}
		delete(cur.listeners, ch)
		close(ch)
		if len(cur.listeners) == 0 {
			cur.cancel()
			delete(w.subs, key)
		}
	}
}

// broadcast mengirim event tanpa blokir hanya ke watch yang masih aktif; pendengar lambat cukup kehilangan event duplikat
func (w *Watcher) broadcast(key string, wt *watch, ev Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if cur, ok := w.subs[key]; ok && cur == wt {
		for ch := range cur.listeners {
			select {
			case ch <- ev:
			default:
			}
		}
	}
}

// dropWatch menghentikan satu instance watch spesifik agar goroutine lama tidak menutup watch pengganti
func (w *Watcher) dropWatch(key string, wt *watch) {
	w.mu.Lock()
	defer w.mu.Unlock()
	cur, ok := w.subs[key]
	if !ok || cur != wt {
		return
	}
	cur.cancel()
	for ch := range cur.listeners {
		close(ch)
	}
	delete(w.subs, key)
}

// drop menghentikan watch berawalan prefix dan menutup semua stream pendengarnya
func (w *Watcher) drop(prefix string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for key, wt := range w.subs {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		wt.cancel()
		for ch := range wt.listeners {
			close(ch)
		}
		delete(w.subs, key)
	}
}

// close menghentikan seluruh watch permanen sehingga langganan baru tidak memicu goroutine baru
func (w *Watcher) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	for key, wt := range w.subs {
		wt.cancel()
		for ch := range wt.listeners {
			close(ch)
		}
		delete(w.subs, key)
	}
}

// run menjaga sesi IDLE tetap hidup dengan backoff eksponensial; berhenti permanen untuk error fatal (auth/blokir/validasi)
func (w *Watcher) run(ctx context.Context, a Account, key string, wt *watch) {
	backoff := time.Second
	for {
		started := time.Now()
		err := w.session(ctx, a, key, wt)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, ErrAuthFailed) || errors.Is(err, ErrBlockedHost) || errors.Is(err, ErrInvalid) {
			// Kirim event fatal agar klien SSE menghentikan upaya sambung ulang
			w.broadcast(key, wt, Event{Type: "fatal", Folder: "INBOX"})
			log.Printf("webmail watcher akun %d berhenti: %v", a.ID, err)
			w.dropWatch(key, wt)
			return
		}
		w.broadcast(key, wt, Event{Type: "error", Folder: "INBOX"})
		if err != nil {
			log.Printf("webmail watcher akun %d: %v", a.ID, err)
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

func (w *Watcher) session(ctx context.Context, a Account, key string, wt *watch) error {
	notify := make(chan struct{}, 1)
	poke := func() {
		select {
		case notify <- struct{}{}:
		default:
		}
	}
	opts := &imapclient.Options{UnilateralDataHandler: &imapclient.UnilateralDataHandler{
		Mailbox: func(d *imapclient.UnilateralDataMailbox) {
			if d.NumMessages != nil {
				poke()
			}
		},
		Expunge: func(uint32) { poke() },
		Fetch: func(m *imapclient.FetchMessageData) {
			_, _ = m.Collect() // perubahan flag dari klien lain (mis. HP)
			poke()
		},
	}}
	pc, err := w.svc.dialIMAP(ctx, a, opts)
	if err != nil {
		return err
	}
	defer pc.close()
	// Tutup socket langsung saat ctx batal karena imapclient menimpa deadline secara internal
	stop := context.AfterFunc(ctx, func() { _ = pc.raw.Close() })
	defer stop()

	if ctx.Err() != nil {
		return nil
	}
	_ = pc.raw.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := pc.c.Select("INBOX", nil).Wait(); err != nil {
		return fmt.Errorf("SELECT INBOX gagal: %w", err)
	}
	if ctx.Err() != nil {
		return nil
	}
	_ = pc.raw.SetDeadline(time.Time{})

	caps := pc.c.Caps()
	if !caps.Has(imap.CapIdle) && !caps.Has(imap.CapIMAP4rev2) {
		w.broadcast(key, wt, Event{Type: "ready", Folder: "INBOX"})
		return w.poll(ctx, pc, key, wt, notify)
	}
	ready := false
	for {
		idle, err := pc.c.Idle()
		if err != nil {
			return fmt.Errorf("IDLE gagal: %w", err)
		}
		if !ready {
			w.broadcast(key, wt, Event{Type: "ready", Folder: "INBOX"})
			ready = true
		}
		done, werr := w.waitIdle(ctx, pc, key, wt, notify)
		if done || werr != nil {
			// Tutup socket langsung agar idle.Close() tidak tertahan 30s menulis DONE ke socket macet
			_ = pc.raw.Close()
			_ = idle.Close()
			return werr
		}
		if ctx.Err() != nil {
			_ = pc.raw.Close()
			_ = idle.Close()
			return nil
		}
		_ = pc.raw.SetDeadline(time.Now().Add(15 * time.Second))
		if err := idle.Close(); err != nil {
			return fmt.Errorf("DONE IDLE gagal: %w", err)
		}
		if err := idle.Wait(); err != nil {
			return fmt.Errorf("IDLE berakhir dengan error: %w", err)
		}
		if ctx.Err() != nil {
			return nil
		}
		_ = pc.raw.SetDeadline(time.Time{})
	}
}

// waitIdle menunggu event selama IDLE (debounce 400ms); true berarti watcher harus berhenti
func (w *Watcher) waitIdle(ctx context.Context, pc *pooledConn, key string, wt *watch, notify <-chan struct{}) (bool, error) {
	restart := time.NewTimer(25 * time.Minute) // RFC 2177: perbarui IDLE sebelum 29 menit
	defer restart.Stop()
	var debounce <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return true, nil
		case <-pc.c.Closed():
			return true, fmt.Errorf("%w: koneksi IDLE terputus", ErrUnavailable)
		case <-notify:
			if debounce == nil {
				debounce = time.After(400 * time.Millisecond)
			}
		case <-debounce:
			debounce = nil
			w.broadcast(key, wt, Event{Type: "mailbox", Folder: "INBOX"})
		case <-restart.C:
			if debounce != nil {
				w.broadcast(key, wt, Event{Type: "mailbox", Folder: "INBOX"})
			}
			return false, nil
		}
	}
}

// poll adalah fallback untuk server tanpa IDLE: NOOP tiap 30 detik memicu respons unilateral
func (w *Watcher) poll(ctx context.Context, pc *pooledConn, key string, wt *watch, notify <-chan struct{}) error {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-pc.c.Closed():
			return fmt.Errorf("%w: koneksi IMAP terputus", ErrUnavailable)
		case <-notify:
			w.broadcast(key, wt, Event{Type: "mailbox", Folder: "INBOX"})
		case <-t.C:
			if ctx.Err() != nil {
				return nil
			}
			_ = pc.raw.SetDeadline(time.Now().Add(15 * time.Second))
			if err := pc.c.Noop().Wait(); err != nil {
				return fmt.Errorf("NOOP gagal: %w", err)
			}
			if ctx.Err() != nil {
				return nil
			}
			_ = pc.raw.SetDeadline(time.Time{})
		}
	}
}
