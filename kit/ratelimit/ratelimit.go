package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/omarmaarouf18/core-framework/kit/redisx"
	"github.com/redis/go-redis/v9"
)

// ErrNoRedisClient marks a rate limiter that has no Redis client at all
// (Redis was unreachable when the service started). Such a limiter cannot
// evaluate the request, so it fails closed: the request is denied and the
// caller is told why, instead of the limiter panicking on the nil client.
var ErrNoRedisClient = errors.New("ratelimit: redis client is not available")

// NewRedisClient connects to Redis (Sentinel-aware). Deprecated: use
// redisx.Connect.
func NewRedisClient(redisURI string) (*redis.Client, error) {
	return redisx.Connect(context.Background(), redisURI, os.Getenv)
}

// NewRedisClientFromEnv is NewRedisClient with a custom getenv. Deprecated:
// use redisx.Connect.
func NewRedisClientFromEnv(redisURI string, getenv func(string) string) (*redis.Client, error) {
	return redisx.Connect(context.Background(), redisURI, getenv)
}

// RateLimiter is a Redis-backed sliding window rate limiter with exponential backoff lockout.
type RateLimiter struct {
	client *redis.Client
	limit  int
	window time.Duration
	cap    int
	prefix string
}

func NewRateLimiter(client *redis.Client, limit int, window time.Duration, prefix string) *RateLimiter {
	return &RateLimiter{
		client: client,
		limit:  limit,
		window: window,
		cap:    300,
		prefix: prefix,
	}
}

const checkAndRecordScript = `
local countKey = KEYS[1]
local lockoutKey = KEYS[2]

local limit = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local cap = tonumber(ARGV[3])

-- 1. Check if locked out
local lockoutTTL = redis.call('TTL', lockoutKey)
if lockoutTTL > 0 then
    return {1, lockoutTTL}
end

-- 2. Increment count
local count = redis.call('INCR', countKey)
redis.call('EXPIRE', countKey, window)

-- 3. Check if limit exceeded
if count > limit then
    -- Reset the counter so the client starts with a clean budget when the
    -- lockout expires. Without this, a client that crosses the threshold
    -- resumes ABOVE the limit after a short (sub-window) lockout and is
    -- instantly re-locked with an exponentially longer penalty — an
    -- escalation spiral that persists for as long as it keeps using the app.
    redis.call('DEL', countKey)
    local diff = count - limit - 1
    local backoff = 30 * (2 ^ diff)
    if backoff > cap then
        backoff = cap
    end
    redis.call('SET', lockoutKey, '1', 'EX', math.floor(backoff))
    return {1, math.floor(backoff)}
end

return {0, 0}
`

// CheckAndRecord evaluates the sliding window for key and records the hit.
// It fails closed: an unreachable Redis denies the request. A limiter without
// a Redis client denies it too (see ErrNoRedisClient); use
// CheckAndRecordDetailed when the caller has to tell "rate limited" apart
// from "the limiter could not run".
func (rl *RateLimiter) CheckAndRecord(key string) (bool, time.Duration) {
	limited, ttl, _ := rl.CheckAndRecordDetailed(key)
	return limited, ttl
}

