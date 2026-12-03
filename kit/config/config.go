// Package config reads service configuration from the environment and
// reports every problem at once instead of failing on the first one.
//
//	env := config.FromOS()
//	port := env.String("PORT", "8080")
//	secret := env.Secret("JWT_SECRET")
//	ttl := env.Duration("TOKEN_TTL", time.Hour)
//	if err := env.Err(); err != nil { ... }
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/omarmaarouf18/core-framework/kit/secrets"
)

// Env reads typed values and collects errors.
type Env struct {
	get    func(string) string
	appEnv string
	errs   []error
}

// New builds an Env over getenv (os.Getenv, a map lookup in tests, ...).
func New(getenv func(string) string) *Env {
	if getenv == nil {
		getenv = os.Getenv
	}
	e := &Env{get: getenv}
	e.appEnv = strings.ToLower(strings.TrimSpace(getenv("APP_ENV")))
	if e.appEnv == "" {
		e.appEnv = "production"
	}
	return e
}

// FromOS reads the process environment.
func FromOS() *Env { return New(os.Getenv) }

// FromMap reads a fixed map (tests).
func FromMap(m map[string]string) *Env {
	return New(func(k string) string { return m[k] })
}

// AppEnv is APP_ENV lower-cased; empty or unset means "production".
func (e *Env) AppEnv() string { return e.appEnv }

// Dev reports APP_ENV=local or APP_ENV=test. Every relaxation the kit makes
// (plain HTTP, in-memory stores, weak secrets) is gated on this, and any
// other value, including a typo, is treated as production.
func (e *Env) Dev() bool { return e.appEnv == "local" || e.appEnv == "test" }

func (e *Env) raw(name string) string { return strings.TrimSpace(e.get(name)) }

func (e *Env) fail(format string, args ...any) {
	e.errs = append(e.errs, fmt.Errorf(format, args...))
}

// String returns the value of name or def when unset.
func (e *Env) String(name, def string) string {
	if v := e.raw(name); v != "" {
		return v
	}
	return def
}

// Required returns the value of name and records an error when it is unset.
func (e *Env) Required(name string) string {
	v := e.raw(name)
	if v == "" {
		e.fail("config: %s is required", name)
	}
	return v
}

// RequiredInProd is Required outside dev and String(name, "") in dev.
func (e *Env) RequiredInProd(name string) string {
	if e.Dev() {
		return e.raw(name)
	}
	return e.Required(name)
}

// Secret is Required plus the shared-secret strength rule (secrets.Check):
// outside dev a secret must be long enough and must not be a placeholder.
// Error messages name the variable, never the value.
func (e *Env) Secret(name string) string {
	v := e.Required(name)
	if v == "" {
		return ""
	}
	if err := secrets.Check(name, v, e.appEnv); err != nil {
		e.errs = append(e.errs, err)
	}
	return v
}

// OptionalSecret applies the strength rule only when the value is set.
func (e *Env) OptionalSecret(name string) string {
	v := e.raw(name)
	if v == "" {
		return ""
	}
	if err := secrets.Check(name, v, e.appEnv); err != nil {
		e.errs = append(e.errs, err)
	}
	return v
}

// Int returns name parsed as an int, or def when unset.
func (e *Env) Int(name string, def int) int {
	v := e.raw(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		e.fail("config: %s must be an integer", name)
		return def
	}
	return n
}

// Bool returns name parsed with strconv.ParseBool, or def when unset.
func (e *Env) Bool(name string, def bool) bool {
	v := e.raw(name)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		e.fail("config: %s must be a boolean", name)
		return def
	}
	return b
}

// Duration returns name parsed with time.ParseDuration, or def when unset.
func (e *Env) Duration(name string, def time.Duration) time.Duration {
	v := e.raw(name)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		e.fail("config: %s must be a duration such as 30s or 5m", name)
		return def
	}
	return d
}

// List splits a comma-separated value, dropping empty items.
func (e *Env) List(name string, def ...string) []string {
	v := e.raw(name)
	if v == "" {
		return def
	}
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Check records err (when non-nil) as a configuration error. Use it for
// cross-field rules.
func (e *Env) Check(err error) {
	if err != nil {
		e.errs = append(e.errs, err)
	}
}

// Err returns every recorded problem joined, or nil.
func (e *Env) Err() error { return errors.Join(e.errs...) }
