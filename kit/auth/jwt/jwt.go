// Package jwt issues and verifies HS256 access tokens with Redis-backed
// revocation (single token, whole session, or every token of a user).
//
// Revocation checks fail closed: if Redis cannot be reached (after one quick
// retry for a transient blip) the token is rejected.
package jwt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
)

var (
	ErrInvalidToken   = errors.New("jwt: invalid token")
	ErrExpiredToken   = errors.New("jwt: token has expired")
	ErrTokenRevoked   = errors.New("jwt: token has been revoked")
	ErrSessionRevoked = errors.New("jwt: session has been revoked")
	ErrNoRedis        = errors.New("jwt: redis client not configured")
)

// Access-token lifetime bounds. MaxAccessTTL must stay at or below the TTL of
// the revocation markers, or a revoked token could outlive its marker.
const (
	MinAccessTTL     = 5 * time.Minute
	MaxAccessTTL     = 24 * time.Hour
	DefaultAccessTTL = 24 * time.Hour
	// RefreshWindow is how long after expiry a token may still be exchanged
	// for a new one; revocation markers are held this much longer.
	RefreshWindow = 7 * 24 * time.Hour
)

// Claims carried by every access token. TenantID, SID and Client are
// optional: single-tenant apps leave TenantID empty, and SID ties a token to
// a revocable login session.
type Claims struct {
	UserID   string   `json:"user_id"`
	Role     string   `json:"role"`
	TenantID string   `json:"tenant_id,omitempty"`
	Email    string   `json:"email"`
	AMR      []string `json:"amr,omitempty"`
	SID      string   `json:"sid,omitempty"`
	Client   string   `json:"client,omitempty"`
	gojwt.RegisteredClaims
}

// Subject describes who a token is issued to.
type Subject struct {
	UserID   string
	Role     string
	TenantID string
	Email    string
	AMR      []string
	SID      string
	Client   string
}

// Options configures a Manager.
type Options struct {
	// Secret is the HMAC key (required; strength is checked by config.Env.Secret).
	Secret string
	// Redis backs revocation. Required unless Dev is set.
	Redis *redis.Client
	// AccessTTL defaults to DefaultAccessTTL and must be within
	// [MinAccessTTL, MaxAccessTTL].
	AccessTTL time.Duration
	// Issuer, when set, is written to and required in the iss claim.
	Issuer string
	// Dev allows running without Redis (revocation checks are skipped).
	Dev bool
	// EventsChannel receives a JSON notice on every session/user revocation
	// so long-lived connections (SSE, websockets) can be closed. Default
	// "account:events"; "-" disables publishing.
	EventsChannel string
	Logger        *slog.Logger
}

// Manager issues, verifies and revokes tokens.
type Manager struct {
	secret  []byte
	rdb     *redis.Client
	ttl     time.Duration
	issuer  string
	dev     bool
	channel string
	log     *slog.Logger
	health  *blipTracker
	now     func() time.Time
}

// New validates o and builds a Manager.
func New(o Options) (*Manager, error) {
	if o.Secret == "" {
		return nil, errors.New("jwt: secret is required")
	}
	if o.Redis == nil && !o.Dev {
		return nil, fmt.Errorf("%w (required outside dev for revocation)", ErrNoRedis)
	}
	ttl := o.AccessTTL
	if ttl == 0 {
		ttl = DefaultAccessTTL
	}
	if ttl < MinAccessTTL || ttl > MaxAccessTTL {
		return nil, fmt.Errorf("jwt: access token TTL %v outside [%v, %v]", ttl, MinAccessTTL, MaxAccessTTL)
	}
	ch := o.EventsChannel
	if ch == "" {
		ch = "account:events"
	}
	lg := o.Logger
	if lg == nil {
		lg = slog.Default()
	}
	return &Manager{
		secret: []byte(o.Secret), rdb: o.Redis, ttl: ttl, issuer: o.Issuer, dev: o.Dev,
		channel: ch, log: lg, health: newBlipTracker(), now: time.Now,
	}, nil
}

// AccessTTL is the lifetime of newly issued tokens.
func (m *Manager) AccessTTL() time.Duration { return m.ttl }

