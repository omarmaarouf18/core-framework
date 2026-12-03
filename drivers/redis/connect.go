package redis

import (
	"context"
	"fmt"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// ConnectOptions is how to reach Redis: a URI, or Sentinel when
// SentinelAddrs is set.
type ConnectOptions struct {
	URI              string   // redis://[:password@]host:port/db (or host:port)
	SentinelAddrs    []string // Sentinel failover when non-empty
	SentinelMaster   string   // default "mymaster"
	Password         string   // overrides the URI password with Sentinel
	SentinelPassword string
}

// Connect builds a client and pings it (5 s bound).
func Connect(ctx context.Context, o ConnectOptions) (*goredis.Client, error) {
	var rdb *goredis.Client
	master := ""
	if len(o.SentinelAddrs) > 0 {
		master = strings.TrimSpace(o.SentinelMaster)
		if master == "" {
			master = "mymaster"
		}
		password := o.Password
		if password == "" && o.URI != "" {
			if po, err := goredis.ParseURL(o.URI); err == nil {
				password = po.Password
			}
		}
		rdb = goredis.NewFailoverClient(&goredis.FailoverOptions{
			MasterName:       master,
			SentinelAddrs:    o.SentinelAddrs,
			Password:         password,
			SentinelPassword: o.SentinelPassword,
		})
	} else {
		if o.URI == "" {
			return nil, fmt.Errorf("redis: no URI configured")
		}
		opts, err := goredis.ParseURL(o.URI)
		if err != nil {
			opts = &goredis.Options{Addr: o.URI}
		}
		rdb = goredis.NewClient(opts)
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := rdb.Ping(pctx).Err(); err != nil {
		_ = rdb.Close()
		if master != "" {
			return nil, fmt.Errorf("redis: connect to Sentinel master %s: %w", master, err)
		}
		return nil, fmt.Errorf("redis: ping: %w", err)
	}
	return rdb, nil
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
