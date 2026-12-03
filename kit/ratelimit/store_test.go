package ratelimit_test

import (
	"sync"
	"testing"
	"time"

	"github.com/omarmaarouf18/weft/kit/ratelimit"
	"github.com/omarmaarouf18/weft/kit/ratelimit/ratelimittest"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func memory() (*ratelimit.MemoryStore, *clock) {
	c := &clock{t: time.Unix(1_700_000_000, 0)}
	return ratelimit.NewMemoryStore(ratelimit.MemoryStoreOptions{Now: c.Now}), c
}

func TestMemoryStoreConformance(t *testing.T) {
	ratelimittest.Run(t, func(t *testing.T) ratelimittest.Harness {
		s, c := memory()
		return ratelimittest.Harness{Store: s, Advance: c.Advance}
	})
}

func TestPolicyLockoutFor(t *testing.T) {
	p := ratelimit.Policy{Limit: 2, Lockout: time.Second, MaxLockout: 5 * time.Second}
	for count, want := range map[int64]time.Duration{0: 0, 2: 0, 3: time.Second, 4: 2 * time.Second, 5: 4 * time.Second, 6: 5 * time.Second, 60: 5 * time.Second} {
		if got := p.LockoutFor(count); got != want {
			t.Errorf("LockoutFor(%d) = %v, want %v", count, got, want)
		}
	}
}
