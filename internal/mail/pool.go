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
	key := a.poolKey()
	sem := p.semaphore(key)
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("%w: antrean koneksi IMAP: %v", ErrUnavailable, ctx.Err())
	}
	defer func() { <-sem }()

	pc, err := p.take(ctx, a, key)
	if err != nil {
		return err
	}
	_ = pc.raw.SetDeadline(time.Now().Add(timeout))
	stop := context.AfterFunc(ctx, func() { _ = pc.raw.SetDeadline(time.Now()) })
	err = fn(pc.c)
	interrupted := !stop()
	_ = pc.raw.SetDeadline(time.Time{})

	if interrupted || !pc.alive() || (err != nil && isConnBroken(err)) {
		pc.close()
		if err != nil && isConnBroken(err) {
			return fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		return err
	}
	p.put(pc)
	return err
}

// take mengambil koneksi idle yang sehat (NOOP bila lama menganggur) atau membuka koneksi baru
func (p *Pool) take(ctx context.Context, a Account, key string) (*pooledConn, error) {
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return nil, fmt.Errorf("%w: pool koneksi IMAP sudah ditutup", ErrUnavailable)
		}
		list := p.idle[key]
		if len(list) == 0 {
			p.mu.Unlock()
			break
		}
		pc := list[len(list)-1]
		p.idle[key] = list[:len(list)-1]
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
		return pc, nil
	}
	return p.dial(ctx, a)
}

func (p *Pool) put(pc *pooledConn) {
	pc.lastUse = time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || len(p.idle[pc.key]) >= p.maxPer {
		pc.close()
		return
	}
	p.idle[pc.key] = append(p.idle[pc.key], pc)
}

// reap menutup koneksi yang menganggur melebihi idleTTL
func (p *Pool) reap(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, list := range p.idle {
		kept := list[:0]
		for _, pc := range list {
			if now.Sub(pc.lastUse) > p.idleTTL || !pc.alive() {
				pc.close()
				continue
			}
			kept = append(kept, pc)
		}
		if len(kept) == 0 {
			delete(p.idle, key)
		} else {
			p.idle[key] = kept
		}
	}
}

// Drop menutup seluruh koneksi idle berawalan prefix (akun diubah/dihapus)
func (p *Pool) Drop(prefix string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, list := range p.idle {
		if strings.HasPrefix(key, prefix) {
			for _, pc := range list {
				pc.close()
			}
			delete(p.idle, key)
		}
	}
	for key := range p.sems {
		if strings.HasPrefix(key, prefix) {
			delete(p.sems, key)
		}
	}
}

// Close menutup pool permanen
func (p *Pool) Close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.Drop("")
}
