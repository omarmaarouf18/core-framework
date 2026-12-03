// Package redisx connects to Redis the same way in every service: a plain
// redis:// URI, or Sentinel failover when REDIS_SENTINEL_ADDRS is set.
package redisx

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Connect builds a client and pings it (5 s bound). getenv supplies the
// Sentinel settings: REDIS_SENTINEL_ADDRS (comma-separated),
// REDIS_SENTINEL_MASTER_NAME (default "mymaster"), REDIS_PASSWORD (falls back
// to the URI password) and REDIS_SENTINEL_PASSWORD.
func Connect(ctx context.Context, redisURI string, getenv func(string) string) (*redis.Client, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	var rdb *redis.Client
	master := ""
	if addrs := splitList(getenv("REDIS_SENTINEL_ADDRS")); len(addrs) > 0 {
		master = strings.TrimSpace(getenv("REDIS_SENTINEL_MASTER_NAME"))
		if master == "" {
			master = "mymaster"
		}
		password := getenv("REDIS_PASSWORD")
		if password == "" && redisURI != "" {
			if o, err := redis.ParseURL(redisURI); err == nil {
				password = o.Password
			}
		}
		rdb = redis.NewFailoverClient(&redis.FailoverOptions{
			MasterName:       master,
			SentinelAddrs:    addrs,
			Password:         password,
			SentinelPassword: getenv("REDIS_SENTINEL_PASSWORD"),
		})
	} else {
		if redisURI == "" {
			return nil, fmt.Errorf("redisx: no Redis URI configured")
		}
		opts, err := redis.ParseURL(redisURI)
		if err != nil {
			opts = &redis.Options{Addr: redisURI}
		}
		rdb = redis.NewClient(opts)
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := rdb.Ping(pctx).Err(); err != nil {
		_ = rdb.Close()
		if master != "" {
			return nil, fmt.Errorf("redisx: failed to connect to Redis Sentinel master (%s): %w", master, err)
		}
		return nil, fmt.Errorf("redisx: ping: %w", err)
	}
	return rdb, nil
}

// Ping is a readiness check for rdb.
func Ping(rdb *redis.Client) func(context.Context) error {
	return func(ctx context.Context) error { return rdb.Ping(ctx).Err() }
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
