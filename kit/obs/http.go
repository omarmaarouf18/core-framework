package obs

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"strconv"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

// Setup installs the W3C trace-context and baggage propagators so trace ids
// flow through HTTP, gRPC and bus messages. Exporting spans needs a
// TracerProvider (otel.SetTracerProvider), which a deployment plugs in; with
// none installed, spans are no-ops but ids are still propagated.
func Setup() {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
}

// HTTPMetrics are the RED metrics recorded for every HTTP request.
type HTTPMetrics struct {
	requests *CounterVec
	duration *HistogramVec
	inflight *GaugeVec
}

// NewHTTPMetrics registers the HTTP metric families in r.
func NewHTTPMetrics(r *Registry) *HTTPMetrics {
	return &HTTPMetrics{
		requests: r.NewCounter("http_requests_total", "HTTP requests by service, route, method and status class.", "service", "route", "method", "code"),
		duration: r.NewHistogram("http_request_duration_seconds", "HTTP request latency.", nil, "service", "route", "method"),
		inflight: r.NewGauge("http_requests_in_flight", "HTTP requests being served.", "service"),
	}
}

// Requests exposes the request counter (tests and custom dashboards).
func (m *HTTPMetrics) Requests() *CounterVec { return m.requests }

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// Flush keeps streaming (SSE) working through the wrapper.
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack keeps WebSocket upgrades working through the wrapper.
func (s *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := s.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("obs: underlying ResponseWriter does not support hijacking")
	}
	if s.status == 0 {
		s.status = http.StatusSwitchingProtocols
	}
	return h.Hijack()
}

// Unwrap lets http.ResponseController reach the original writer (hijack for
// websockets, deadlines).
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Middleware records metrics and starts a server span per request. The route
// label uses the matched ServeMux pattern (never the raw path, which would
// explode cardinality); unmatched requests are labelled "unmatched".
func (m *HTTPMetrics) Middleware(service string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		measured := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			m.inflight.Add(1, service)
			sw := &statusWriter{ResponseWriter: w}
			defer func() {
				m.inflight.Add(-1, service)
				route := r.Pattern
				if route == "" {
					route = "unmatched"
				}
				code := sw.status
				if code == 0 {
					code = http.StatusOK
				}
				m.requests.Inc(service, route, r.Method, strconv.Itoa(code/100)+"xx")
				m.duration.Observe(time.Since(start).Seconds(), service, route, r.Method)
			}()
			next.ServeHTTP(sw, r)
		})
		return otelhttp.NewHandler(measured, service,
			otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
				if r.Pattern != "" {
					return r.Pattern
				}
				return r.Method
			}))
	}
}

// Transport wraps an outbound RoundTripper so client spans are created and
// the trace context is injected into every request.
func Transport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return otelhttp.NewTransport(base)
}
