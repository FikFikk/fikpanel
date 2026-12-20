package mail

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message/charset"
	"golang.org/x/time/rate"
)

// Options adalah dependensi Service yang disuntik dari lapisan server
type Options struct {
	Guard      IPGuard      // penolak IP terlarang (metadata/link-local)
	HTTPClient *http.Client // klien anti-SSRF untuk proxy gambar
	Hostname   string       // nama host untuk EHLO & Message-ID
}

// Service adalah titik masuk tunggal seluruh operasi webmail
type Service struct {
	opts    Options
	dialer  *net.Dialer
	pool    *Pool
	uids    *lru[[]imap.UID]
	msgs    *lru[*parsedMessage]
	folders *lru[[]Folder]
	proxy   *ImageProxy
	watcher *Watcher

	sendMu  sync.Mutex
	sendLim map[int64]*rate.Limiter

	stop      chan struct{}
	closeOnce sync.Once
}

var hostnameRe = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9.-]{0,251}[a-zA-Z0-9])?$`)

// NewService membuat instance Service lengkap dengan pool IMAP, cache LRU, dan proxy gambar
func NewService(opts Options) (*Service, error) {
	if opts.HTTPClient == nil {
		return nil, errors.New("HTTPClient anti-SSRF untuk proxy gambar wajib diisi")
	}
	if !hostnameRe.MatchString(opts.Hostname) {
		opts.Hostname = "localhost"
	}
	proxy, err := NewImageProxy(opts.HTTPClient)
	if err != nil {
		return nil, err
	}
	s := &Service{
		opts:    opts,
		dialer:  newDialer(opts.Guard),
		uids:    newLRU[[]imap.UID](8<<20, 15*time.Second),
		msgs:    newLRU[*parsedMessage](64<<20, 10*time.Minute),
		folders: newLRU[[]Folder](1<<20, 20*time.Second),
		proxy:   proxy,
		sendLim: map[int64]*rate.Limiter{},
		stop:    make(chan struct{}),
	}
	s.pool = newPool(func(ctx context.Context, a Account) (*pooledConn, error) {
		return s.dialIMAP(ctx, a, &imapclient.Options{})
	}, 3, 30*time.Second, 5*time.Minute)
	s.watcher = newWatcher(s)
	go s.janitor()
	return s, nil
}

func (s *Service) janitor() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case now := <-t.C:
			s.pool.reap(now)
		}
	}
}

// Close menghentikan janitor dan menutup seluruh koneksi
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		close(s.stop)
		s.watcher.close()
		s.pool.Close()
	})
}

// Forget membuang koneksi & cache satu akun (dipanggil saat akun diubah/dihapus)
func (s *Service) Forget(accountID int64) {
	prefix := accountPrefix(accountID)
	s.pool.Drop(prefix)
	s.uids.DeletePrefix(prefix)
	s.msgs.DeletePrefix(prefix)
	s.folders.DeletePrefix(prefix)
	s.watcher.drop(prefix)
}

// Watch berlangganan event realtime INBOX akun; panggil cancel saat stream SSE selesai
func (s *Service) Watch(a Account) (<-chan Event, func()) {
	return s.watcher.Subscribe(a)
}

// Proxy mengembalikan proxy gambar bertanda tangan milik Service
func (s *Service) Proxy() *ImageProxy { return s.proxy }

// allowSend menerapkan rate limit 10 email/menit (burst 10) per akun
func (s *Service) allowSend(accountID int64) bool {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	l, ok := s.sendLim[accountID]
	if !ok {
		l = rate.NewLimiter(rate.Every(6*time.Second), 10)
		s.sendLim[accountID] = l
	}
	return l.Allow()
}

// dialIMAP membuka koneksi IMAP terautentikasi; opts dapat membawa handler unilateral (Watcher)
func (s *Service) dialIMAP(ctx context.Context, a Account, opts *imapclient.Options) (*pooledConn, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	raw, err := dialRaw(ctx, s.dialer, a.IMAP)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.SetDeadline(time.Now()) })
	defer stop()

	var cfg imapclient.Options
	if opts != nil {
		cfg = *opts
	}
	cfg.WordDecoder = &mime.WordDecoder{CharsetReader: charset.Reader}

	var c *imapclient.Client
	if a.IMAP.Security == SecurityStartTLS {
		cfg.TLSConfig = tlsConfig(a.IMAP.Host)
		if c, err = imapclient.NewStartTLS(raw, &cfg); err != nil {
			_ = raw.Close()
			return nil, fmt.Errorf("%w: STARTTLS IMAP gagal: %v", ErrUnavailable, err)
		}
	} else {
		c = imapclient.New(raw, &cfg)
		if err := c.WaitGreeting(); err != nil {
			_ = c.Close()
			return nil, fmt.Errorf("%w: greeting IMAP gagal: %v", ErrUnavailable, err)
		}
	}
	if err := c.Login(a.Username, a.Password).Wait(); err != nil {
		_ = c.Close()
		if isConnBroken(err) {
			return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		return nil, fmt.Errorf("%w: %v", ErrAuthFailed, err)
	}
	// Pastikan pembatalan ctx tidak memicu SetDeadline(now) pada koneksi yang sudah dikembalikan
	if !stop() {
		_ = c.Close()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, ctx.Err())
	}
	_ = raw.SetDeadline(time.Time{})
	return &pooledConn{c: c, raw: raw, key: a.poolKey(), lastUse: time.Now()}, nil
}

// Test memverifikasi login IMAP dan SMTP tanpa mengirim email
func (s *Service) Test(ctx context.Context, a Account) error {
	if err := ValidateAccount(a); err != nil {
		return err
	}
	pc, err := s.dialIMAP(ctx, a, &imapclient.Options{})
	if err != nil {
		return fmt.Errorf("IMAP: %w", err)
	}
	logoutDeadline := time.Now().Add(5 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(logoutDeadline) {
		logoutDeadline = d
	}
	_ = pc.raw.SetDeadline(logoutDeadline)
	_ = pc.c.Logout().Wait()
	pc.close()

	sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c, err := openSMTP(sctx, s.dialer, s.opts.Hostname, a)
	if err != nil {
		return fmt.Errorf("SMTP: %w", err)
	}
	_ = c.Quit()
	return nil
}

// selectFolder memilih folder; error transport tidak dibungkus agar pool membuang koneksi rusak
func selectFolder(c *imapclient.Client, folder string) (*imap.SelectData, error) {
	sel, err := c.Select(folder, nil).Wait()
	if err != nil {
		if isConnBroken(err) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: folder %q: %v", ErrNotFound, folder, err)
	}
	return sel, nil
}
