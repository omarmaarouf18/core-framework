package bus

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisOptions tunes the Redis Streams bus.
type RedisOptions struct {
	// Prefix for stream keys (default "bus:"), so topic "orders.created" is
	// stored at "bus:orders.created" and its dead letters at
	// "bus:orders.created:dlq".
	Prefix string
	// MaxLen caps each stream approximately (default 100000 entries).
	MaxLen int64
	Logger *slog.Logger
}

// Redis is a Bus on Redis Streams consumer groups.
type Redis struct {
	rdb      *redis.Client
	prefix   string
	maxLen   int64
	log      *slog.Logger
	consumer string

	mu     sync.Mutex
	closed bool
	cancel []context.CancelFunc
	wg     sync.WaitGroup
}

// NewRedis builds a bus over rdb.
func NewRedis(rdb *redis.Client, o RedisOptions) *Redis {
	if o.Prefix == "" {
		o.Prefix = "bus:"
	}
	if o.MaxLen <= 0 {
		o.MaxLen = 100000
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Redis{rdb: rdb, prefix: o.Prefix, maxLen: o.MaxLen, log: o.Logger, consumer: consumerName()}
}

func consumerName() string {
	host, _ := os.Hostname()
	if host == "" {
		host = "instance"
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%d-%s", host, os.Getpid(), hex.EncodeToString(b[:]))
}

func (b *Redis) stream(topic string) string { return b.prefix + topic }
func (b *Redis) dlq(topic string) string    { return b.prefix + topic + ":dlq" }

// Publish implements Bus.
func (b *Redis) Publish(ctx context.Context, topic string, data []byte, opts ...PublishOption) (string, error) {
	if err := ValidateName("topic", topic); err != nil {
		return "", err
	}
	var po PublishConfig
	for _, o := range opts {
		o(&po)
	}
	hdr, err := json.Marshal(InjectTrace(ctx, po.Headers))
	if err != nil {
		return "", fmt.Errorf("bus: headers: %w", err)
	}
	id, err := b.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: b.stream(topic),
		MaxLen: b.maxLen,
		Approx: true,
		Values: map[string]any{"d": data, "k": po.Key, "h": string(hdr), "t": strconv.FormatInt(time.Now().UnixMilli(), 10)},
	}).Result()
	if err != nil {
		return "", fmt.Errorf("bus: publish %s: %w", topic, err)
	}
	return id, nil
}

// Subscribe implements Bus.
func (b *Redis) Subscribe(ctx context.Context, topic, group string, h Handler, opts ...SubscribeOption) error {
	if err := ValidateName("topic", topic); err != nil {
		return err
	}
	if err := ValidateName("group", group); err != nil {
		return err
	}
	so := DefaultSubscribeConfig()
	for _, o := range opts {
		o(&so)
	}
	start := "$"
	if so.FromStart {
		start = "0"
	}
	if err := b.rdb.XGroupCreateMkStream(ctx, b.stream(topic), group, start).Err(); err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("bus: create group %s/%s: %w", topic, group, err)
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("bus: closed")
	}
	cctx, cancel := context.WithCancel(ctx)
	b.cancel = append(b.cancel, cancel)
	b.mu.Unlock()

	sub := &redisSub{b: b, topic: topic, group: group, h: h, o: so, sem: make(chan struct{}, so.Concurrency)}
	b.wg.Add(2)
	go func() { defer b.wg.Done(); sub.readLoop(cctx) }()
	go func() { defer b.wg.Done(); sub.claimLoop(cctx) }()
	return nil
}

// Close implements Bus.
func (b *Redis) Close() error {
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

// DeadLetters implements Bus.
func (b *Redis) DeadLetters(ctx context.Context, topic string, n int) ([]DeadLetter, error) {
	if n <= 0 {
		n = 100
	}
	entries, err := b.rdb.XRangeN(ctx, b.dlq(topic), "-", "+", int64(n)).Result()
	if err != nil {
		return nil, fmt.Errorf("bus: read dead letters %s: %w", topic, err)
	}
	out := make([]DeadLetter, 0, len(entries))
	for _, e := range entries {
		m := decode(topic, e)
		m.ID = str(e.Values["id"])
		if a, err := strconv.Atoi(str(e.Values["a"])); err == nil {
			m.Attempt = a
		}
		out = append(out, DeadLetter{Message: m, Group: str(e.Values["g"]), Reason: str(e.Values["r"])})
	}
	return out, nil
}

type redisSub struct {
	b     *Redis
	topic string
	group string
	h     Handler
	o     SubscribeConfig
	sem   chan struct{}
	wg    sync.WaitGroup
}

func (s *redisSub) readLoop(ctx context.Context) {
	defer s.wg.Wait()
	stream := s.b.stream(s.topic)
	for ctx.Err() == nil {
		res, err := s.b.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    s.group,
			Consumer: s.b.consumer,
			Streams:  []string{stream, ">"},
			Count:    int64(s.o.Concurrency),
			Block:    s.o.Block,
		}).Result()
		if err != nil {
			if errors.Is(err, redis.Nil) || ctx.Err() != nil {
				continue
			}
			if strings.Contains(err.Error(), "NOGROUP") {
				// The stream was deleted (for example FLUSHALL); recreate.
				_ = s.b.rdb.XGroupCreateMkStream(ctx, stream, s.group, "$").Err()
				continue
			}
			s.b.log.Warn("bus: read failed", slog.String("topic", s.topic), slog.String("group", s.group), slog.String("error", err.Error()))
			sleep(ctx, time.Second)
			continue
		}
		for _, st := range res {
			for _, e := range st.Messages {
				s.dispatch(ctx, e, 1)
			}
		}
	}
}

