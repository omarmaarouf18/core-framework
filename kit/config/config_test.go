package config

import (
	"strings"
	"testing"
	"time"
)

func TestCollectsAllErrors(t *testing.T) {
	e := FromMap(map[string]string{"APP_ENV": "production", "N": "x", "D": "soon", "S": "short"})
	e.Required("MISSING")
	e.Int("N", 1)
	e.Duration("D", time.Second)
	e.Secret("S")
	err := e.Err()
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, want := range []string{"MISSING", "N must be an integer", "D must be a duration", "S must be at least"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "short") {
		t.Error("secret value leaked")
	}
}

func TestDevAndDefaults(t *testing.T) {
	e := FromMap(map[string]string{"APP_ENV": "LOCAL", "L": " a, ,b ", "B": "true"})
	if !e.Dev() {
		t.Fatal("APP_ENV=LOCAL is dev")
	}
	if e.Secret("WEAK_OK") != "" || e.Err() == nil {
		t.Fatal("Secret still requires a value in dev")
	}
	e = FromMap(map[string]string{"APP_ENV": "local", "S": "short", "L": "a, ,b", "B": "true"})
	e.Secret("S")
	if e.Err() != nil {
		t.Fatalf("weak secret allowed in dev: %v", e.Err())
	}
	if got := e.List("L"); len(got) != 2 || got[1] != "b" {
		t.Fatalf("list = %v", got)
	}
	if !e.Bool("B", false) || e.String("NONE", "def") != "def" {
		t.Fatal("defaults")
	}
	if FromMap(nil).Dev() || FromMap(map[string]string{"APP_ENV": "prod-typo"}).Dev() {
		t.Fatal("unset or unknown APP_ENV must be production")
	}
}
