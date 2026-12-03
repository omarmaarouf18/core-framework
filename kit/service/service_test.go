package service

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/omarmaarouf18/core-framework/kit/bus"
	"github.com/omarmaarouf18/core-framework/kit/httpx"
	"github.com/omarmaarouf18/core-framework/kit/obs"
	"google.golang.org/grpc/health/grpc_health_v1"

	"github.com/omarmaarouf18/core-framework/kit/grpcx"
)

// local turns a wildcard listen address into a loopback one.
func local(addr string) string {
	_, port, _ := net.SplitHostPort(addr)
	return "127.0.0.1:" + port
}

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func newTestService(t *testing.T, extra map[string]string) *Service {
	t.Helper()
	m := map[string]string{"APP_ENV": "test", "PORT": "0", "GRPC_PORT": "0"}
	for k, v := range extra {
		m[k] = v
	}
	s, err := New("orders", WithGetenv(envOf(m)), WithRegistry(obs.NewRegistry()))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func get(t *testing.T, url string, hdr ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestServiceServesRoutesProbesAndMetrics(t *testing.T) {
	s := newTestService(t, nil)
	s.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, 200, map[string]string{"id": r.PathValue("id"), "rid": httpx.RequestIDFrom(r.Context())})
	})
	s.HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) { panic("kaboom") })
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	base := "http://" + local(s.Addr())

	resp, body := get(t, base+"/orders/42", "X-Request-ID", "abc-123")
	if resp.StatusCode != 200 || !strings.Contains(body, `"id":"42"`) || !strings.Contains(body, `"rid":"abc-123"`) {
		t.Fatalf("route: %d %s", resp.StatusCode, body)
	}
	if resp.Header.Get("X-Request-ID") != "abc-123" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers: %v", resp.Header)
	}

	resp, body = get(t, base+"/boom")
	if resp.StatusCode != 500 || strings.Contains(body, "kaboom") {
		t.Fatalf("panic must become a sanitized 500: %d %s", resp.StatusCode, body)
	}

	if resp, _ = get(t, base+"/healthz"); resp.StatusCode != 200 {
		t.Fatalf("healthz %d", resp.StatusCode)
	}
	if resp, _ = get(t, base+"/readyz"); resp.StatusCode != 200 {
		t.Fatalf("readyz %d", resp.StatusCode)
	}
	_, body = get(t, base+"/metrics")
	if !strings.Contains(body, `http_requests_total{service="orders",route="GET /orders/{id}",method="GET",code="2xx"} 1`) {
		t.Fatalf("metrics missing route series:\n%s", body)
	}
	if !strings.Contains(body, `code="5xx"`) {
		t.Fatalf("metrics missing 5xx series:\n%s", body)
	}
}

func TestReadinessFailsWhileDraining(t *testing.T) {
	s := newTestService(t, nil)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	base := "http://" + local(s.Addr())
	s.Health.Drain()
	resp, body := get(t, base+"/readyz")
	if resp.StatusCode != 503 || !strings.Contains(body, "draining") {
		t.Fatalf("readyz while draining: %d %s", resp.StatusCode, body)
	}
	_ = s.Shutdown(context.Background())
}

func TestBodyLimit(t *testing.T) {
	s := newTestService(t, nil)
	s.HandleFunc("POST /echo", func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(204)
	})
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	resp, err := http.Post("http://"+local(s.Addr())+"/echo", "text/plain", strings.NewReader(strings.Repeat("x", 2<<20)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("2 MiB body: status %d, want 413", resp.StatusCode)
	}
}

func TestProductionRefusesUnsafeConfig(t *testing.T) {
	_, err := New("orders", WithGetenv(envOf(map[string]string{
		"APP_ENV": "production", "INTERNAL_SERVICE_TOKEN": "short",
	})), RequireMongo(), RequireRedis(), WithRegistry(obs.NewRegistry()))
	if err == nil {
		t.Fatal("expected configuration errors")
	}
	msg := err.Error()
	for _, want := range []string{"MONGO_URI", "REDIS_URI", "INTERNAL_SERVICE_TOKEN", "mutual TLS"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error does not mention %s:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "short") {
		t.Error("error leaks the secret value")
	}
}

