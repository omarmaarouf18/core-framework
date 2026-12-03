package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/omarmaarouf18/weft/kit/auth/jwt"
)

func ok(w http.ResponseWriter, r *http.Request) {
	if c := ClaimsFrom(r.Context()); c != nil {
		w.Header().Set("X-User", c.UserID)
	}
	w.WriteHeader(200)
}

func do(h http.Handler, path string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestGatewayOnly(t *testing.T) {
	h := GatewayOnly("gw", "/internal/")(http.HandlerFunc(ok))
	if do(h, "/x", nil).Code != 401 || do(h, "/x", map[string]string{HeaderGatewaySecret: "nope"}).Code != 401 {
		t.Fatal("missing/wrong gateway secret must be rejected")
	}
	if do(h, "/x", map[string]string{HeaderGatewaySecret: "gw"}).Code != 200 {
		t.Fatal("gateway secret must pass")
	}
	if do(h, "/internal/push", nil).Code != 200 {
		t.Fatal("skip prefix must pass")
	}
	if do(GatewayOnly("")(http.HandlerFunc(ok)), "/x", map[string]string{HeaderGatewaySecret: ""}).Code != 401 {
		t.Fatal("an empty configured secret must never match")
	}
}

func TestInternalOnly(t *testing.T) {
	h := InternalOnly("tok")(http.HandlerFunc(ok))
	if do(h, "/", nil).Code != 401 || do(h, "/", map[string]string{HeaderInternalToken: "tok"}).Code != 200 {
		t.Fatal("internal token check")
	}
}

func TestRequireUser(t *testing.T) {
	m, err := jwt.New(jwt.Options{Keys: jwt.SharedSecret("0123456789abcdef0123456789abcdef"), Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	user, _ := m.Issue(jwt.Subject{UserID: "u1", Role: "student"})
	admin, _ := m.Issue(jwt.Subject{UserID: "u2", Role: "admin"})

	h := RequireUser(m, UserOptions{})(http.HandlerFunc(ok))
	if do(h, "/", nil).Code != 401 {
		t.Fatal("no token must be 401")
	}
	w := do(h, "/", map[string]string{"Authorization": "Bearer " + user})
	if w.Code != 200 || w.Header().Get("X-User") != "u1" {
		t.Fatalf("valid token: %d %v", w.Code, w.Header())
	}
	if do(h, "/?token="+user, nil).Code != 401 {
		t.Fatal("query token must be refused unless allowed")
	}
	q := RequireUser(m, UserOptions{AllowQueryToken: true})(http.HandlerFunc(ok))
	if do(q, "/?token="+user, nil).Code != 200 {
		t.Fatal("query token when allowed")
	}
	roles := RequireUser(m, UserOptions{Roles: []string{"admin"}})(http.HandlerFunc(ok))
	if do(roles, "/", map[string]string{"Authorization": "Bearer " + user}).Code != 403 {
		t.Fatal("wrong role must be 403")
	}
	if do(roles, "/", map[string]string{"Authorization": "Bearer " + admin}).Code != 200 {
		t.Fatal("right role must pass")
	}
}

func TestServicesOnlyWithoutCertificates(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {})
	dev := ServicesOnly(ServiceOptions{InternalToken: "tok"})(ok)
	if do(dev, "/internal/x", nil).Code != 401 || do(dev, "/internal/x", map[string]string{HeaderInternalToken: "bad"}).Code != 401 {
		t.Fatal("dev: a wrong or missing token must be refused")
	}
	if do(dev, "/internal/x", map[string]string{HeaderInternalToken: "tok"}).Code != 200 {
		t.Fatal("dev: the internal token must be accepted without TLS")
	}
	prod := ServicesOnly(ServiceOptions{InternalToken: "tok", RequireCertificate: true})(ok)
	if do(prod, "/internal/x", map[string]string{HeaderInternalToken: "tok"}).Code != 401 {
		t.Fatal("outside dev the token alone must not be enough")
	}
	noToken := ServicesOnly(ServiceOptions{})(ok)
	if do(noToken, "/internal/x", map[string]string{HeaderInternalToken: ""}).Code != 401 {
		t.Fatal("no certificate and no token configured: refuse")
	}
}

func TestFromGatewayWithoutCertificates(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {})
	dev := FromGateway(GatewayOptions{Secret: "gw", Skip: []string{"/internal/"}})(ok)
	if do(dev, "/x", nil).Code != 401 || do(dev, "/x", map[string]string{HeaderGatewaySecret: "gw"}).Code != 200 {
		t.Fatal("dev with a secret: the secret is checked")
	}
	if do(dev, "/internal/y", nil).Code != 200 {
		t.Fatal("skipped prefixes pass")
	}
	open := FromGateway(GatewayOptions{})(ok)
	if do(open, "/x", nil).Code != 200 {
		t.Fatal("dev without a secret: direct calls are allowed")
	}
	prod := FromGateway(GatewayOptions{Secret: "gw", RequireCertificate: true})(ok)
	if do(prod, "/x", map[string]string{HeaderGatewaySecret: "gw"}).Code != 401 {
		t.Fatal("outside dev the secret alone must not be enough")
	}
}
