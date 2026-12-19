package mail

import (
	"container/list"
	"strings"
	"sync"
	"time"
)

// lru adalah cache LRU thread-safe dengan anggaran byte dan TTL per entri
type lru[V any] struct {
	mu    sync.Mutex
	max   int64
	size  int64
	ttl   time.Duration
	ll    *list.List
	items map[string]*list.Element
	now   func() time.Time
}

type lruEntry[V any] struct {
	key  string
	val  V
	cost int64
	exp  time.Time
}

func newLRU[V any](maxBytes int64, ttl time.Duration) *lru[V] {
	return &lru[V]{max: maxBytes, ttl: ttl, ll: list.New(), items: make(map[string]*list.Element), now: time.Now}
}

// Get mengembalikan nilai bila ada dan belum kedaluwarsa, sekaligus menandainya paling baru dipakai
func (c *lru[V]) Get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero V
	el, ok := c.items[key]
	if !ok {
		return zero, false
	}
	e := el.Value.(*lruEntry[V])
	if c.now().After(e.exp) {
		c.removeElement(el)
		return zero, false
	}
	c.ll.MoveToFront(el)
	return e.val, true
}

// Put menyimpan nilai dan membuang entri terlama hingga total biaya kembali dalam anggaran
func (c *lru[V]) Put(key string, val V, cost int64) {
	if cost <= 0 {
		cost = 1
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cost > c.max {
		// Buang nilai lama bila entri baru melebihi anggaran agar data usang tidak tertinggal
		if el, ok := c.items[key]; ok {
			c.removeElement(el)
		}
		return
	}
	if el, ok := c.items[key]; ok {
		c.removeElement(el)
	}
	c.items[key] = c.ll.PushFront(&lruEntry[V]{key: key, val: val, cost: cost, exp: c.now().Add(c.ttl)})
	c.size += cost
	for c.size > c.max {
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.removeElement(back)
	}
}

// DeletePrefix membuang semua entri berawalan prefix (invalidasi per akun/folder)
func (c *lru[V]) DeletePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, el := range c.items {
		if strings.HasPrefix(k, prefix) {
			c.removeElement(el)
		}
	}
}

func (c *lru[V]) removeElement(el *list.Element) {
	e := el.Value.(*lruEntry[V])
	c.ll.Remove(el)
	delete(c.items, e.key)
	c.size -= e.cost
}
