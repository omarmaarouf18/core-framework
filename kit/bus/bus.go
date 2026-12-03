// Package bus is asynchronous messaging between services.
//
// A topic is an append-only stream. Every consumer group gets each message
// once; inside a group, messages are spread over its instances. A handler
// error leaves the message pending, so it is redelivered (to any instance of
// the group) after the claim timeout; after MaxDeliveries attempts, or at
// once when the handler returns Permanent(err), the message is moved to the
// topic's dead-letter stream. Delivery is therefore at least once: handlers
// must be idempotent (use Message.ID or a business key to deduplicate).
//
// Two implementations share these semantics: Redis Streams (production) and
// an in-process bus (dev and tests).
package bus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

// Message is one delivered event.
type Message struct {
	ID          string
	Topic       string
	Key         string
	Data        []byte
	Headers     map[string]string
	PublishedAt time.Time
	// Attempt is 1 on first delivery and grows with each redelivery.
	Attempt int
}

// Handler processes one message. Returning nil acknowledges it.
type Handler func(ctx context.Context, m Message) error

// Bus publishes and consumes messages.
type Bus interface {
	// Publish appends data to topic and returns the message id.
	Publish(ctx context.Context, topic string, data []byte, opts ...PublishOption) (string, error)
	// Subscribe starts consuming topic as a member of group. It returns once
	// the group exists; consumption runs until ctx is cancelled or the bus
	// is closed.
	Subscribe(ctx context.Context, topic, group string, h Handler, opts ...SubscribeOption) error
	// DeadLetters returns up to n messages from topic's dead-letter stream,
	// oldest first.
	DeadLetters(ctx context.Context, topic string, n int) ([]DeadLetter, error)
	// Close stops all consumers and waits for in-flight handlers.
	Close() error
}

// DeadLetter is a message that exhausted its deliveries.
type DeadLetter struct {
	Message
	Group  string
	Reason string
}

// PublishOption configures one Publish call.
type PublishOption func(*publishOptions)

type publishOptions struct {
	key     string
	headers map[string]string
}

// WithKey sets a business key (for example an order id) for deduplication
// and logging.
func WithKey(k string) PublishOption { return func(o *publishOptions) { o.key = k } }

// WithHeader adds one header to the message.
func WithHeader(k, v string) PublishOption {
	return func(o *publishOptions) {
		if o.headers == nil {
			o.headers = map[string]string{}
		}
		o.headers[k] = v
	}
}

// SubscribeOption configures one subscription.
type SubscribeOption func(*subscribeOptions)

type subscribeOptions struct {
	concurrency   int
	maxDeliveries int
	claimIdle     time.Duration
	block         time.Duration
	fromStart     bool
	handlerTO     time.Duration
}

func defaultSubscribeOptions() subscribeOptions {
	return subscribeOptions{concurrency: 1, maxDeliveries: 5, claimIdle: 30 * time.Second, block: 2 * time.Second, handlerTO: time.Minute}
}

// Concurrency sets how many handlers run in parallel in this instance (default 1).
func Concurrency(n int) SubscribeOption {
	return func(o *subscribeOptions) {
		if n > 0 {
			o.concurrency = n
		}
	}
}

// MaxDeliveries sets how many attempts a message gets before it is
// dead-lettered (default 5).
func MaxDeliveries(n int) SubscribeOption {
	return func(o *subscribeOptions) {
		if n > 0 {
			o.maxDeliveries = n
		}
	}
}

// ClaimIdle sets how long a failed or abandoned message waits before it is
// redelivered (default 30s). It also bounds how long a crashed instance's
// messages stay stuck.
func ClaimIdle(d time.Duration) SubscribeOption {
	return func(o *subscribeOptions) {
		if d > 0 {
			o.claimIdle = d
		}
	}
}

// HandlerTimeout bounds one handler call (default 1m).
func HandlerTimeout(d time.Duration) SubscribeOption {
	return func(o *subscribeOptions) {
		if d > 0 {
			o.handlerTO = d
		}
	}
}

// FromStart makes a new group start at the oldest retained message instead
// of only receiving messages published after it was created.
func FromStart() SubscribeOption { return func(o *subscribeOptions) { o.fromStart = true } }

type permanentError struct{ err error }

func (p permanentError) Error() string { return p.err.Error() }
func (p permanentError) Unwrap() error { return p.err }

// Permanent marks a handler error as not worth retrying (malformed payload,
// unknown entity, ...): the message goes straight to the dead-letter stream.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// IsPermanent reports whether err was wrapped with Permanent.
func IsPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}

// PublishJSON marshals v and publishes it.
func PublishJSON[T any](ctx context.Context, b Bus, topic string, v T, opts ...PublishOption) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("bus: marshal %s: %w", topic, err)
	}
	return b.Publish(ctx, topic, data, opts...)
}

// SubscribeJSON decodes each message into T before calling h. A payload that
// does not decode is dead-lettered without retries.
func SubscribeJSON[T any](ctx context.Context, b Bus, topic, group string, h func(context.Context, T, Message) error, opts ...SubscribeOption) error {
	return b.Subscribe(ctx, topic, group, func(ctx context.Context, m Message) error {
		var v T
		if err := json.Unmarshal(m.Data, &v); err != nil {
			return Permanent(fmt.Errorf("bus: decode %s: %w", topic, err))
		}
		return h(ctx, v, m)
	}, opts...)
}

// propagator carries trace context and baggage through message headers.
func propagator() propagation.TextMapPropagator {
	p := otel.GetTextMapPropagator()
	if len(p.Fields()) == 0 {
		return propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
	}
	return p
}

func injectHeaders(ctx context.Context, h map[string]string) map[string]string {
	if h == nil {
		h = map[string]string{}
	}
	propagator().Inject(ctx, propagation.MapCarrier(h))
	return h
}

func extractContext(ctx context.Context, h map[string]string) context.Context {
	if len(h) == 0 {
		return ctx
	}
	return propagator().Extract(ctx, propagation.MapCarrier(h))
}

func validName(kind, s string) error {
	if s == "" {
		return fmt.Errorf("bus: %s is required", kind)
	}
	for _, c := range s {
		if !(c == '.' || c == '-' || c == '_' || c == ':' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return fmt.Errorf("bus: %s %q may contain only letters, digits and . - _ :", kind, s)
		}
	}
	return nil
}
