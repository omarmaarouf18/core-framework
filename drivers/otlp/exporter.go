package otlp

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// Exporter sends spans to an OTLP/HTTP endpoint in the protocol's JSON
// encoding (Content-Type application/json), which OpenTelemetry collectors
// and most tracing backends accept on /v1/traces.
type Exporter struct {
	url     string
	headers map[string]string
	client  *http.Client
}

// NewExporter posts to url (".../v1/traces") with headers on every request.
func NewExporter(url string, headers map[string]string, client *http.Client) *Exporter {
	return &Exporter{url: url, headers: headers, client: client}
}

// ExportSpans implements sdktrace.SpanExporter.
func (e *Exporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	if len(spans) == 0 {
		return nil
	}
	body, err := json.Marshal(encode(spans))
	if err != nil {
		return fmt.Errorf("otlp: encode: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range e.headers {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("otlp: export: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("otlp: export: collector answered %d", resp.StatusCode)
	}
	return nil
}

// Shutdown implements sdktrace.SpanExporter.
func (e *Exporter) Shutdown(context.Context) error { return nil }

// The OTLP/JSON shapes (opentelemetry-proto, JSON mapping): ids are hex,
// 64-bit integers are strings, enums are numbers.
type (
	exportRequest struct {
		ResourceSpans []resourceSpans `json:"resourceSpans"`
	}
	resourceSpans struct {
		Resource   otlpResource `json:"resource"`
		ScopeSpans []scopeSpans `json:"scopeSpans"`
	}
	otlpResource struct {
		Attributes []keyValue `json:"attributes"`
	}
	scopeSpans struct {
		Scope scope  `json:"scope"`
		Spans []span `json:"spans"`
	}
	scope struct {
		Name    string `json:"name"`
		Version string `json:"version,omitempty"`
	}
	span struct {
		TraceID           string     `json:"traceId"`
		SpanID            string     `json:"spanId"`
		ParentSpanID      string     `json:"parentSpanId,omitempty"`
		Name              string     `json:"name"`
		Kind              int        `json:"kind"`
		StartTimeUnixNano string     `json:"startTimeUnixNano"`
		EndTimeUnixNano   string     `json:"endTimeUnixNano"`
		Attributes        []keyValue `json:"attributes,omitempty"`
		Events            []event    `json:"events,omitempty"`
		Links             []link     `json:"links,omitempty"`
		Status            status     `json:"status"`
	}
	event struct {
		TimeUnixNano string     `json:"timeUnixNano"`
		Name         string     `json:"name"`
		Attributes   []keyValue `json:"attributes,omitempty"`
	}
	link struct {
		TraceID    string     `json:"traceId"`
		SpanID     string     `json:"spanId"`
		Attributes []keyValue `json:"attributes,omitempty"`
	}
	status struct {
		Code    int    `json:"code,omitempty"`
		Message string `json:"message,omitempty"`
	}
	keyValue struct {
		Key   string   `json:"key"`
		Value anyValue `json:"value"`
	}
	anyValue struct {
		StringValue *string     `json:"stringValue,omitempty"`
		BoolValue   *bool       `json:"boolValue,omitempty"`
		IntValue    *string     `json:"intValue,omitempty"`
		DoubleValue *float64    `json:"doubleValue,omitempty"`
		ArrayValue  *arrayValue `json:"arrayValue,omitempty"`
	}
	arrayValue struct {
		Values []anyValue `json:"values"`
	}
)

func encode(spans []sdktrace.ReadOnlySpan) exportRequest {
	type scopeKey struct{ res, name, version string }
	var out exportRequest
	resIndex := map[string]int{}
	scopeIndex := map[scopeKey]int{}
	for _, s := range spans {
		resKey := s.Resource().Encoded(attribute.DefaultEncoder())
		ri, ok := resIndex[resKey]
		if !ok {
			ri = len(out.ResourceSpans)
			resIndex[resKey] = ri
			out.ResourceSpans = append(out.ResourceSpans, resourceSpans{Resource: otlpResource{Attributes: attrs(s.Resource().Attributes())}})
		}
		is := s.InstrumentationScope()
		sk := scopeKey{resKey, is.Name, is.Version}
		si, ok := scopeIndex[sk]
		if !ok {
			si = len(out.ResourceSpans[ri].ScopeSpans)
			scopeIndex[sk] = si
			out.ResourceSpans[ri].ScopeSpans = append(out.ResourceSpans[ri].ScopeSpans, scopeSpans{Scope: scope{Name: is.Name, Version: is.Version}})
		}
		out.ResourceSpans[ri].ScopeSpans[si].Spans = append(out.ResourceSpans[ri].ScopeSpans[si].Spans, encodeSpan(s))
	}
	return out
}

func encodeSpan(s sdktrace.ReadOnlySpan) span {
	sc := s.SpanContext()
	tid, sid := sc.TraceID(), sc.SpanID()
	o := span{
		TraceID: hex.EncodeToString(tid[:]), SpanID: hex.EncodeToString(sid[:]),
		Name: s.Name(), Kind: int(s.SpanKind()),
		StartTimeUnixNano: nanos(s.StartTime().UnixNano()), EndTimeUnixNano: nanos(s.EndTime().UnixNano()),
		Attributes: attrs(s.Attributes()),
	}
	if p := s.Parent(); p.IsValid() {
		psid := p.SpanID()
		o.ParentSpanID = hex.EncodeToString(psid[:])
	}
	for _, ev := range s.Events() {
		o.Events = append(o.Events, event{TimeUnixNano: nanos(ev.Time.UnixNano()), Name: ev.Name, Attributes: attrs(ev.Attributes)})
	}
	for _, l := range s.Links() {
		ltid, lsid := l.SpanContext.TraceID(), l.SpanContext.SpanID()
		o.Links = append(o.Links, link{TraceID: hex.EncodeToString(ltid[:]), SpanID: hex.EncodeToString(lsid[:]), Attributes: attrs(l.Attributes)})
	}
	// OTLP: UNSET 0, OK 1, ERROR 2 (otel/codes numbers them differently).
	switch s.Status().Code {
	case codes.Ok:
		o.Status = status{Code: 1}
	case codes.Error:
		o.Status = status{Code: 2, Message: s.Status().Description}
	}
	return o
}

func nanos(n int64) string { return strconv.FormatInt(n, 10) }

func attrs(kvs []attribute.KeyValue) []keyValue {
	out := make([]keyValue, 0, len(kvs))
	for _, kv := range kvs {
		out = append(out, keyValue{Key: string(kv.Key), Value: value(kv.Value)})
	}
	return out
}

func value(v attribute.Value) anyValue {
	switch v.Type() {
	case attribute.BOOL:
		b := v.AsBool()
		return anyValue{BoolValue: &b}
	case attribute.INT64:
		s := strconv.FormatInt(v.AsInt64(), 10)
		return anyValue{IntValue: &s}
	case attribute.FLOAT64:
		f := v.AsFloat64()
		return anyValue{DoubleValue: &f}
	case attribute.BOOLSLICE:
		var vals []anyValue
		for _, b := range v.AsBoolSlice() {
			vals = append(vals, value(attribute.BoolValue(b)))
		}
		return anyValue{ArrayValue: &arrayValue{Values: vals}}
	case attribute.INT64SLICE:
		var vals []anyValue
		for _, n := range v.AsInt64Slice() {
			vals = append(vals, value(attribute.Int64Value(n)))
		}
		return anyValue{ArrayValue: &arrayValue{Values: vals}}
	case attribute.FLOAT64SLICE:
		var vals []anyValue
		for _, f := range v.AsFloat64Slice() {
			vals = append(vals, value(attribute.Float64Value(f)))
		}
		return anyValue{ArrayValue: &arrayValue{Values: vals}}
	case attribute.STRINGSLICE:
		var vals []anyValue
		for _, s := range v.AsStringSlice() {
			vals = append(vals, value(attribute.StringValue(s)))
		}
		return anyValue{ArrayValue: &arrayValue{Values: vals}}
	default:
		s := v.Emit()
		return anyValue{StringValue: &s}
	}
}
