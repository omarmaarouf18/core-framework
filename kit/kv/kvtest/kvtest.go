// Package kvtest is the conformance suite every kv.Store implementation
// must pass. A driver runs it from its own tests:
//
//	func TestConformance(t *testing.T) {
//	    kvtest.Run(t, func(t *testing.T) kvtest.Harness {
//	        mr := miniredis.RunT(t)
//	        return kvtest.Harness{Store: newStore(mr), Advance: mr.FastForward}
//	    })
//	}
package kvtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/omarmaarouf18/weft/kit/kv"
)

// Harness is one fresh, empty store under test.
type Harness struct {
	Store kv.Store
	// Advance moves the store's clock forward by d (a fake clock, or
	// time.Sleep for a real server). Required: expiry is part of the contract.
	Advance func(d time.Duration)
}

// Run executes the suite; newHarness is called once per subtest.
func Run(t *testing.T, newHarness func(t *testing.T) Harness) {
	t.Helper()
	ctx := context.Background()

	t.Run("missing key is not an error", func(t *testing.T) {
		h := newHarness(t)
		v, ok, err := h.Store.Get(ctx, "nope")
		if err != nil || ok || v != nil {
			t.Fatalf("Get(missing) = %q, %v, %v; want nil, false, nil", v, ok, err)
		}
		if err := h.Store.Delete(ctx, "nope"); err != nil {
			t.Fatalf("Delete(missing) = %v", err)
		}
	})

	t.Run("set get delete", func(t *testing.T) {
		h := newHarness(t)
		if err := h.Store.Set(ctx, "a", []byte("1"), 0); err != nil {
			t.Fatal(err)
		}
		if err := h.Store.Set(ctx, "a", []byte("2"), 0); err != nil {
			t.Fatal(err)
		}
		v, ok, err := h.Store.Get(ctx, "a")
		if err != nil || !ok || string(v) != "2" {
			t.Fatalf("Get = %q, %v, %v; want 2, true, nil", v, ok, err)
		}
		if err := h.Store.Delete(ctx, "a"); err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := h.Store.Get(ctx, "a"); ok {
			t.Fatal("key still present after Delete")
		}
	})

	t.Run("binary values round-trip", func(t *testing.T) {
		h := newHarness(t)
		want := []byte{0, 1, 2, 0xff, '\n', 0}
		if err := h.Store.Set(ctx, "bin", want, 0); err != nil {
			t.Fatal(err)
		}
		v, _, err := h.Store.Get(ctx, "bin")
		if err != nil || !bytes.Equal(v, want) {
			t.Fatalf("Get = %v, %v; want %v", v, err, want)
		}
	})

	t.Run("entries expire after ttl", func(t *testing.T) {
		h := newHarness(t)
		if err := h.Store.Set(ctx, "short", []byte("x"), 2*time.Second); err != nil {
			t.Fatal(err)
		}
		if err := h.Store.Set(ctx, "forever", []byte("y"), 0); err != nil {
			t.Fatal(err)
		}
		h.Advance(time.Second)
		if _, ok, _ := h.Store.Get(ctx, "short"); !ok {
			t.Fatal("expired before its ttl")
		}
		h.Advance(1500 * time.Millisecond)
		if _, ok, err := h.Store.Get(ctx, "short"); ok || err != nil {
			t.Fatalf("still present after ttl (err %v)", err)
		}
		if _, ok, _ := h.Store.Get(ctx, "forever"); !ok {
			t.Fatal("a ttl of 0 must not expire")
		}
	})

	t.Run("set replaces the lifetime", func(t *testing.T) {
		h := newHarness(t)
		_ = h.Store.Set(ctx, "k", []byte("old"), 2*time.Second)
		_ = h.Store.Set(ctx, "k", []byte("new"), 0)
		h.Advance(3 * time.Second)
		if v, ok, _ := h.Store.Get(ctx, "k"); !ok || string(v) != "new" {
			t.Fatalf("Get = %q, %v; the second Set must clear the first ttl", v, ok)
		}
	})

	t.Run("empty key is rejected", func(t *testing.T) {
		h := newHarness(t)
		if err := h.Store.Set(ctx, "", []byte("x"), 0); !errors.Is(err, kv.ErrEmptyKey) {
			t.Fatalf("Set(\"\") = %v, want kv.ErrEmptyKey", err)
		}
		if _, _, err := h.Store.Get(ctx, ""); !errors.Is(err, kv.ErrEmptyKey) {
			t.Fatalf("Get(\"\") = %v, want kv.ErrEmptyKey", err)
		}
	})

	t.Run("concurrent writers", func(t *testing.T) {
		h := newHarness(t)
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				k := fmt.Sprintf("c%d", i)
				if err := h.Store.Set(ctx, k, []byte(k), time.Minute); err != nil {
					t.Error(err)
				}
				if v, ok, err := h.Store.Get(ctx, k); err != nil || !ok || string(v) != k {
					t.Errorf("Get(%s) = %q, %v, %v", k, v, ok, err)
				}
			}(i)
		}
		wg.Wait()
	})
}
