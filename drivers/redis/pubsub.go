package redis

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/omarmaarouf18/weft/kit/pubsub"
	goredis "github.com/redis/go-redis/v9"
)

// PubSub is a pubsub.PubSub on Redis Pub/Sub (PUBLISH, SUBSCRIBE,
// PSUBSCRIBE). Each subscription holds one connection.
type PubSub struct{ rdb *goredis.Client }

// NewPubSub returns a pubsub.PubSub over rdb.
func NewPubSub(rdb *goredis.Client) *PubSub { return &PubSub{rdb: rdb} }

// Publish implements pubsub.Publisher.
func (p *PubSub) Publish(ctx context.Context, channel string, msg []byte) error {
	if channel == "" {
		return errors.New("pubsub: empty channel")
	}
	return p.rdb.Publish(ctx, channel, msg).Err()
}

// Subscribe implements pubsub.PubSub. Prefix patterns ("ws:*") become
// PSUBSCRIBE with the prefix's glob characters escaped, so they match
// exactly the channels pubsub.Match would.
func (p *PubSub) Subscribe(ctx context.Context, h pubsub.Handler, channels ...string) (pubsub.Subscription, error) {
	if len(channels) == 0 {
		return nil, pubsub.ErrNoChannels
	}
	var exact, patterns []string
	for _, c := range channels {
		if prefix, ok := strings.CutSuffix(c, "*"); ok {
			patterns = append(patterns, escapeGlob(prefix)+"*")
		} else {
			exact = append(exact, c)
		}
	}
	ps := p.rdb.Subscribe(ctx)
	if len(exact) > 0 {
		if err := ps.Subscribe(ctx, exact...); err != nil {
			_ = ps.Close()
			return nil, err
		}
	}
	if len(patterns) > 0 {
		if err := ps.PSubscribe(ctx, patterns...); err != nil {
			_ = ps.Close()
			return nil, err
		}
	}
	// Wait for every confirmation, so a message published after Subscribe
	// returns is delivered.
	for i := 0; i < len(exact)+len(patterns); i++ {
		msg, err := ps.Receive(ctx)
		if err != nil {
			_ = ps.Close()
			return nil, err
		}
		if _, ok := msg.(*goredis.Subscription); !ok {
			_ = ps.Close()
			return nil, errors.New("pubsub: unexpected reply while subscribing")
		}
	}
	// cancel is owned by the subscription: Close calls it.
	sctx, cancel := context.WithCancel(ctx) // #nosec G118 -- released by subscription.Close
	s := &subscription{ps: ps, cancel: cancel, done: make(chan struct{})}
	ch := ps.Channel()
	go func() {
		defer close(s.done)
		for {
			select {
			case <-sctx.Done():
				_ = ps.Close()
				return
			case m, ok := <-ch:
				if !ok {
					return
				}
				h(m.Channel, []byte(m.Payload))
			}
		}
	}()
	return s, nil
}

type subscription struct {
	ps     *goredis.PubSub
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// Close implements pubsub.Subscription.
func (s *subscription) Close() error {
	s.once.Do(s.cancel)
	<-s.done
	return nil
}

// escapeGlob escapes Redis glob metacharacters so a prefix matches
// literally.
func escapeGlob(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '*', '?', '[', ']', '\\':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
