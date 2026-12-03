package bus_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omarmaarouf18/weft/kit/bus"
	"github.com/omarmaarouf18/weft/kit/bus/bustest"
	"github.com/omarmaarouf18/weft/kit/obs"
)

// The wrapper keeps the bus semantics: it passes the conformance suite.
func TestInstrumentedConformance(t *testing.T) {
	bustest.Run(t, func(t *testing.T) (bus.Bus, bus.Bus) {
		b := bus.Instrument(bus.NewMemory(), obs.NewRegistry(), "svc")
		return b, b
	})
}

func TestInstrumentCountsOutcomes(t *testing.T) {
	reg := obs.NewRegistry()
	b := bus.Instrument(bus.NewMemory(), reg, "billing")
	defer b.Close()
	if _, ok := bus.Unwrap(b).(*bus.Memory); !ok {
		t.Fatal("Unwrap must return the implementation")
	}
	if bus.Instrument(b, reg, "billing") != b {
		t.Fatal("instrumenting twice must not double-count")
	}
	ctx := context.Background()
	var calls atomic.Int32
	err := b.Subscribe(ctx, "jobs", "workers", func(_ context.Context, m bus.Message) error {
		calls.Add(1)
		switch string(m.Data) {
		case "flaky":
			if m.Attempt == 1 {
				return errors.New("transient")
			}
		case "bad":
			return bus.Permanent(errors.New("malformed"))
		}
		return nil
	}, bus.ClaimIdle(50*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"fine", "flaky", "bad"} {
		if _, err := b.Publish(ctx, "jobs", []byte(p)); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = b.Publish(ctx, "bad topic", nil)
	deadline := time.Now().Add(5 * time.Second)
	for calls.Load() < 4 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)

	var out strings.Builder
	reg.Render(&out)
	for _, want := range []string{
		`bus_published_total{service="billing",topic="jobs",result="ok"} 3`,
		`bus_published_total{service="billing",topic="bad topic",result="error"} 1`,
		`bus_handled_total{service="billing",topic="jobs",group="workers",outcome="ok"} 2`,
		`bus_handled_total{service="billing",topic="jobs",group="workers",outcome="retry"} 1`,
		`bus_handled_total{service="billing",topic="jobs",group="workers",outcome="dead_letter"} 1`,
		`bus_handler_duration_seconds_count{service="billing",topic="jobs",group="workers"} 4`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("metrics lack %s\n%s", want, out.String())
		}
	}
}
