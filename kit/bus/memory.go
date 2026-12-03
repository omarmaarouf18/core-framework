package bus

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Memory is an in-process Bus with the delivery semantics every Bus shares
// (per-group fan-out, retries, dead letters; see bustest). Messages are lost
// when the process exits, so it serves dev, tests and single instances.
type Memory struct {
	mu     sync.Mutex
	seq    atomic.Int64
	topics map[string]*memTopic
	dlq    map[string][]DeadLetter
	closed bool
	cancel []context.CancelFunc
	wg     sync.WaitGroup
}

type memTopic struct {
	log    []Message
	groups map[string]*memGroup
}

type memGroup struct {
	ch chan Message
}

// NewMemory builds an empty in-process bus.
func NewMemory() *Memory {
	return &Memory{topics: map[string]*memTopic{}, dlq: map[string][]DeadLetter{}}
}

func (b *Memory) topic(name string) *memTopic {
	t := b.topics[name]
	if t == nil {
		t = &memTopic{groups: map[string]*memGroup{}}
		b.topics[name] = t
	}
	return t
}

// Publish implements Bus.
func (b *Memory) Publish(ctx context.Context, topic string, data []byte, opts ...PublishOption) (string, error) {
	if err := ValidateName("topic", topic); err != nil {
		return "", err
	}
	po := PublishSettings(opts...)
	m := Message{
		ID:          strconv.FormatInt(time.Now().UnixMilli(), 10) + "-" + strconv.FormatInt(b.seq.Add(1), 10),
		Topic:       topic,
		Key:         po.Key,
		Data:        append([]byte(nil), data...),
		Headers:     InjectTrace(ctx, po.Headers),
		PublishedAt: time.Now(),
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return "", errors.New("bus: closed")
	}
	t := b.topic(topic)
	t.log = append(t.log, m)
	if len(t.log) > 10000 {
		t.log = t.log[len(t.log)-10000:]
	}
	for _, g := range t.groups {
		select {
		case g.ch <- m:
		default:
			return "", fmt.Errorf("bus: memory queue for %s is full", topic)
		}
	}
	return m.ID, nil
}

// Subscribe implements Bus.
func (b *Memory) Subscribe(ctx context.Context, topic, group string, h Handler, opts ...SubscribeOption) error {
	if err := ValidateName("topic", topic); err != nil {
		return err
	}
	if err := ValidateName("group", group); err != nil {
		return err
	}
	so := SubscribeSettings(opts...)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("bus: closed")
	}
	t := b.topic(topic)
	g := t.groups[group]
	if g == nil {
		g = &memGroup{ch: make(chan Message, 10000)}
		t.groups[group] = g
		if so.FromStart {
			for _, m := range t.log {
				g.ch <- m
			}
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	b.cancel = append(b.cancel, cancel)
	b.mu.Unlock()

	for i := 0; i < so.Concurrency; i++ {
		b.wg.Add(1)
		go func() {
			defer b.wg.Done()
			for {
				select {
				case <-cctx.Done():
					return
				case m := <-g.ch:
					b.deliver(cctx, topic, group, g, h, so, m)
				}
			}
		}()
	}
	return nil
}

func (b *Memory) deliver(ctx context.Context, topic, group string, g *memGroup, h Handler, so SubscribeConfig, m Message) {
	m.Attempt++
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("bus: handler panic: %v", r)
			}
		}()
		hctx, cancel := context.WithTimeout(ExtractTrace(ctx, m.Headers), so.HandlerTimeout)
		defer cancel()
		return h(hctx, m)
	}()
	if err == nil {
		return
	}
	if IsPermanent(err) || m.Attempt >= so.MaxDeliveries {
		b.mu.Lock()
		b.dlq[topic] = append(b.dlq[topic], DeadLetter{Message: m, Group: group, Reason: err.Error()})
		b.mu.Unlock()
		return
	}
	// Redeliver after the claim timeout, as durable buses do.
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		select {
		case <-ctx.Done():
		case <-time.After(so.ClaimIdle):
			select {
			case g.ch <- m:
			case <-ctx.Done():
			}
		}
	}()
}

// DeadLetters implements Bus.
func (b *Memory) DeadLetters(_ context.Context, topic string, n int) ([]DeadLetter, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	d := b.dlq[topic]
	if n > 0 && len(d) > n {
		d = d[:n]
	}
	return append([]DeadLetter(nil), d...), nil
}

// Close implements Bus.
func (b *Memory) Close() error {
	b.mu.Lock()
	b.closed = true
	for _, c := range b.cancel {
		c()
	}
	b.cancel = nil
	b.mu.Unlock()
	b.wg.Wait()
	return nil
}