// claimLoop takes over messages that stayed pending longer than claimIdle:
// failed attempts (left unacknowledged) and messages of crashed instances.
func (s *redisSub) claimLoop(ctx context.Context) {
	tick := s.o.ClaimIdle / 2
	if tick < 50*time.Millisecond {
		tick = 50 * time.Millisecond
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	stream := s.b.stream(s.topic)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		start := "0-0"
		for ctx.Err() == nil {
			msgs, next, err := s.b.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{
				Stream: stream, Group: s.group, Consumer: s.b.consumer,
				MinIdle: s.o.ClaimIdle, Start: start, Count: 50,
			}).Result()
			if err != nil {
				if ctx.Err() == nil && !errors.Is(err, redis.Nil) {
					s.b.log.Warn("bus: claim failed", slog.String("topic", s.topic), slog.String("error", err.Error()))
				}
				break
			}
			for _, e := range msgs {
				attempt := s.deliveries(ctx, e.ID)
				if attempt > s.o.MaxDeliveries {
					s.deadLetter(ctx, e, attempt-1, "max deliveries exceeded")
					continue
				}
				s.dispatch(ctx, e, attempt)
			}
			if next == "0-0" || next == "" || len(msgs) == 0 {
				break
			}
			start = next
		}
	}
}

// deliveries returns the delivery count Redis keeps for id (already
// incremented by the claim that handed it to us).
func (s *redisSub) deliveries(ctx context.Context, id string) int {
	p, err := s.b.rdb.XPendingExt(ctx, &redis.XPendingExtArgs{
		Stream: s.b.stream(s.topic), Group: s.group, Start: id, End: id, Count: 1,
	}).Result()
	if err != nil || len(p) == 0 {
		return 1
	}
	return int(p[0].RetryCount)
}

func (s *redisSub) dispatch(ctx context.Context, e redis.XMessage, attempt int) {
	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return
	}
	s.wg.Add(1)
	go func() {
		defer func() { <-s.sem; s.wg.Done() }()
		m := decode(s.topic, e)
		m.Attempt = attempt
		err := s.call(ctx, m)
		// Acks and dead-lettering must survive shutdown of the read loop.
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		switch {
		case err == nil:
			if aerr := s.b.rdb.XAck(actx, s.b.stream(s.topic), s.group, e.ID).Err(); aerr != nil {
				s.b.log.Warn("bus: ack failed", slog.String("topic", s.topic), slog.String("id", e.ID), slog.String("error", aerr.Error()))
			}
		case IsPermanent(err):
			s.deadLetter(actx, e, attempt, err.Error())
		case attempt >= s.o.MaxDeliveries:
			s.deadLetter(actx, e, attempt, err.Error())
		default:
			s.b.log.Warn("bus: handler failed, will retry", slog.String("topic", s.topic), slog.String("group", s.group),
				slog.String("id", e.ID), slog.Int("attempt", attempt), slog.String("error", err.Error()))
		}
	}()
}

func (s *redisSub) call(ctx context.Context, m Message) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("bus: handler panic: %v", r)
		}
	}()
	hctx, cancel := context.WithTimeout(ExtractTrace(ctx, m.Headers), s.o.HandlerTimeout)
	defer cancel()
	return s.h(hctx, m)
}

func (s *redisSub) deadLetter(ctx context.Context, e redis.XMessage, attempt int, reason string) {
	vals := map[string]any{"id": e.ID, "g": s.group, "r": reason, "a": strconv.Itoa(attempt)}
	for k, v := range e.Values {
		vals[k] = v
	}
	pipe := s.b.rdb.TxPipeline()
	pipe.XAdd(ctx, &redis.XAddArgs{Stream: s.b.dlq(s.topic), MaxLen: s.b.maxLen, Approx: true, Values: vals})
	pipe.XAck(ctx, s.b.stream(s.topic), s.group, e.ID)
	if _, err := pipe.Exec(ctx); err != nil {
		s.b.log.Error("bus: dead-lettering failed", slog.String("topic", s.topic), slog.String("id", e.ID), slog.String("error", err.Error()))
		return
	}
	s.b.log.Error("bus: message dead-lettered", slog.String("topic", s.topic), slog.String("group", s.group),
		slog.String("id", e.ID), slog.Int("attempt", attempt), slog.String("reason", reason))
}

func decode(topic string, e redis.XMessage) Message {
	m := Message{ID: e.ID, Topic: topic, Key: str(e.Values["k"]), Data: []byte(str(e.Values["d"]))}
	if h := str(e.Values["h"]); h != "" {
		_ = json.Unmarshal([]byte(h), &m.Headers)
	}
	if ms, err := strconv.ParseInt(str(e.Values["t"]), 10, 64); err == nil {
		m.PublishedAt = time.UnixMilli(ms)
	}
	return m
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
