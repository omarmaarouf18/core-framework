package testutil

import (
	"testing"

	"github.com/omarmaarouf18/weft/kit/auth/jwt"
)

// Tokens is a throwaway Ed25519 issuer for tests of services that verify
// tokens: give the service PublicKeys as JWT_PUBLIC_KEYS and sign requests
// with Issue (or Token).
type Tokens struct {
	*jwt.Manager
	PublicKeys string
}

// NewTokens generates a fresh key and an issuer that signs with it.
func NewTokens(t testing.TB) *Tokens {
	t.Helper()
	k, err := jwt.GenerateSigningKey("test")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := jwt.NewSigningKeys(k)
	if err != nil {
		t.Fatal(err)
	}
	m, err := jwt.New(jwt.Options{Keys: keys, Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	return &Tokens{Manager: m, PublicKeys: k.Public().String()}
}

// Token signs an access token for userID, failing the test on error.
func (tk *Tokens) Token(t testing.TB, userID string) string {
	t.Helper()
	tok, err := tk.Issue(jwt.Subject{UserID: userID})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}
