package kv_test

import (
	"sync"
	"testing"
	"time"

	"github.com/omarmaarouf18/weft/kit/kv"
	"github.com/omarmaarouf18/weft/kit/kv/kvtest"
)

// fakeClock is a manually advanced clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestMemoryConformance(t *testing.T) {
	kvtest.Run(t, func(t *testing.T) kvtest.Harness {
		c := &fakeClock{t: time.Unix(1_700_000_000, 0)}
		return kvtest.Harness{Store: kv.NewMemory(kv.MemoryOptions{Now: c.Now}), Advance: c.Advance}
	})
}
