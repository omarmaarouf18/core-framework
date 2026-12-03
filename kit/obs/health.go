package obs

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Check reports whether one dependency is usable.
type Check func(ctx context.Context) error

// Health serves the two probes orchestrators use:
//
//	/healthz  liveness: the process is up (200 unless it is shutting down)
//	/readyz   readiness: every registered check passes within its timeout
type Health struct {
	mu       sync.RWMutex
	checks   map[string]Check
	timeout  time.Duration
	draining atomic.Bool
}

// NewHealth builds a Health whose checks each get timeout (default 2s).
func NewHealth(timeout time.Duration) *Health {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &Health{checks: map[string]Check{}, timeout: timeout}
}

// Add registers a readiness check.
func (h *Health) Add(name string, c Check) {
	h.mu.Lock()
	h.checks[name] = c
	h.mu.Unlock()
}

// Drain marks the instance as going away: readiness fails at once so load
// balancers stop sending traffic while in-flight requests finish.
func (h *Health) Drain() { h.draining.Store(true) }

// Live is the liveness handler.
func (h *Health) Live() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeStatus(w, http.StatusOK, map[string]any{"status": "ok"})
	})
}

// Ready is the readiness handler.
func (h *Health) Ready() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.draining.Load() {
			writeStatus(w, http.StatusServiceUnavailable, map[string]any{"status": "draining"})
			return
		}
		results := h.Run(r.Context())
		status, code := "ok", http.StatusOK
		for _, v := range results {
			if v != "ok" {
				status, code = "unavailable", http.StatusServiceUnavailable
				break
			}
		}
		writeStatus(w, code, map[string]any{"status": status, "checks": results})
	})
}

// Run executes every check concurrently and returns "ok" or a short failure
// reason per check. Error text is not returned to callers (it can contain
// hostnames); it is reduced to "failed" or "timeout".
func (h *Health) Run(ctx context.Context) map[string]string {
	h.mu.RLock()
	names := make([]string, 0, len(h.checks))
	for n := range h.checks {
		names = append(names, n)
	}
	sort.Strings(names)
	checks := make([]Check, len(names))
	for i, n := range names {
		checks[i] = h.checks[n]
	}
	h.mu.RUnlock()

	out := make(map[string]string, len(names))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := range names {
		wg.Add(1)
		go func(name string, c Check) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, h.timeout)
			defer cancel()
			res := "ok"
			if err := c(cctx); err != nil {
				res = "failed"
				if cctx.Err() == context.DeadlineExceeded {
					res = "timeout"
				}
			}
			mu.Lock()
			out[name] = res
			mu.Unlock()
		}(names[i], checks[i])
	}
	wg.Wait()
	return out
}

func writeStatus(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
