package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewService(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "go.work"), []byte("go 1.26.0\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "deploy"), 0o755)
	compose := "services:\n  gateway:\n    environment:\n      ROUTES: /auth/=http://auth:8080\n\n  # weft:services\n\nvolumes:\n"
	_ = os.WriteFile(filepath.Join(root, "deploy", "docker-compose.yml"), []byte(compose), 0o644)

	var out bytes.Buffer
	if err := run([]string{"new", "service", "billing-api"}, root, &out); err != nil {
		t.Fatal(err)
	}
	main, _ := os.ReadFile(filepath.Join(root, "services", "billing-api", "main.go"))
	if !strings.Contains(string(main), `service.Main("billing-api"`) || !strings.Contains(string(main), `"billing-api.events"`) {
		t.Fatalf("main.go:\n%s", main)
	}
	c, _ := os.ReadFile(filepath.Join(root, "deploy", "docker-compose.yml"))
	if !strings.Contains(string(c), "  billing-api:\n") || !strings.Contains(string(c), "/billing-api/=http://billing-api:8080") || !strings.Contains(string(c), "# weft:services") {
		t.Fatalf("compose:\n%s", c)
	}
	if err := run([]string{"new", "service", "billing-api"}, root, &out); err == nil {
		t.Fatal("existing service must be refused")
	}
	for _, bad := range []string{"Billing", "a", "auth", "x--y", "1abc", "bad_name"} {
		if err := run([]string{"new", "service", bad}, root, &out); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}

func TestKeysAndSecret(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"keys", "k1"}, ".", &out); err != nil {
		t.Fatal(err)
	}
	var seedB64, pubB64 string
	for _, line := range strings.Split(out.String(), "\n") {
		if v, ok := strings.CutPrefix(line, "JWT_SIGNING_KEYS=k1:"); ok {
			seedB64 = v
		}
		if v, ok := strings.CutPrefix(line, "JWT_PUBLIC_KEYS=k1:"); ok {
			pubB64 = v
		}
	}
	seed, err1 := base64.StdEncoding.DecodeString(seedB64)
	pub, err2 := base64.StdEncoding.DecodeString(pubB64)
	if err1 != nil || err2 != nil || len(seed) != ed25519.SeedSize {
		t.Fatalf("output:\n%s", out.String())
	}
	if !bytes.Equal(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey), pub) {
		t.Fatal("the public key does not match the signing key")
	}
	if err := run([]string{"keys", "bad id"}, ".", &out); err == nil {
		t.Fatal("invalid kid accepted")
	}
	out.Reset()
	if err := run([]string{"secret"}, ".", &out); err != nil || len(strings.TrimSpace(out.String())) != 64 {
		t.Fatalf("secret = %q, %v", out.String(), err)
	}
}
