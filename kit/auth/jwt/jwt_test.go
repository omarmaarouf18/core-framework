package jwt

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
)

const secret = "0123456789abcdef0123456789abcdef-test"

func newManager(t *testing.T) (*Manager, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	m, err := New(Options{Secret: secret, Redis: rdb, Issuer: "core"})
	if err != nil {
		t.Fatal(err)
	}
	return m, mr
}

func TestIssueVerifyRoundTrip(t *testing.T) {
	m, _ := newManager(t)
	tok, err := m.Issue(Subject{UserID: "u1", Role: "admin", TenantID: "t1", Email: "a@b.c", SID: "s1", AMR: []string{"otp"}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Verify(context.Background(), tok)
	if err != nil {
		t.Fatal(err)
	}
	if c.UserID != "u1" || c.Role != "admin" || c.TenantID != "t1" || c.SID != "s1" || c.ID == "" || len(c.AMR) != 1 {
		t.Fatalf("claims = %+v", c)
	}
}

func TestRejectsForeignAlgorithmsAndIssuers(t *testing.T) {
	m, _ := newManager(t)
	ctx := context.Background()
	none := gojwt.NewWithClaims(gojwt.SigningMethodNone, Claims{UserID: "u1"})
	s, _ := none.SignedString(gojwt.UnsafeAllowNoneSignatureType)
	if _, err := m.Verify(ctx, s); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("alg=none: %v", err)
	}
	hs512 := gojwt.NewWithClaims(gojwt.SigningMethodHS512, Claims{UserID: "u1", RegisteredClaims: gojwt.RegisteredClaims{Issuer: "core"}})
	s, _ = hs512.SignedString([]byte(secret))
	if _, err := m.Verify(ctx, s); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("HS512: %v", err)
	}
	other := gojwt.NewWithClaims(gojwt.SigningMethodHS256, Claims{UserID: "u1", RegisteredClaims: gojwt.RegisteredClaims{Issuer: "someone-else"}})
	s, _ = other.SignedString([]byte(secret))
	if _, err := m.Verify(ctx, s); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("foreign issuer: %v", err)
	}
	if _, err := m.Verify(ctx, "garbage"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("garbage: %v", err)
	}
}

func TestExpiredReturnsClaimsForRefresh(t *testing.T) {
	m, _ := newManager(t)
	m.now = func() time.Time { return time.Now().Add(-25 * time.Hour) }
	tok, _ := m.Issue(Subject{UserID: "u1"})
	m.now = time.Now
	c, err := m.Verify(context.Background(), tok)
	if !errors.Is(err, ErrExpiredToken) || c == nil || c.UserID != "u1" {
		t.Fatalf("expired: claims=%v err=%v", c, err)
	}
}

func TestRevocation(t *testing.T) {
	m, _ := newManager(t)
	ctx := context.Background()

	tok, _ := m.Issue(Subject{UserID: "u1", SID: "s1"})
	if err := m.RevokeToken(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Verify(ctx, tok); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("revoked token: %v", err)
	}

	tok2, _ := m.Issue(Subject{UserID: "u2", SID: "s2"})
	if err := m.RevokeSession(ctx, "s2"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Verify(ctx, tok2); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("revoked session: %v", err)
	}

	tok3, _ := m.Issue(Subject{UserID: "u3"})
	if err := m.RevokeAllUserTokens(ctx, "u3"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Verify(ctx, tok3); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("user-wide revocation: %v", err)
	}
	fresh, _ := m.Issue(Subject{UserID: "u3"})
	if _, err := m.Verify(ctx, fresh); err != nil {
		t.Fatalf("token issued after RevokeAllUserTokens returned must be valid: %v", err)
	}
}

func TestFailsClosedWhenRedisIsDown(t *testing.T) {
	m, mr := newManager(t)
	tok, _ := m.Issue(Subject{UserID: "u1"})
	mr.Close()
	if _, err := m.Verify(context.Background(), tok); err == nil {
		t.Fatal("verification must fail when the revocation store is unreachable")
	}
}

func TestConstructionRules(t *testing.T) {
	if _, err := New(Options{Secret: secret}); !errors.Is(err, ErrNoRedis) {
		t.Fatalf("no redis outside dev: %v", err)
	}
	if _, err := New(Options{Secret: secret, Dev: true}); err != nil {
		t.Fatalf("dev without redis: %v", err)
	}
	if _, err := New(Options{Secret: secret, Dev: true, AccessTTL: time.Minute}); err == nil {
		t.Fatal("TTL below minimum must be refused")
	}
	if _, err := New(Options{Dev: true}); err == nil {
		t.Fatal("empty secret must be refused")
	}
}
