package redis

import (
	"context"
	"errors"
	"time"

	"github.com/omarmaarouf18/weft/kit/kv"
	goredis "github.com/redis/go-redis/v9"
)

// KV is a kv.Store on Redis strings (GET, SET with PX, DEL).
type KV struct {
	rdb    *goredis.Client
	prefix string
}

// NewKV returns a kv.Store over rdb. prefix is prepended to every key
// (default none).
func NewKV(rdb *goredis.Client, prefix string) *KV { return &KV{rdb: rdb, prefix: prefix} }

// Get implements kv.Store.
func (s *KV) Get(ctx context.Context, key string) ([]byte, bool, error) {
	if key == "" {
		return nil, false, kv.ErrEmptyKey
	}
	v, err := s.rdb.Get(ctx, s.prefix+key).Bytes()
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return v, true, nil
}

// Set implements kv.Store.
func (s *KV) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if key == "" {
		return kv.ErrEmptyKey
	}
	if ttl < 0 {
		ttl = 0 // no expiry; SET without PX also clears an earlier lifetime
	}
	return s.rdb.Set(ctx, s.prefix+key, value, ttl).Err()
}

// Delete implements kv.Store.
func (s *KV) Delete(ctx context.Context, key string) error {
	if key == "" {
		return kv.ErrEmptyKey
	}
	return s.rdb.Del(ctx, s.prefix+key).Err()
}

// Take implements kv.Store (GETDEL, Redis 6.2+).
func (s *KV) Take(ctx context.Context, key string) ([]byte, bool, error) {
	if key == "" {
		return nil, false, kv.ErrEmptyKey
	}
	v, err := s.rdb.GetDel(ctx, s.prefix+key).Bytes()
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return v, true, nil
}

// Replace implements kv.Store (SET ... KEEPTTL XX).
func (s *KV) Replace(ctx context.Context, key string, value []byte) (bool, error) {
	if key == "" {
		return false, kv.ErrEmptyKey
	}
	err := s.rdb.SetArgs(ctx, s.prefix+key, value, goredis.SetArgs{KeepTTL: true, Mode: "XX"}).Err()
	if errors.Is(err, goredis.Nil) {
		return false, nil
	}
	return err == nil, err
}
