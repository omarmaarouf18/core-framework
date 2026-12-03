// Package pubsub broadcasts short-lived notices to every running instance:
// WebSocket fan-out, "this account was suspended", cache invalidation.
//
// Unlike package bus, delivery is at most once and nothing is stored: a
// subscriber that is not listening when a message is published never sees
// it. Use bus for anything that must not be lost.
//
// The core ships an in-process implementation. Drivers provide shared ones
// (drivers/redis). Every implementation passes pubsubtest.Run.
package pubsub

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// Handler receives one message and the channel it was published on. It
// runs on the subscription's own goroutine, one message at a time, and
// must not block for long.
type Handler func(channel string, msg []byte)

// Publisher sends messages. Packages that only announce events (jwt
// revocations) depend on this half alone.
type Publisher interface {
	// Publish sends msg to the subscribers of channel on every instance,
	// including subscribers in this process.
	Publish(ctx context.Context, channel string, msg []byte) error
}

// PubSub publishes and subscribes.
type PubSub interface {
	Publisher
	// Subscribe calls h for every message published on one of channels
	// until ctx is cancelled or the subscription is closed. A channel
	// ending in "*" matches every channel with that prefix. Subscribe
	// returns once the subscription is active: a message published after
	// it returns is delivered.
	Subscribe(ctx context.Context, h Handler, channels ...string) (Subscription, error)
}

// Subscription is an active Subscribe.
type Subscription interface {
	// Close stops delivery and waits until h is no longer running.
	// It is safe to call more than once.
	Close() error
}

// ErrNoChannels is returned by Subscribe without channels.
var ErrNoChannels = errors.New("pubsub: no channels")

// Match reports whether channel is selected by pattern (exact, or a prefix
// when pattern ends in "*"). Drivers without native patterns use it.
func Match(pattern, channel string) bool {
	if p, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(channel, p)
	}
	return pattern == channel
}

// Memory is an in-process PubSub. Each subscription has its own queue of
// QueueSize messages; when a slow handler lets it fill up, new messages for
// that subscription are dropped (at most once, as with any driver).
type Memory struct {
	mu   sync.RWMutex
	subs map[*memSub]struct{}
	size int
}

// MemoryOptions configures NewMemory.
type MemoryOptions struct {
	// QueueSize is the per-subscription buffer (default 1024).
	QueueSize int
}

// NewMemory returns an in-process PubSub.
func NewMemory(o MemoryOptions) *Memory {
	if o.QueueSize <= 0 {
		o.QueueSize = 1024
	}
	return &Memory{subs: map[*memSub]struct{}{}, size: o.QueueSize}
}

type memMsg struct {
	channel string
	data    []byte
}

type memSub struct {
	patterns []string
	queue    chan memMsg
	stop     chan struct{}
	done     chan struct{}
	once     sync.Once
	owner    *Memory
}

// Publish implements Publisher.
func (m *Memory) Publish(_ context.Context, channel string, msg []byte) error {
	if channel == "" {
		return errors.New("pubsub: empty channel")
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for s := range m.subs {
		for _, p := range s.patterns {
			if Match(p, channel) {
				select {
				case s.queue <- memMsg{channel: channel, data: append([]byte(nil), msg...)}:
				default: // full: drop, at most once
				}
				break
			}
		}
	}
	return nil
}

// Subscribe implements PubSub.
func (m *Memory) Subscribe(ctx context.Context, h Handler, channels ...string) (Subscription, error) {
	if len(channels) == 0 {
		return nil, ErrNoChannels
	}
	s := &memSub{
		patterns: append([]string(nil), channels...),
		queue:    make(chan memMsg, m.size),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
		owner:    m,
	}
	m.mu.Lock()
	m.subs[s] = struct{}{}
	m.mu.Unlock()
	go func() {
		defer close(s.done)
		for {
			select {
			case <-ctx.Done():
				s.detach()
				return
			case <-s.stop:
				return
			case msg := <-s.queue:
				h(msg.channel, msg.data)
			}
		}
	}()
	return s, nil
}

func (s *memSub) detach() {
	s.owner.mu.Lock()
	delete(s.owner.subs, s)
	s.owner.mu.Unlock()
}

// Close implements Subscription.
func (s *memSub) Close() error {
	s.once.Do(func() {
		s.detach()
		close(s.stop)
	})
	<-s.done
	return nil
}
