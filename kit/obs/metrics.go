// Package obs is the observability toolkit: Prometheus-format metrics,
// OpenTelemetry trace propagation, and liveness/readiness probes.
//
// Metrics are implemented in-package (counters and histograms with labels,
// rendered in the Prometheus text format) so every service can expose
// /metrics without extra dependencies.
package obs

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Registry holds metric families and renders them.
type Registry struct {
	mu       sync.RWMutex
	families map[string]family
	order    []string
}

type family interface {
	write(w io.Writer)
}

// NewRegistry builds an empty registry.
func NewRegistry() *Registry { return &Registry{families: map[string]family{}} }

// Default is the process-wide registry used by the kit's built-in metrics.
var Default = NewRegistry()

func (r *Registry) register(name string, f family) family {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.families[name]; ok {
		return existing
	}
	r.families[name] = f
	r.order = append(r.order, name)
	return f
}

// Handler serves the registry in the Prometheus text exposition format.
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		r.Render(w)
	})
}

// Render writes every family in the Prometheus text format.
func (r *Registry) Render(w io.Writer) {
	r.mu.RLock()
	names := append([]string(nil), r.order...)
	fams := make([]family, len(names))
	for i, n := range names {
		fams[i] = r.families[n]
	}
	r.mu.RUnlock()
	for _, f := range fams {
		f.write(w)
	}
}

// labelKey joins label values; values cannot contain \xff.
func labelKey(values []string) string { return strings.Join(values, "\xff") }

