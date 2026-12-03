package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/omarmaarouf18/weft/kit/bus"
	"github.com/omarmaarouf18/weft/kit/config"
	"github.com/omarmaarouf18/weft/kit/kv"
	"github.com/omarmaarouf18/weft/kit/pubsub"
	"github.com/omarmaarouf18/weft/kit/ratelimit"
)

// Driver connects a service to one piece of infrastructure (a database, a
// cache, a broker) and may provide some of the kit's capabilities through
// it. Drivers live in their own modules (drivers/redis, drivers/mongo, ...)
// so a service compiles only the clients it uses. See ADR 0005.
//
// The service calls Configure on every driver before connecting anything,
// then Open in the order the drivers were given to With.
type Driver interface {
	// Name identifies the driver in logs, readiness checks and errors
	// ("redis", "postgres").
	Name() string
	// Configure reads the driver's settings from env. Problems are reported
	// with env.Check, so a service shows every configuration error at once.
	// cfg carries the service name and whether it runs in dev.
	Configure(env *config.Env, cfg Config)
	// Open connects, registers readiness checks (s.Health.Add) and shutdown
	// (s.OnShutdown), and offers capabilities with s.Provide. A driver that
	// is optional and not configured returns nil without connecting.
	Open(ctx context.Context, s *Service) error
}

// With gives the service its drivers.
//
//	service.Main("orders", setup, service.With(redis.New(redis.Required()), mongo.New()))
func With(drivers ...Driver) Option {
	return func(o *options) { o.drivers = append(o.drivers, drivers...) }
}

// Capabilities are the kit interfaces a driver can provide. Nil fields are
// not provided.
type Capabilities struct {
	Bus    bus.Bus
	KV     kv.Store
	PubSub pubsub.PubSub
	Limits ratelimit.Store
}

// Provide installs the non-nil capabilities of c, offered by driver. A
// capability already provided by another driver is an error: two drivers
// silently competing for the event bus would split a system's traffic.
func (s *Service) Provide(driver string, c Capabilities) error {
	var clash []string
	check := func(name string, offered, existing bool) {
		if offered && existing {
			clash = append(clash, fmt.Sprintf("%s (already from %s)", name, s.providers[name]))
		}
	}
	check("bus", c.Bus != nil, s.Bus != nil)
	check("kv", c.KV != nil, s.KV != nil)
	check("pubsub", c.PubSub != nil, s.PubSub != nil)
	check("ratelimit", c.Limits != nil, s.Limits != nil)
	if len(clash) > 0 {
		return fmt.Errorf("service: driver %s provides %s", driver, strings.Join(clash, ", "))
	}
	if s.providers == nil {
		s.providers = map[string]string{}
	}
	if c.Bus != nil {
		s.Bus, s.providers["bus"] = c.Bus, driver
	}
	if c.KV != nil {
		s.KV, s.providers["kv"] = c.KV, driver
	}
	if c.PubSub != nil {
		s.PubSub, s.providers["pubsub"] = c.PubSub, driver
	}
	if c.Limits != nil {
		s.Limits, s.providers["ratelimit"] = c.Limits, driver
	}
	return nil
}

// ProvidedBy names the driver that provided capability ("bus", "kv",
// "pubsub", "ratelimit"), or "" (not provided, or the core's fallback).
func (s *Service) ProvidedBy(capability string) string { return s.providers[capability] }
