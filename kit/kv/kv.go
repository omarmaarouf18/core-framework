// Package kv is a key-value store whose entries can expire: token
// denylists, idempotency keys, short-lived caches.
//
// The core ships an in-memory Store (one process). Drivers provide shared
// ones (drivers/redis). Every implementation passes kvtest.Run.
package kv

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Store keeps byte values under string keys.
//
// Implementations are safe for concurrent use. A ttl of zero or less means
// the entry does not expire. Errors are infrastructure failures only: a
// missing key is (nil, false, nil), never an error, so callers that must
// fail closed can tell "absent" from "unknown".
type Store interface {
	// Get returns the value of key and whether it exists.
	Get(ctx context.Context, key string) (value []byte, found bool, err error)
	// Set stores value under key, replacing any previous value and lifetime.
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	// Delete removes key. Deleting a missing key is not an error.
	Delete(ctx context.Context, key string) error
	// Take returns the value of key and deletes it, atomically: when several
	// callers take the same key at once, exactly one gets found == true
	// (one-time codes, refresh-token rotation).
	Take(ctx context.Context, key string) (value []byte, found bool, err error)
	// Replace overwrites the value of an existing key and keeps its
	// remaining lifetime (an attempt counter stored with a code). It reports
	// false, and stores nothing, when key does not exist.
	Replace(ctx context.Context, key string, value []byte) (bool, error)
}

// ErrEmptyKey is returned for an empty key by every implementation.
var ErrEmptyKey = errors.New("kv: empty key")

// Memory is a Store held in this process: for dev, tests and single-instance
// services. Expired entries are dropped when read and swept periodically on
// writes, so memory stays bounded by the live entries.
type Memory struct {
	mu     sync.Mutex
	now    func() time.Time
	items  map[string]entry
	writes int
}

type entry struct {
	value   []byte
	expires time.Time // zero: never
}

// MemoryOptions configures NewMemory.
type MemoryOptions struct {
	// Now replaces the clock (tests). Default time.Now.
	Now func() time.Time
}

// NewMemory returns an empty in-memory Store.
func NewMemory(o MemoryOptions) *Memory {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Memory{now: o.Now, items: map[string]entry{}}
}

// Get implements Store.
func (m *Memory) Get(_ context.Context, key string) ([]byte, bool, error) {
	if key == "" {
		return nil, false, ErrEmptyKey
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.items[key]
	if !ok {
		return nil, false, nil
	}
	if e.expired(m.now()) {
		delete(m.items, key)
		return nil, false, nil
	}
	return append([]byte(nil), e.value...), true, nil
}

// Set implements Store.
func (m *Memory) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	if key == "" {
		return ErrEmptyKey
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	e := entry{value: append([]byte(nil), value...)}
	if ttl > 0 {
		e.expires = now.Add(ttl)
	}
	m.items[key] = e
	m.writes++
	if m.writes%1024 == 0 {
		for k, v := range m.items {
			if v.expired(now) {
				delete(m.items, k)
			}
		}
	}
	return nil
}

// Delete implements Store.
func (m *Memory) Delete(_ context.Context, key string) error {
	if key == "" {
		return ErrEmptyKey
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, key)
	return nil
}

func (e entry) expired(now time.Time) bool { return !e.expires.IsZero() && !now.Before(e.expires) }

// Take implements Store.
func (m *Memory) Take(_ context.Context, key string) ([]byte, bool, error) {
	if key == "" {
		return nil, false, ErrEmptyKey
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.items[key]
	if !ok {
		return nil, false, nil
	}
	delete(m.items, key)
	if e.expired(m.now()) {
		return nil, false, nil
	}
	return e.value, true, nil
}

// Replace implements Store.
func (m *Memory) Replace(_ context.Context, key string, value []byte) (bool, error) {
	if key == "" {
		return false, ErrEmptyKey
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.items[key]
	if !ok || e.expired(m.now()) {
		delete(m.items, key)
		return false, nil
	}
	e.value = append([]byte(nil), value...)
	m.items[key] = e
	return true, nil
}
