// Package pubsubtest is the conformance suite every pubsub.PubSub
// implementation must pass. NewPair returns two handles on the same
// broker, standing for two instances of a service.
package pubsubtest

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/omarmaarouf18/weft/kit/pubsub"
)

// Run executes the suite. newPair is called once per subtest and must
// return two PubSub values connected to the same, otherwise empty, broker.
func Run(t *testing.T, newPair func(t *testing.T) (a, b pubsub.PubSub)) {
	t.Helper()
	ctx := context.Background()

	t.Run("delivers across instances and to itself", func(t *testing.T) {
		a, b := newPair(t)
		ra, rb := &recorder{}, &recorder{}
		closeAll(t, mustSub(t, a, ra.h, "room:1"), mustSub(t, b, rb.h, "room:1"))
		if err := a.Publish(ctx, "room:1", []byte("hi")); err != nil {
			t.Fatal(err)
		}
		ra.wait(t, 1)
		rb.wait(t, 1)
		if got := rb.all()[0]; got != "room:1=hi" {
			t.Fatalf("b got %q", got)
		}
	})

	t.Run("exact channels do not leak", func(t *testing.T) {
		a, b := newPair(t)
		r := &recorder{}
		closeAll(t, mustSub(t, b, r.h, "room:1"))
		_ = a.Publish(ctx, "room:2", []byte("no"))
		_ = a.Publish(ctx, "room:1", []byte("yes"))
		r.wait(t, 1)
		time.Sleep(100 * time.Millisecond)
		if got := r.all(); len(got) != 1 || got[0] != "room:1=yes" {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("prefix patterns and several channels", func(t *testing.T) {
		a, b := newPair(t)
		r := &recorder{}
		closeAll(t, mustSub(t, b, r.h, "ws:*", "account:events"))
		_ = a.Publish(ctx, "ws:room:9", []byte("1"))
		_ = a.Publish(ctx, "account:events", []byte("2"))
		_ = a.Publish(ctx, "other", []byte("3"))
		r.wait(t, 2)
		time.Sleep(100 * time.Millisecond)
		got := r.all()
		sort.Strings(got)
		if len(got) != 2 || got[0] != "account:events=2" || got[1] != "ws:room:9=1" {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("order is kept per publisher and channel", func(t *testing.T) {
		a, b := newPair(t)
		r := &recorder{}
		closeAll(t, mustSub(t, b, r.h, "seq"))
		for _, s := range []string{"1", "2", "3", "4", "5"} {
			_ = a.Publish(ctx, "seq", []byte(s))
		}
		r.wait(t, 5)
		got := r.all()
		for i, want := range []string{"1", "2", "3", "4", "5"} {
			if got[i] != "seq="+want {
				t.Fatalf("got %v, want in order", got)
			}
		}
	})

	t.Run("close stops delivery", func(t *testing.T) {
		a, b := newPair(t)
		r := &recorder{}
		sub := mustSub(t, b, r.h, "c")
		_ = a.Publish(ctx, "c", []byte("1"))
		r.wait(t, 1)
		if err := sub.Close(); err != nil {
			t.Fatal(err)
		}
		if err := sub.Close(); err != nil {
			t.Fatalf("second Close = %v", err)
		}
		_ = a.Publish(ctx, "c", []byte("2"))
		time.Sleep(150 * time.Millisecond)
		if n := len(r.all()); n != 1 {
			t.Fatalf("%d messages after Close, want 1", n)
		}
	})

	t.Run("cancelled context stops delivery", func(t *testing.T) {
		a, b := newPair(t)
		r := &recorder{}
		cctx, cancel := context.WithCancel(ctx)
		sub, err := b.Subscribe(cctx, r.h, "c")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sub.Close() })
		cancel()
		time.Sleep(150 * time.Millisecond)
		_ = a.Publish(ctx, "c", []byte("late"))
		time.Sleep(150 * time.Millisecond)
		if n := len(r.all()); n != 0 {
			t.Fatalf("%d messages after cancel", n)
		}
	})

	t.Run("subscribe needs a channel", func(t *testing.T) {
		_, b := newPair(t)
		if _, err := b.Subscribe(ctx, func(string, []byte) {}); !errors.Is(err, pubsub.ErrNoChannels) {
			t.Fatalf("Subscribe() = %v, want pubsub.ErrNoChannels", err)
		}
	})
}

func mustSub(t *testing.T, ps pubsub.PubSub, h pubsub.Handler, ch ...string) pubsub.Subscription {
	t.Helper()
	s, err := ps.Subscribe(context.Background(), h, ch...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func closeAll(t *testing.T, subs ...pubsub.Subscription) {
	t.Cleanup(func() {
		for _, s := range subs {
			_ = s.Close()
		}
	})
}

type recorder struct {
	mu  sync.Mutex
	got []string
}

func (r *recorder) h(ch string, msg []byte) {
	r.mu.Lock()
	r.got = append(r.got, ch+"="+string(msg))
	r.mu.Unlock()
}

func (r *recorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

func (r *recorder) wait(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(r.all()) >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("got %d messages, want %d: %v", len(r.all()), n, r.all())
}
