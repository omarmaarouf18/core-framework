package bus

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type event struct {
	OrderID string `json:"order_id"`
}

func impls(t *testing.T) map[string]func() Bus {
	return map[string]func() Bus{
		"memory": func() Bus { return NewMemory() },
		"redis": func() Bus {
			mr := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			t.Cleanup(func() { _ = rdb.Close() })
			return NewRedis(rdb, RedisOptions{})
		},
	}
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

func TestEveryGroupGetsEachMessage(t *testing.T) {
	for name, mk := range impls(t) {
		t.Run(name, func(t *testing.T) {
			b := mk()
			defer b.Close()
			ctx := context.Background()
			var mu sync.Mutex
			got := map[string][]string{}
			for _, g := range []string{"billing", "email"} {
				g := g
				err := SubscribeJSON(ctx, b, "orders.created", g, func(_ context.Context, e event, m Message) error {
					mu.Lock()
					got[g] = append(got[g], e.OrderID)
					mu.Unlock()
					if m.Attempt != 1 {
						t.Errorf("attempt = %d, want 1", m.Attempt)
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []string{"o1", "o2", "o3"} {
				if _, err := PublishJSON(ctx, b, "orders.created", event{OrderID: id}, WithKey(id)); err != nil {
					t.Fatal(err)
				}
			}
			waitFor(t, func() bool {
				mu.Lock()
				defer mu.Unlock()
				return len(got["billing"]) == 3 && len(got["email"]) == 3
			})
		})
	}
}

func TestRetryThenSucceed(t *testing.T) {
	for name, mk := range impls(t) {
		t.Run(name, func(t *testing.T) {
			b := mk()
			defer b.Close()
			ctx := context.Background()
			var calls atomic.Int32
			var lastAttempt atomic.Int32
			err := b.Subscribe(ctx, "jobs", "workers", func(_ context.Context, m Message) error {
				lastAttempt.Store(int32(m.Attempt))
				if calls.Add(1) < 3 {
					return errors.New("transient")
				}
				return nil
			}, ClaimIdle(100*time.Millisecond))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.Publish(ctx, "jobs", []byte("x")); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return calls.Load() == 3 })
			time.Sleep(300 * time.Millisecond)
			if calls.Load() != 3 {
				t.Fatalf("handler called %d times after success, want 3", calls.Load())
			}
			if lastAttempt.Load() != 3 {
				t.Fatalf("last attempt = %d, want 3", lastAttempt.Load())
			}
			dl, _ := b.DeadLetters(ctx, "jobs", 10)
			if len(dl) != 0 {
				t.Fatalf("dead letters = %d, want 0", len(dl))
			}
		})
	}
}

func TestMaxDeliveriesDeadLetters(t *testing.T) {
	for name, mk := range impls(t) {
		t.Run(name, func(t *testing.T) {
			b := mk()
			defer b.Close()
			ctx := context.Background()
			var calls atomic.Int32
			err := b.Subscribe(ctx, "jobs", "workers", func(context.Context, Message) error {
				calls.Add(1)
				return errors.New("always fails")
			}, ClaimIdle(80*time.Millisecond), MaxDeliveries(2))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.Publish(ctx, "jobs", []byte("x"), WithKey("k1")); err != nil {
				t.Fatal(err)
			}
			var dl []DeadLetter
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
	}
}

func TestPermanentErrorSkipsRetries(t *testing.T) {
	for name, mk := range impls(t) {
		t.Run(name, func(t *testing.T) {
			b := mk()
			defer b.Close()
			ctx := context.Background()
			var calls atomic.Int32
			err := SubscribeJSON(ctx, b, "orders.created", "billing", func(context.Context, event, Message) error {
				calls.Add(1)
				return nil
			}, ClaimIdle(50*time.Millisecond))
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
	}
}

func TestInstancesShareGroupWork(t *testing.T) {
	mr := miniredis.RunT(t)
	mk := func() *Redis {
		rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })
		return NewRedis(rdb, RedisOptions{})
	}
	a, c := mk(), mk()
	defer a.Close()
	defer c.Close()
	ctx := context.Background()
	var total atomic.Int32
	h := func(context.Context, Message) error { total.Add(1); return nil }
	if err := a.Subscribe(ctx, "t", "g", h); err != nil {
		t.Fatal(err)
	}
	if err := c.Subscribe(ctx, "t", "g", h); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if _, err := a.Publish(ctx, "t", []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return total.Load() == 20 })
	time.Sleep(200 * time.Millisecond)
	if total.Load() != 20 {
		t.Fatalf("processed %d, want exactly 20 (no duplicates)", total.Load())
	}
}

func TestCrashedInstanceMessagesAreClaimed(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	ctx := context.Background()
	b := NewRedis(rdb, RedisOptions{})
	defer b.Close()
	// A consumer that read the message and died without acking.
	if err := rdb.XGroupCreateMkStream(ctx, "bus:t", "g", "$").Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Publish(ctx, "t", []byte("orphan")); err != nil {
		t.Fatal(err)
	}
	if err := rdb.XReadGroup(ctx, &redis.XReadGroupArgs{Group: "g", Consumer: "dead", Streams: []string{"bus:t", ">"}, Count: 1}).Err(); err != nil {
		t.Fatal(err)
	}
	got := make(chan Message, 1)
	if err := b.Subscribe(ctx, "t", "g", func(_ context.Context, m Message) error { got <- m; return nil }, ClaimIdle(50*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-got:
		if string(m.Data) != "orphan" || m.Attempt != 2 {
			t.Fatalf("claimed %q attempt %d", m.Data, m.Attempt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("orphaned message was never claimed")
	}
}

func TestInvalidNames(t *testing.T) {
	b := NewMemory()
	defer b.Close()
	if _, err := b.Publish(context.Background(), "bad topic", nil); err == nil {
		t.Fatal("expected error for a topic with a space")
	}
	if err := b.Subscribe(context.Background(), "t", "", func(context.Context, Message) error { return nil }); err == nil {
		t.Fatal("expected error for an empty group")
	}
}
