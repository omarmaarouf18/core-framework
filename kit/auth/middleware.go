// Package auth holds the request-level trust checks shared by services:
// gateway-only access, internal service-to-service access, and end-user
// JWT authentication with role checks.
package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/omarmaarouf18/core-framework/kit/auth/jwt"
	"github.com/omarmaarouf18/core-framework/kit/httpx"
)

// Header names used between the gateway and services.
const (
	HeaderGatewaySecret = "X-Gateway-Secret"
	HeaderInternalToken = "X-Internal-Token"
)

type ctxKey int

const claimsKey ctxKey = iota

// WithClaims stores claims in ctx.
func WithClaims(ctx context.Context, c *jwt.Claims) context.Context {
	return context.WithValue(ctx, claimsKey, c)
}

// ClaimsFrom returns the claims stored by RequireUser, or nil.
func ClaimsFrom(ctx context.Context) *jwt.Claims {
	c, _ := ctx.Value(claimsKey).(*jwt.Claims)
	return c
}

func equal(got, want string) bool {
	return got != "" && want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// GatewayOnly rejects requests that did not come through the API gateway
// (which sets X-Gateway-Secret). Paths matching skip (health probes,
// /internal/ routes guarded by InternalOnly) are let through.
func GatewayOnly(secret string, skip ...string) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, p := range skip {
				if strings.HasPrefix(r.URL.Path, p) {
					next.ServeHTTP(w, r)
					return
				}
			}
			if !equal(r.Header.Get(HeaderGatewaySecret), secret) {
				httpx.WriteSafeError(w, r, http.StatusUnauthorized, httpx.ErrCodeUnauthorized, "unauthorized", nil)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// InternalOnly requires the shared INTERNAL_SERVICE_TOKEN (service-to-service
// calls; never forwarded by the gateway).
func InternalOnly(token string) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !equal(r.Header.Get(HeaderInternalToken), token) {
				httpx.WriteSafeError(w, r, http.StatusUnauthorized, httpx.ErrCodeUnauthorized, "unauthorized", nil)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// UserOptions tunes RequireUser.
type UserOptions struct {
	// AllowQueryToken accepts ?token= when no Authorization header is sent
	// (EventSource/WebSocket clients that cannot set headers). The query
	// string must never be logged.
	AllowQueryToken bool
	// Roles, when non-empty, restricts access to these roles.
	Roles []string
}

// RequireUser verifies the bearer token, applies role checks and stores the
// claims in the request context.
func RequireUser(m *jwt.Manager, o UserOptions) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok := httpx.BearerToken(r)
			if tok == "" && o.AllowQueryToken {
				tok = r.URL.Query().Get("token")
			}
			if tok == "" {
				httpx.WriteSafeError(w, r, http.StatusUnauthorized, httpx.ErrCodeUnauthorized, "unauthorized", nil)
				return
			}
			c, err := m.Verify(r.Context(), tok)
			if err != nil {
				code := httpx.ErrCodeInvalidToken
				if !errors.Is(err, jwt.ErrInvalidToken) && !errors.Is(err, jwt.ErrExpiredToken) &&
					!errors.Is(err, jwt.ErrTokenRevoked) && !errors.Is(err, jwt.ErrSessionRevoked) {
					// Revocation store unreachable: the client did nothing wrong.
					httpx.WriteSafeError(w, r, http.StatusServiceUnavailable, httpx.ErrCodeUnavailable, "service unavailable", err)
					return
				}
				httpx.WriteSafeError(w, r, http.StatusUnauthorized, code, "invalid or expired token", nil)
				return
			}
			if len(o.Roles) > 0 && !slices.Contains(o.Roles, c.Role) {
				httpx.WriteSafeError(w, r, http.StatusForbidden, "forbidden", "forbidden", nil)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithClaims(r.Context(), c)))
		})
	}
}
