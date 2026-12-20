package mail

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"
)

// pooledConn adalah satu koneksi IMAP terautentikasi beserta socket mentahnya (untuk deadline)
type pooledConn struct {
	c       *imapclient.Client
	raw     net.Conn
	key     string
	epoch   uint64
	lastUse time.Time
}

func (pc *pooledConn) alive() bool {
	select {
	case <-pc.c.Closed():
		return false
	default:
		return true
	}
}

func (pc *pooledConn) close() { _ = pc.c.Close() }

type dialFunc func(ctx context.Context, a Account) (*pooledConn, error)

// Pool membatasi & memakai ulang koneksi IMAP per akun (IMAP stateful: satu operasi per koneksi)
type Pool struct {
	dial      dialFunc
	maxPer    int
	opTimeout time.Duration
	idleTTL   time.Duration

	mu     sync.Mutex
	idle   map[string][]*pooledConn
	sems   map[string]chan struct{}
	epoch  uint64
	closed bool
}

func newPool(dial dialFunc, maxPer int, opTimeout, idleTTL time.Duration) *Pool {
	return &Pool{
		dial:      dial,
		maxPer:    maxPer,
		opTimeout: opTimeout,
		idleTTL:   idleTTL,
		idle:      map[string][]*pooledConn{},
		sems:      map[string]chan struct{}{},
	}
}

// isConnBroken membedakan kegagalan transport (koneksi dibuang) dari respons NO/BAD (koneksi tetap sehat)
func isConnBroken(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed)
}

func (p *Pool) semaphore(key string) chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	ch, ok := p.sems[key]
	if !ok {
		ch = make(chan struct{}, p.maxPer)
		p.sems[key] = ch
	}
	return ch
}

// With menjalankan fn dengan koneksi dari pool memakai timeout operasi default
func (p *Pool) With(ctx context.Context, a Account, fn func(c *imapclient.Client) error) error {
	return p.WithTimeout(ctx, a, p.opTimeout, fn)
}

// WithTimeout menjalankan fn dengan satu koneksi; pembatalan ctx langsung memutus operasi IMAP berjalan
func (p *Pool) WithTimeout(ctx context.Context, a Account, timeout time.Duration, fn func(c *imapclient.Client) error) error {
	return p.WithAbort(ctx, a, timeout, func(c *imapclient.Client, _ func()) error {
		return fn(c)
	})
}

// WithAbort menjalankan fn beserta callback abort untuk menutup socket mentah secara langsung (menghindari deadlock c.Close saat membaca literal)
func (p *Pool) WithAbort(ctx context.Context, a Account, timeout time.Duration, fn func(c *imapclient.Client, abort func()) error) error {
	key := a.poolKey()
	sem := p.semaphore(key)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("%w: antrean koneksi IMAP: %v", ErrUnavailable, ctx.Err())
	}
	defer func() { <-sem }()

	for attempt := 0; attempt < 2; attempt++ {
		pc, reused, err := p.take(ctx, a, key)
		if err != nil {
			return err
		}
		aborted := false
		abort := func() {
			aborted = true
			_ = pc.raw.Close()
		}
		_ = pc.raw.SetDeadline(time.Now().Add(timeout))
		stop := context.AfterFunc(ctx, func() { _ = pc.raw.SetDeadline(time.Now()) })
		err = fn(pc.c, abort)
		interrupted := !stop()
		_ = pc.raw.SetDeadline(time.Time{})

		if aborted || interrupted || !pc.alive() || (err != nil && isConnBroken(err)) {
			pc.close()
			// Jika koneksi idle lama terputus di sisi server (mis. setelah Dovecot reload), coba ulang 1 kali dengan koneksi baru.
			if attempt == 0 && reused && !aborted && !interrupted && ctx.Err() == nil && err != nil && isConnBroken(err) {
				continue
			}
			if !aborted && err != nil && isConnBroken(err) {
				return fmt.Errorf("%w: %v", ErrUnavailable, err)
			}
			return err
		}
		p.put(pc)
		return err
	}
	return fmt.Errorf("%w: koneksi IMAP terputus", ErrUnavailable)
}

// take mengambil koneksi idle yang sehat (NOOP bila lama menganggur) atau membuka koneksi baru
func (p *Pool) take(ctx context.Context, a Account, key string) (*pooledConn, bool, error) {
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, false, fmt.Errorf("%w: pool koneksi IMAP sudah ditutup", ErrUnavailable)
		}
		list := p.idle[key]
		if len(list) == 0 {
			epoch := p.epoch
			p.mu.Unlock()
			pc, err := p.dial(ctx, a)
			if err != nil {
				return nil, false, err
			}
			pc.epoch = epoch
			return pc, false, nil
		}
		idx := len(list) - 1
		pc := list[idx]
		list[idx] = nil
		p.idle[key] = list[:idx]
		pc.epoch = p.epoch
		p.mu.Unlock()

		if !pc.alive() {
			pc.close()
			continue
		}
		if time.Since(pc.lastUse) > time.Minute {
			_ = pc.raw.SetDeadline(time.Now().Add(5 * time.Second))
			err := pc.c.Noop().Wait()
			_ = pc.raw.SetDeadline(time.Time{})
			if err != nil {
				pc.close()
				continue
			}
		}
		return pc, true, nil
	}
}

func (p *Pool) put(pc *pooledConn) {
	pc.lastUse = time.Now()
	p.mu.Lock()
	drop := p.closed || pc.epoch != p.epoch || len(p.idle[pc.key]) >= p.maxPer
	if !drop {
		p.idle[pc.key] = append(p.idle[pc.key], pc)
	}
	p.mu.Unlock()
	if drop {
		pc.close()
	}
}

// reap menutup koneksi yang menganggur melebihi idleTTL di luar lock pool
func (p *Pool) reap(now time.Time) {
	var toClose []*pooledConn
	p.mu.Lock()
	for key, list := range p.idle {
		kept := list[:0]
		for _, pc := range list {
			if now.Sub(pc.lastUse) > p.idleTTL || !pc.alive() {
				toClose = append(toClose, pc)
				continue
			}
			kept = append(kept, pc)
		}
		for i := len(kept); i < len(list); i++ {
			list[i] = nil
		}
		if len(kept) == 0 {
			delete(p.idle, key)
		} else {
			p.idle[key] = kept
		}
	}
	p.mu.Unlock()
	for _, pc := range toClose {
		pc.close()
	}
}

// Drop menutup seluruh koneksi idle berawalan prefix di luar lock dan menginvalidasi koneksi in-flight
func (p *Pool) Drop(prefix string) {
	var toClose []*pooledConn
	p.mu.Lock()
	p.epoch++
	for key, list := range p.idle {
		if strings.HasPrefix(key, prefix) {
			toClose = append(toClose, list...)
			delete(p.idle, key)
		}
	}
	p.mu.Unlock()
	for _, pc := range toClose {
		pc.close()
	}
}

// Close menutup pool permanen
func (p *Pool) Close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.Drop("")
}