// Issue signs a new access token for s.
func (m *Manager) Issue(s Subject) (string, error) {
	if s.UserID == "" {
		return "", errors.New("jwt: subject user id is required")
	}
	jti, err := NewUUID()
	if err != nil {
		return "", fmt.Errorf("jwt: token id: %w", err)
	}
	now := m.now()
	c := Claims{
		UserID: s.UserID, Role: s.Role, TenantID: s.TenantID, Email: s.Email,
		AMR: s.AMR, SID: s.SID, Client: s.Client,
		RegisteredClaims: gojwt.RegisteredClaims{
			Issuer:    m.issuer,
			ExpiresAt: gojwt.NewNumericDate(now.Add(m.ttl)),
			IssuedAt:  gojwt.NewNumericDate(now),
			NotBefore: gojwt.NewNumericDate(now),
			ID:        jti,
		},
	}
	return gojwt.NewWithClaims(gojwt.SigningMethodHS256, c).SignedString(m.secret)
}

// Verify checks signature, algorithm (HS256 only), issuer and revocation.
// An expired but otherwise valid token returns its claims together with
// ErrExpiredToken so a refresh endpoint can act on it; every other failure
// returns nil claims.
func (m *Manager) Verify(ctx context.Context, token string) (*Claims, error) {
	opts := []gojwt.ParserOption{gojwt.WithValidMethods([]string{gojwt.SigningMethodHS256.Alg()}), gojwt.WithTimeFunc(m.now)}
	if m.issuer != "" {
		opts = append(opts, gojwt.WithIssuer(m.issuer))
	}
	parsed, err := gojwt.ParseWithClaims(token, &Claims{}, func(t *gojwt.Token) (any, error) {
		if _, ok := t.Method.(*gojwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method %v", t.Header["alg"])
		}
		return m.secret, nil
	}, opts...)
	expired := false
	if err != nil {
		if !errors.Is(err, gojwt.ErrTokenExpired) {
			return nil, ErrInvalidToken
		}
		expired = true
	}
	if parsed == nil {
		return nil, ErrInvalidToken
	}
	claims, ok := parsed.Claims.(*Claims)
	if !ok {
		return nil, ErrInvalidToken
	}
	if err := m.CheckRevocation(ctx, claims); err != nil {
		return nil, err
	}
	if expired {
		return claims, ErrExpiredToken
	}
	if !parsed.Valid {
		return nil, ErrInvalidToken
	}
	return claims, nil
}

// CheckRevocation applies the three revocation markers: the token id
// denylist, the session denylist, and the per-user "invalidated before"
// timestamp. It fails closed when Redis is unreachable.
func (m *Manager) CheckRevocation(ctx context.Context, c *Claims) error {
	if c == nil {
		return ErrInvalidToken
	}
	if m.rdb == nil {
		if m.dev {
			return nil
		}
		return ErrNoRedis
	}
	if c.ID != "" {
		n, err := lookup(ctx, m, "token denylist", func(ctx context.Context) (int64, error) {
			return m.rdb.Exists(ctx, keyDenylist+c.ID).Result()
		})
		if err != nil {
			return err
		}
		if n > 0 {
			return ErrTokenRevoked
		}
	}
	if c.SID != "" {
		n, err := lookup(ctx, m, "session denylist", func(ctx context.Context) (int64, error) {
			return m.rdb.Exists(ctx, keySession+c.SID).Result()
		})
		if err != nil {
			return err
		}
		if n > 0 {
			return ErrSessionRevoked
		}
	}
	if c.UserID != "" {
		v, err := lookup(ctx, m, "user invalidation", func(ctx context.Context) (string, error) {
			s, err := m.rdb.Get(ctx, keyUserBefore+c.UserID).Result()
			if errors.Is(err, redis.Nil) {
				return "", nil
			}
			return s, err
		})
		if err != nil {
			return err
		}
		if v != "" {
			ts, perr := strconv.ParseInt(v, 10, 64)
			if perr != nil {
				m.log.Error("jwt: malformed user invalidation marker, failing closed", slog.String("user_id", c.UserID))
				return ErrTokenRevoked
			}
			// iat and the marker both have one-second resolution, so a token
			// from the marker's second cannot be ordered against it: treat it
			// as revoked (fail closed). RevokeAllUserTokens waits out that
			// second before returning, so tokens issued afterwards survive.
			if c.IssuedAt == nil || c.IssuedAt.Unix() <= ts {
				return ErrTokenRevoked
			}
		}
	}
	return nil
}

const (
	keyDenylist   = "jwt:denylist:"
	keySession    = "jwt:sid:"
	keyUserBefore = "jwt:invalidated_before:"
)