func TestBusOverRedisAndShutdownOrder(t *testing.T) {
	mr := miniredis.RunT(t)
	s := newTestService(t, map[string]string{"REDIS_URI": "redis://" + mr.Addr()})
	if _, ok := s.Bus.(*bus.Redis); !ok {
		t.Fatalf("bus is %T, want *bus.Redis", s.Bus)
	}
	var got atomic.Value
	if err := s.Subscribe("orders.created", func(_ context.Context, m bus.Message) error {
		got.Store(string(m.Data))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var closed atomic.Bool
	s.OnShutdown(func(context.Context) error { closed.Store(true); return nil })
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(context.Background(), "orders.created", map[string]string{"id": "o1"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for got.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if v, _ := got.Load().(string); v != `{"id":"o1"}` {
		t.Fatalf("received %q", v)
	}
	resp, body := get(t, "http://"+local(s.Addr())+"/readyz")
	var rd struct{ Checks map[string]string }
	_ = json.Unmarshal([]byte(body), &rd)
	if resp.StatusCode != 200 || rd.Checks["redis"] != "ok" {
		t.Fatalf("readyz with redis: %d %s", resp.StatusCode, body)
	}
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !closed.Load() {
		t.Fatal("OnShutdown hook did not run")
	}
}

func TestGRPCServerStartsWhenUsed(t *testing.T) {
	s := newTestService(t, map[string]string{"INTERNAL_SERVICE_TOKEN": "tok"})
	s.GRPC()
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	conn, err := grpcx.Dial(local(s.GRPCAddr()), grpcx.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	res, err := grpc_health_v1.NewHealthClient(conn).Check(context.Background(), &grpc_health_v1.HealthCheckRequest{})
	if err != nil || res.Status != grpc_health_v1.HealthCheckResponse_SERVING {
		t.Fatalf("health: %v %v", res, err)
	}
}

func TestClientReadsTargetURLFromEnv(t *testing.T) {
	s := newTestService(t, map[string]string{"USER_SERVICE_URL": "http://users:8080"})
	if _, err := s.Client("user-service"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Client("billing"); err == nil || !strings.Contains(err.Error(), "BILLING_URL") {
		t.Fatalf("missing target error = %v", err)
	}
}

func TestBehindGateway(t *testing.T) {
	_, err := New("orders", WithGetenv(envOf(map[string]string{"APP_ENV": "production"})), BehindGateway(), WithRegistry(obs.NewRegistry()))
	if err == nil || !strings.Contains(err.Error(), "GATEWAY_SECRET is required") || !strings.Contains(err.Error(), "INTERNAL_SERVICE_TOKEN is required") {
		t.Fatalf("production without gateway secrets: %v", err)
	}
	s, err := New("orders", WithGetenv(envOf(map[string]string{
		"APP_ENV": "test", "PORT": "0", "GATEWAY_SECRET": "gw-secret-gw-secret-gw-secret-0001",
	})), BehindGateway(), WithRegistry(obs.NewRegistry()))
	if err != nil {
		t.Fatal(err)
	}
	s.HandleFunc("GET /orders", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	s.HandleFunc("GET /internal/ping", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	base := "http://" + local(s.Addr())
	if r, _ := get(t, base+"/orders"); r.StatusCode != 401 {
		t.Fatalf("direct call bypassing the gateway: %d", r.StatusCode)
	}
	if r, _ := get(t, base+"/orders", "X-Gateway-Secret", "gw-secret-gw-secret-gw-secret-0001"); r.StatusCode != 200 {
		t.Fatalf("through the gateway: %d", r.StatusCode)
	}
	if r, _ := get(t, base+"/internal/ping"); r.StatusCode != 200 {
		t.Fatalf("/internal/ is guarded by the internal token, not the gateway: %d", r.StatusCode)
	}
	if r, _ := get(t, base+"/healthz"); r.StatusCode != 200 {
		t.Fatalf("probes stay reachable: %d", r.StatusCode)
	}
}

func TestPublicListenerKeepsMetricsInternal(t *testing.T) {
	s, err := New("gateway", WithGetenv(envOf(map[string]string{"APP_ENV": "test", "PORT": "0", "ADMIN_PORT": "0"})), PublicListener(), WithRegistry(obs.NewRegistry()))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	pub, admin := "http://"+local(s.Addr()), "http://"+local(s.AdminAddr())
	for _, p := range []string{"/metrics", "/readyz"} {
		if r, _ := get(t, pub+p); r.StatusCode == 200 {
			t.Fatalf("public %s must not be served", p)
		}
		if r, _ := get(t, admin+p); r.StatusCode != 200 {
			t.Fatalf("admin %s: %d", p, r.StatusCode)
		}
	}
	if r, _ := get(t, pub+"/healthz"); r.StatusCode != 200 {
		t.Fatal("public liveness probe")
	}
}

func TestSlowHeadersAreCut(t *testing.T) {
	s := newTestService(t, nil)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	conn, err := net.Dial("tcp", local(s.Addr()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("GET /healthz HTTP/1.1\r\nHost: x\r\n"))
	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	buf := make([]byte, 64)
	start := time.Now()
	_, err = conn.Read(buf)
	if err == nil && time.Since(start) > 7*time.Second {
		t.Fatal("server kept a half-sent request open")
	}
	if time.Since(start) > 7*time.Second {
		t.Fatal("ReadHeaderTimeout did not close the connection")
	}
}

func TestProbeRejectsBadPort(t *testing.T) {
	t.Setenv("PORT", "8080/../../evil")
	if probe() != 1 {
		t.Fatal("a non-numeric PORT must fail the health check")
	}
}
