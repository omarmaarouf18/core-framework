package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewService(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "go.work"), []byte("go 1.26.0\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "deploy"), 0o755)
	compose := "services:\n  gateway:\n    environment:\n      ROUTES: /auth/=http://auth:8080\n\n  # corectl:services\n\nvolumes:\n"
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
	if !strings.Contains(string(c), "  billing-api:\n") || !strings.Contains(string(c), "/billing-api/=http://billing-api:8080") || !strings.Contains(string(c), "# corectl:services") {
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