// RevokeToken denylists one token until the end of its refresh window.
// Expired tokens can be revoked (so they cannot be refreshed).
func (m *Manager) RevokeToken(ctx context.Context, token string) error {
	c, err := m.Verify(ctx, token)
	if err != nil && !errors.Is(err, ErrExpiredToken) {
		return err
	}
	if c == nil || c.ID == "" {
		return ErrInvalidToken
	}
	if m.rdb == nil {
		return ErrNoRedis
	}
	if c.ExpiresAt == nil {
		return nil
	}
	ttl := time.Until(c.ExpiresAt.Add(RefreshWindow))
	if ttl <= 0 {
		return nil
	}
	if err := m.rdb.Set(ctx, keyDenylist+c.ID, "1", ttl).Err(); err != nil {
		return fmt.Errorf("jwt: revoke token: %w", err)
	}
	return nil
}

// RevokeSession denylists every token carrying sid.
func (m *Manager) RevokeSession(ctx context.Context, sid string) error {
	if sid == "" {
		return errors.New("jwt: missing sid")
	}
	if m.rdb == nil {
		return ErrNoRedis
	}
	if err := m.rdb.Set(ctx, keySession+sid, "1", MaxAccessTTL+RefreshWindow).Err(); err != nil {
		return fmt.Errorf("jwt: revoke session: %w", err)
	}
	m.publish(ctx, fmt.Sprintf(`{"action":"SESSION_REVOKED","sid":%q}`, sid))
	return nil
}

// RevokeAllUserTokens invalidates every token issued to userID up to and
// including the current second, and returns only after that second has
// passed so a token issued after it returns is never caught.
func (m *Manager) RevokeAllUserTokens(ctx context.Context, userID string) error {
	if userID == "" {
		return errors.New("jwt: missing user id")
	}
	if m.rdb == nil {
		return ErrNoRedis
	}
	ts := m.now().Unix()
	if err := m.rdb.Set(ctx, keyUserBefore+userID, strconv.FormatInt(ts, 10), MaxAccessTTL+RefreshWindow).Err(); err != nil {
		return fmt.Errorf("jwt: revoke user tokens: %w", err)
	}
	m.publish(ctx, fmt.Sprintf(`{"action":"ACCOUNT_SUSPENDED","user_id":%q}`, userID))
	if d := time.Until(time.Unix(ts+1, 0)); d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
		}
	}
	return nil
}

func (m *Manager) publish(ctx context.Context, payload string) {
	if m.channel == "-" {
		return
	}
	if err := m.rdb.Publish(ctx, m.channel, payload).Err(); err != nil {
		m.log.Warn("jwt: publishing revocation event failed", slog.String("error", err.Error()))
	}
}

// lookup runs one Redis read with a 2 s bound, retrying once (500 ms) when
// the failure looks like a short blip. Any remaining error fails closed.
func lookup[T any](ctx context.Context, m *Manager, what string, fn func(context.Context) (T, error)) (T, error) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	v, err := fn(cctx)
	cancel()
	if err == nil {
		m.health.success()
		return v, nil
	}
	m.health.failure()
	if m.health.canRetry() {
		rctx, rcancel := context.WithTimeout(ctx, 500*time.Millisecond)
		v, err = fn(rctx)
		rcancel()
		if err == nil {
			m.health.success()
			return v, nil
		}
		m.health.failure()
	}
	m.log.Error("jwt: revocation lookup failed, rejecting token (fail closed)", slog.String("check", what), slog.String("error", err.Error()))
	var zero T
	return zero, fmt.Errorf("jwt: security check failed (%s unreachable): %w", what, err)
}

type blipTracker struct {
	mu          sync.Mutex
	lastSuccess time.Time
	failures    int
}

func newBlipTracker() *blipTracker { return &blipTracker{} }

func (t *blipTracker) success() {
	t.mu.Lock()
	t.lastSuccess, t.failures = time.Now(), 0
	t.mu.Unlock()
}

func (t *blipTracker) failure() {
	t.mu.Lock()
	t.failures++
	t.mu.Unlock()
}

// canRetry allows a retry while failures are few and recent successes exist.
func (t *blipTracker) canRetry() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.failures < 3 && (t.lastSuccess.IsZero() || time.Since(t.lastSuccess) <= 5*time.Second)
}

// NewUUID returns an RFC 4122 version 4 UUID.
func NewUUID() (string, error) {
	var u [16]byte
	if _, err := rand.Read(u[:]); err != nil {
		return "", err
	}
	u[6] = (u[6] & 0x0f) | 0x40
	u[8] = (u[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:]), nil
}

// NewSecureToken returns 32 random bytes hex-encoded (refresh tokens, reset
// links, ...).
func NewSecureToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