// CheckAndRecordDetailed is CheckAndRecord plus the reason the request was
// denied. The error is non-nil only when the limiter could not evaluate the
// request at all, because it has no Redis client (ErrNoRedisClient); the
// request is denied in that case as well (fail closed). A plain rate limit
// hit and a Redis error keep the historical (limited, ttl) answer with a nil
// error, so existing callers see no change.
func (rl *RateLimiter) CheckAndRecordDetailed(key string) (bool, time.Duration, error) {
	if key == "" {
		return false, 0, nil
	}

	if rl == nil || rl.client == nil {
		// FAIL CLOSED: without Redis the budget cannot be evaluated.
		log.Printf("[SECURITY CRITICAL] Redis rate limiter unavailable (FAIL CLOSED): %v", ErrNoRedisClient)
		return true, 30 * time.Second, ErrNoRedisClient
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	countKey := fmt.Sprintf("ratelimit:%s:count:%s", rl.prefix, key)
	lockoutKey := fmt.Sprintf("ratelimit:%s:lockout:%s", rl.prefix, key)

	res, err := rl.client.Eval(ctx, checkAndRecordScript, []string{countKey, lockoutKey}, rl.limit, int(rl.window.Seconds()), rl.cap).Result()
	if err != nil {
		// FAIL CLOSED: Log critical error and block request
		log.Printf("[SECURITY CRITICAL] Redis rate limiter error (FAIL CLOSED): %v. Restricting traffic for key: %s", err, key)
		return true, 30 * time.Second, nil
	}

	results, ok := res.([]interface{})
	if !ok || len(results) < 2 {
		log.Printf("[SECURITY CRITICAL] Unexpected rate limiter response: %v. Fail closed for key: %s", res, key)
		return true, 30 * time.Second, nil
	}

	limited := results[0].(int64) == 1
	ttl := results[1].(int64)

	return limited, time.Duration(ttl) * time.Second, nil
}

// AuthRateLimiter is a Redis-backed dual-key lockout tracker (IP + email).
type AuthRateLimiter struct {
	client *redis.Client
	cap    int
	prefix string
}

func NewAuthRateLimiter(client *redis.Client, prefix string) *AuthRateLimiter {
	return &AuthRateLimiter{
		client: client,
		cap:    300,
		prefix: prefix,
	}
}

const recordFailureScript = `
local countKey = KEYS[1]
local lockoutKey = KEYS[2]
local cap = tonumber(ARGV[1])

local count = redis.call('INCR', countKey)
redis.call('EXPIRE', countKey, 86400) -- 24h TTL for count

if count >= 5 then
    local diff = count - 5
    local backoff = 30 * (2 ^ diff)
    if backoff > cap then
        backoff = cap
    end
    redis.call('SET', lockoutKey, '1', 'EX', math.floor(backoff))
    return math.floor(backoff)
end
return 0
`

func (rl *AuthRateLimiter) IsLocked(key string) (bool, time.Duration) {
	if key == "" {
		return false, 0
	}
	if rl == nil || rl.client == nil {
		// FAIL CLOSED: without Redis the lockout state is unknown.
		log.Printf("[SECURITY CRITICAL] Redis auth rate limiter unavailable (FAIL CLOSED): %v", ErrNoRedisClient)
		return true, 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	lockoutKey := fmt.Sprintf("ratelimit:%s:lockout:%s", rl.prefix, key)
	ttl, err := rl.client.TTL(ctx, lockoutKey).Result()
	if err != nil {
		log.Printf("[SECURITY CRITICAL] Redis IsLocked check error (FAIL CLOSED): %v. Locking key: %s", err, key)
		return true, 5 * time.Minute
	}

	if ttl > 0 {
		return true, ttl
	}
	return false, 0
}

func (rl *AuthRateLimiter) RecordFailure(key string) time.Duration {
	if key == "" {
		return 0
	}
	if rl == nil || rl.client == nil {
		// FAIL CLOSED: without Redis the failure cannot be recorded.
		log.Printf("[SECURITY CRITICAL] Redis auth rate limiter unavailable (FAIL CLOSED): %v", ErrNoRedisClient)
		return 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	countKey := fmt.Sprintf("ratelimit:%s:count:%s", rl.prefix, key)
	lockoutKey := fmt.Sprintf("ratelimit:%s:lockout:%s", rl.prefix, key)

	res, err := rl.client.Eval(ctx, recordFailureScript, []string{countKey, lockoutKey}, rl.cap).Result()
	if err != nil {
		log.Printf("[SECURITY CRITICAL] Redis RecordFailure error (FAIL CLOSED): %v. Enforcing lockout for key: %s", err, key)
		return 5 * time.Minute
	}

	backoffSec, ok := res.(int64)
	if !ok {
		log.Printf("[SECURITY CRITICAL] Unexpected RecordFailure response: %v. Fail closed for key: %s", res, key)
		return 5 * time.Minute
	}

	return time.Duration(backoffSec) * time.Second
}

func (rl *AuthRateLimiter) Reset(key string) {
	if key == "" || rl == nil || rl.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	countKey := fmt.Sprintf("ratelimit:%s:count:%s", rl.prefix, key)
	lockoutKey := fmt.Sprintf("ratelimit:%s:lockout:%s", rl.prefix, key)

	_, err := rl.client.Del(ctx, countKey, lockoutKey).Result()
	if err != nil {
		log.Printf("[ERROR] Failed to reset rate limiter keys in Redis: %v", err)
	}
}

// ReviewerRateLimiter enforces a strict 3 failed attempts -> 5-minute lockout
// policy for reviewer console authentication, resetting the attempt counter
// upon lockout engage to prevent escalating-lockout spirals.
type ReviewerRateLimiter struct {
	client     *redis.Client
	threshold  int
	lockoutTTL time.Duration
	prefix     string
}

// NewReviewerRateLimiter creates a reviewer authentication rate limiter with a 3-attempt threshold and 5-minute lockout.
func NewReviewerRateLimiter(client *redis.Client, prefix string) *ReviewerRateLimiter {
	return &ReviewerRateLimiter{
		client:     client,
		threshold:  3,
		lockoutTTL: 5 * time.Minute,
		prefix:     prefix,
	}
}

const reviewerRecordFailureScript = `
local countKey = KEYS[1]
local lockoutKey = KEYS[2]
local threshold = tonumber(ARGV[1])
local lockoutSec = tonumber(ARGV[2])

local count = redis.call('INCR', countKey)
redis.call('EXPIRE', countKey, 86400) -- 24h TTL for count

if count >= threshold then
    -- Reset the counter so the client starts with a clean budget when the
    -- lockout expires, matching the escalating-lockout prevention pattern.
    redis.call('DEL', countKey)
    redis.call('SET', lockoutKey, '1', 'EX', lockoutSec)
    return lockoutSec
end
return 0
`

// IsLocked checks if a reviewer key (IP or token hash) is currently locked out.
func (rl *ReviewerRateLimiter) IsLocked(key string) (bool, time.Duration) {
	if key == "" {
		return false, 0
	}
	if rl == nil || rl.client == nil {
		// FAIL CLOSED: without Redis the lockout state is unknown.
		log.Printf("[SECURITY CRITICAL] Redis reviewer rate limiter unavailable (FAIL CLOSED): %v", ErrNoRedisClient)
		return true, 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	lockoutKey := fmt.Sprintf("ratelimit:%s:lockout:%s", rl.prefix, key)
	ttl, err := rl.client.TTL(ctx, lockoutKey).Result()
	if err != nil {
		log.Printf("[SECURITY CRITICAL] Redis ReviewerRateLimiter IsLocked check error (FAIL CLOSED): %v. Locking key: %s", err, key)
		return true, rl.lockoutTTL
	}

	if ttl > 0 {
		return true, ttl
	}
	return false, 0
}

// RecordFailure increments the failure count for a reviewer key and returns the lockout duration if locked.
func (rl *ReviewerRateLimiter) RecordFailure(key string) time.Duration {
	if key == "" {
		return 0
	}
	if rl == nil || rl.client == nil {
		// FAIL CLOSED: without Redis the failure cannot be recorded.
		log.Printf("[SECURITY CRITICAL] Redis reviewer rate limiter unavailable (FAIL CLOSED): %v", ErrNoRedisClient)
		return 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	countKey := fmt.Sprintf("ratelimit:%s:count:%s", rl.prefix, key)
	lockoutKey := fmt.Sprintf("ratelimit:%s:lockout:%s", rl.prefix, key)

	res, err := rl.client.Eval(ctx, reviewerRecordFailureScript, []string{countKey, lockoutKey}, rl.threshold, int(rl.lockoutTTL.Seconds())).Result()
	if err != nil {
		log.Printf("[SECURITY CRITICAL] Redis ReviewerRateLimiter RecordFailure error (FAIL CLOSED): %v. Enforcing lockout for key: %s", err, key)
		return rl.lockoutTTL
	}

	backoffSec, ok := res.(int64)
	if !ok {
		log.Printf("[SECURITY CRITICAL] Unexpected ReviewerRateLimiter RecordFailure response: %v. Fail closed for key: %s", res, key)
		return rl.lockoutTTL
	}

	return time.Duration(backoffSec) * time.Second
}

// Reset clears both the failure count and lockout status for a reviewer key upon successful auth.
func (rl *ReviewerRateLimiter) Reset(key string) {
	if key == "" || rl == nil || rl.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	countKey := fmt.Sprintf("ratelimit:%s:count:%s", rl.prefix, key)
	lockoutKey := fmt.Sprintf("ratelimit:%s:lockout:%s", rl.prefix, key)

	_, err := rl.client.Del(ctx, countKey, lockoutKey).Result()
	if err != nil {
		log.Printf("[ERROR] Failed to reset reviewer rate limiter keys in Redis: %v", err)
	}
}
