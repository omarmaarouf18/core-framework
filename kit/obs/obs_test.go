package obs

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPrometheusText(t *testing.T) {
	r := NewRegistry()
	c := r.NewCounter("jobs_total", "Jobs.", "kind")
	c.Inc("a")
	c.Add(2, "a")
	c.Inc(`we"ird`)
	h := r.NewHistogram("lat_seconds", "Latency.", []float64{0.1, 1}, "op")
	h.Observe(0.05, "x")
	h.Observe(0.5, "x")
	h.Observe(5, "x")
	var sb strings.Builder
	r.Render(&sb)
	out := sb.String()
	for _, want := range []string{
		"# TYPE jobs_total counter",
		`jobs_total{kind="a"} 3`,
		`jobs_total{kind="we\"ird"} 1`,
		`lat_seconds_bucket{op="x",le="0.1"} 1`,
		`lat_seconds_bucket{op="x",le="1"} 2`,
		`lat_seconds_bucket{op="x",le="+Inf"} 3`,
		`lat_seconds_count{op="x"} 3`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if r.NewCounter("jobs_total", "dup", "kind") != c {
		t.Fatal("re-registering returns the existing family")
	}
}

func TestReadiness(t *testing.T) {
	h := NewHealth(50 * time.Millisecond)
	h.Add("db", func(context.Context) error { return nil })
	srv := httptest.NewServer(h.Ready())
	defer srv.Close()
	if resp, _ := http.Get(srv.URL); resp.StatusCode != 200 {
		t.Fatalf("all ok: %d", resp.StatusCode)
	}
	h.Add("cache", func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	h.Add("queue", func(context.Context) error { return errors.New("secret-host:6379 refused") })
	res := h.Run(context.Background())
	if res["cache"] != "timeout" || res["queue"] != "failed" || res["db"] != "ok" {
		t.Fatalf("results = %v", res)
	}
	resp, _ := http.Get(srv.URL)
	if resp.StatusCode != 503 {
		t.Fatalf("failing check: %d", resp.StatusCode)
	}
}

func TestMiddlewareKeepsHijackAndFlush(t *testing.T) {
	m := NewHTTPMetrics(NewRegistry())
	var hijack, flush bool
	h := m.Middleware("svc")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hijack = w.(http.Hijacker)
		_, flush = w.(http.Flusher)
		w.WriteHeader(204)
	}))
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !hijack || !flush {
		t.Fatalf("wrapped writer lost interfaces: hijack=%v flush=%v", hijack, flush)
	}
}
