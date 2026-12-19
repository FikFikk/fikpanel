package mail

import (
	"testing"
	"time"
)

func TestLRUEvictsByBudget(t *testing.T) {
	c := newLRU[string](10, time.Minute)
	c.Put("a", "A", 4)
	c.Put("b", "B", 4)
	if _, ok := c.Get("a"); !ok { // akses "a" menjadikannya paling baru
		t.Fatal("a harus ada")
	}
	c.Put("c", "C", 4) // total 12 > 10 → buang "b" (paling lama tidak dipakai)
	if _, ok := c.Get("b"); ok {
		t.Fatal("b seharusnya dibuang")
	}
	if _, ok := c.Get("a"); !ok {
		t.Fatal("a seharusnya tetap ada")
	}
	c.Put("huge", "X", 11) // lebih besar dari anggaran → tidak di-cache
	if _, ok := c.Get("huge"); ok {
		t.Fatal("item melebihi anggaran tidak boleh disimpan")
	}
	c.Put("a", "BIG", 11) // menimpa key lama dengan item melebihi anggaran → key lama ikut terhapus
	if _, ok := c.Get("a"); ok {
		t.Fatal("key lama harus dihapus ketika nilai baru melebihi anggaran")
	}
}

func TestLRUTTLAndPrefix(t *testing.T) {
	now := time.Unix(1000, 0)
	c := newLRU[int](100, time.Second)
	c.now = func() time.Time { return now }
	c.Put("1:x|a", 1, 1)
	c.Put("1:x|b", 2, 1)
	c.Put("2:y|a", 3, 1)
	c.DeletePrefix("1:")
	if _, ok := c.Get("1:x|a"); ok {
		t.Fatal("prefix 1: harus terhapus")
	}
	if _, ok := c.Get("2:y|a"); !ok {
		t.Fatal("prefix lain tidak boleh terhapus")
	}
	now = now.Add(2 * time.Second)
	if _, ok := c.Get("2:y|a"); ok {
		t.Fatal("entri kedaluwarsa harus hilang")
	}
}