func renderLabels(names, values []string, extra ...string) string {
	if len(names) == 0 && len(extra) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, n := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(n)
		b.WriteString(`="`)
		b.WriteString(escape(values[i]))
		b.WriteByte('"')
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		b.WriteString(extra[i])
		b.WriteString(`="`)
		b.WriteString(extra[i+1])
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func escape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

func formatFloat(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "+Inf"
	case math.IsInf(f, -1):
		return "-Inf"
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// CounterVec is a monotonically increasing counter with labels.
type CounterVec struct {
	name, help string
	labels     []string
	mu         sync.RWMutex
	series     map[string]*counterSeries
}

type counterSeries struct {
	values []string
	bits   atomic.Uint64
}

// NewCounter registers (or returns the existing) counter family name.
func (r *Registry) NewCounter(name, help string, labels ...string) *CounterVec {
	c := &CounterVec{name: name, help: help, labels: labels, series: map[string]*counterSeries{}}
	return r.register(name, c).(*CounterVec)
}

// Add increases the series for values by v (v must be >= 0).
func (c *CounterVec) Add(v float64, values ...string) {
	if v < 0 || len(values) != len(c.labels) {
		return
	}
	s := c.get(values)
	for {
		old := s.bits.Load()
		if s.bits.CompareAndSwap(old, math.Float64bits(math.Float64frombits(old)+v)) {
			return
		}
	}
}

// Inc adds 1.
func (c *CounterVec) Inc(values ...string) { c.Add(1, values...) }

// Value returns the current value of a series (tests).
func (c *CounterVec) Value(values ...string) float64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if s, ok := c.series[labelKey(values)]; ok {
		return math.Float64frombits(s.bits.Load())
	}
	return 0
}

func (c *CounterVec) get(values []string) *counterSeries {
	k := labelKey(values)
	c.mu.RLock()
	s, ok := c.series[k]
	c.mu.RUnlock()
	if ok {
		return s
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok = c.series[k]; !ok {
		s = &counterSeries{values: append([]string(nil), values...)}
		c.series[k] = s
	}
	return s
}

func (c *CounterVec) write(w io.Writer) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", c.name, c.help, c.name)
	c.mu.RLock()
	keys := sortedKeys(c.series)
	for _, k := range keys {
		s := c.series[k]
		fmt.Fprintf(w, "%s%s %s\n", c.name, renderLabels(c.labels, s.values), formatFloat(math.Float64frombits(s.bits.Load())))
	}
	c.mu.RUnlock()
}

// GaugeVec is a value that can go up and down.
type GaugeVec struct {
	name, help string
	labels     []string
	mu         sync.RWMutex
	series     map[string]*counterSeries
}

// NewGauge registers (or returns the existing) gauge family name.
func (r *Registry) NewGauge(name, help string, labels ...string) *GaugeVec {
	g := &GaugeVec{name: name, help: help, labels: labels, series: map[string]*counterSeries{}}
	return r.register(name, g).(*GaugeVec)
}

// Set sets the series for values to v.
func (g *GaugeVec) Set(v float64, values ...string) {
	if len(values) != len(g.labels) {
		return
	}
	g.get(values).bits.Store(math.Float64bits(v))
}

// Add adds v (may be negative).
func (g *GaugeVec) Add(v float64, values ...string) {
	if len(values) != len(g.labels) {
		return
	}
	s := g.get(values)
	for {
		old := s.bits.Load()
		if s.bits.CompareAndSwap(old, math.Float64bits(math.Float64frombits(old)+v)) {
			return
		}
	}
}

func (g *GaugeVec) get(values []string) *counterSeries {
	k := labelKey(values)
	g.mu.RLock()
	s, ok := g.series[k]
	g.mu.RUnlock()
	if ok {
		return s
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if s, ok = g.series[k]; !ok {
		s = &counterSeries{values: append([]string(nil), values...)}
		g.series[k] = s
	}
	return s
}

func (g *GaugeVec) write(w io.Writer) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n", g.name, g.help, g.name)
	g.mu.RLock()
	for _, k := range sortedKeys(g.series) {
		s := g.series[k]
		fmt.Fprintf(w, "%s%s %s\n", g.name, renderLabels(g.labels, s.values), formatFloat(math.Float64frombits(s.bits.Load())))
	}
	g.mu.RUnlock()
}

// DefaultBuckets suit request latencies in seconds.
var DefaultBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// HistogramVec counts observations into cumulative buckets.
type HistogramVec struct {
	name, help string
	labels     []string
	buckets    []float64
	mu         sync.RWMutex
	series     map[string]*histSeries
}

type histSeries struct {
	values []string
	mu     sync.Mutex
	counts []uint64
	sum    float64
	count  uint64
}

// NewHistogram registers (or returns the existing) histogram family name.
// nil buckets means DefaultBuckets.
func (r *Registry) NewHistogram(name, help string, buckets []float64, labels ...string) *HistogramVec {
	if len(buckets) == 0 {
		buckets = DefaultBuckets
	}
	b := append([]float64(nil), buckets...)
	sort.Float64s(b)
	h := &HistogramVec{name: name, help: help, labels: labels, buckets: b, series: map[string]*histSeries{}}
	return r.register(name, h).(*HistogramVec)
}

// Observe records v for the series values.
func (h *HistogramVec) Observe(v float64, values ...string) {
	if len(values) != len(h.labels) {
		return
	}
	k := labelKey(values)
	h.mu.RLock()
	s, ok := h.series[k]
	h.mu.RUnlock()
	if !ok {
		h.mu.Lock()
		if s, ok = h.series[k]; !ok {
			s = &histSeries{values: append([]string(nil), values...), counts: make([]uint64, len(h.buckets))}
			h.series[k] = s
		}
		h.mu.Unlock()
	}
	s.mu.Lock()
	for i, ub := range h.buckets {
		if v <= ub {
			s.counts[i]++
		}
	}
	s.sum += v
	s.count++
	s.mu.Unlock()
}

// Count returns how many observations a series has (tests).
func (h *HistogramVec) Count(values ...string) uint64 {
	h.mu.RLock()
	s, ok := h.series[labelKey(values)]
	h.mu.RUnlock()
	if !ok {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.count
}

func (h *HistogramVec) write(w io.Writer) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s histogram\n", h.name, h.help, h.name)
	h.mu.RLock()
	for _, k := range sortedKeys(h.series) {
		s := h.series[k]
		s.mu.Lock()
		for i, ub := range h.buckets {
			fmt.Fprintf(w, "%s_bucket%s %d\n", h.name, renderLabels(h.labels, s.values, "le", formatFloat(ub)), s.counts[i])
		}
		fmt.Fprintf(w, "%s_bucket%s %d\n", h.name, renderLabels(h.labels, s.values, "le", "+Inf"), s.count)
		fmt.Fprintf(w, "%s_sum%s %s\n", h.name, renderLabels(h.labels, s.values), formatFloat(s.sum))
		fmt.Fprintf(w, "%s_count%s %d\n", h.name, renderLabels(h.labels, s.values), s.count)
		s.mu.Unlock()
	}
	h.mu.RUnlock()
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
