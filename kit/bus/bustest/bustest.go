// Package bustest is the conformance suite every bus.Bus implementation
// must pass: per-group fan-out, shared work inside a group, retries with
// increasing Attempt, dead letters after MaxDeliveries or a Permanent
// error, and name validation.
//
//	func TestConformance(t *testing.T) {
//	    bustest.Run(t, func(t *testing.T) (bus.Bus, bus.Bus) {
//	        // two instances connected to one fresh broker
//	    })
//	}
package bustest

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omarmaarouf18/weft/kit/bus"
)

type event struct {
	OrderID string `json:"order_id"`
}

// Run executes the suite. newPair is called once per subtest and returns
// two Bus values standing for two instances of a service on one, otherwise
// empty, broker (an in-process bus may return itself twice). The suite
// closes both.
func Run(t *testing.T, newPair func(t *testing.T) (a, b bus.Bus)) {
	t.Helper()
	ctx := context.Background()
	pair := func(t *testing.T) (bus.Bus, bus.Bus) {
		a, b := newPair(t)
		t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
		return a, b
	}

	t.Run("every group gets each message once", func(t *testing.T) {
		b, _ := pair(t)
		var mu sync.Mutex
		got := map[string][]string{}
		for _, g := range []string{"billing", "email"} {
			g := g
			err := bus.SubscribeJSON(ctx, b, "orders.created", g, func(_ context.Context, e event, m bus.Message) error {
				mu.Lock()
				got[g] = append(got[g], e.OrderID)
				mu.Unlock()
				if m.Attempt != 1 || m.Topic != "orders.created" || m.ID == "" {
					t.Errorf("message = %+v", m)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		for _, id := range []string{"o1", "o2", "o3"} {
			if _, err := bus.PublishJSON(ctx, b, "orders.created", event{OrderID: id}, bus.WithKey(id)); err != nil {
				t.Fatal(err)
			}
		}
		waitFor(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(got["billing"]) == 3 && len(got["email"]) == 3
		})
		time.Sleep(200 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		if len(got["billing"]) != 3 || len(got["email"]) != 3 {
			t.Fatalf("duplicates: %v", got)
		}
	})

	t.Run("key and headers travel with the message", func(t *testing.T) {
		b, _ := pair(t)
		got := make(chan bus.Message, 1)
		if err := b.Subscribe(ctx, "t", "g", func(_ context.Context, m bus.Message) error { got <- m; return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Publish(ctx, "t", []byte("payload"), bus.WithKey("k1"), bus.WithHeader("x-tenant", "t9")); err != nil {
			t.Fatal(err)
		}
		select {
		case m := <-got:
			if m.Key != "k1" || m.Headers["x-tenant"] != "t9" || string(m.Data) != "payload" || m.PublishedAt.IsZero() {
				t.Fatalf("message = %+v", m)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("not delivered")
		}
	})

	t.Run("instances of a group share the work", func(t *testing.T) {
		a, b := pair(t)
		var total atomic.Int32
		h := func(context.Context, bus.Message) error { total.Add(1); return nil }
		if err := a.Subscribe(ctx, "t", "g", h); err != nil {
			t.Fatal(err)
		}
		if err := b.Subscribe(ctx, "t", "g", h); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 20; i++ {
			if _, err := a.Publish(ctx, "t", []byte("x")); err != nil {
				t.Fatal(err)
			}
		}
		waitFor(t, func() bool { return total.Load() == 20 })
		time.Sleep(200 * time.Millisecond)
		if n := total.Load(); n != 20 {
			t.Fatalf("processed %d, want exactly 20 (no duplicates)", n)
		}
	})

	t.Run("failed messages are retried", func(t *testing.T) {
		b, _ := pair(t)
		var calls atomic.Int32
		var lastAttempt atomic.Int64
		err := b.Subscribe(ctx, "jobs", "workers", func(_ context.Context, m bus.Message) error {
			lastAttempt.Store(int64(m.Attempt))
			if calls.Add(1) < 3 {
				return errors.New("transient")
			}
			return nil
		}, bus.ClaimIdle(100*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.Publish(ctx, "jobs", []byte("x")); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return calls.Load() == 3 })
		time.Sleep(300 * time.Millisecond)
		if calls.Load() != 3 || lastAttempt.Load() != 3 {
			t.Fatalf("calls %d, last attempt %d; want 3 and 3", calls.Load(), lastAttempt.Load())
		}
		if dl, _ := b.DeadLetters(ctx, "jobs", 10); len(dl) != 0 {
			t.Fatalf("dead letters = %d, want 0", len(dl))
		}
	})

	t.Run("max deliveries dead-letters", func(t *testing.T) {
		b, _ := pair(t)
		var calls atomic.Int32
		err := b.Subscribe(ctx, "jobs", "workers", func(context.Context, bus.Message) error {
			calls.Add(1)
			return errors.New("always fails")
		}, bus.ClaimIdle(80*time.Millisecond), bus.MaxDeliveries(2))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.Publish(ctx, "jobs", []byte("x"), bus.WithKey("k1")); err != nil {
			t.Fatal(err)
		}
		var dl []bus.DeadLetter
		waitFor(t, func() bool {
			dl, _ = b.DeadLetters(ctx, "jobs", 10)
			return len(dl) == 1
		})
		if dl[0].Key != "k1" || dl[0].Group != "workers" || dl[0].Reason == "" || string(dl[0].Data) != "x" {
			t.Fatalf("dead letter = %+v", dl[0])
		}
		time.Sleep(300 * time.Millisecond)
		if c := calls.Load(); c != 2 {
			t.Fatalf("handler called %d times, want 2", c)
		}
	})

	t.Run("permanent errors skip retries", func(t *testing.T) {
		b, _ := pair(t)
		var calls atomic.Int32
		err := bus.SubscribeJSON(ctx, b, "orders.created", "billing", func(context.Context, event, bus.Message) error {
			calls.Add(1)
			return nil
		}, bus.ClaimIdle(50*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.Publish(ctx, "orders.created", []byte("{not json")); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			dl, _ := b.DeadLetters(ctx, "orders.created", 10)
			return len(dl) == 1
		})
		if calls.Load() != 0 {
			t.Fatal("handler must not run for an undecodable payload")
		}
	})

	t.Run("invalid names are rejected", func(t *testing.T) {
		b, _ := pair(t)
		if _, err := b.Publish(ctx, "bad topic", nil); err == nil {
			t.Fatal("expected an error for a topic with a space")
		}
		if err := b.Subscribe(ctx, "t", "", func(context.Context, bus.Message) error { return nil }); err == nil {
			t.Fatal("expected an error for an empty group")
		}
	})
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met within 5s")
}
