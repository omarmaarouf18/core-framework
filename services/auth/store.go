package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/omarmaarouf18/core-framework/kit/auth/jwt"
	"github.com/redis/go-redis/v9"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

var (
	errNotFound = errors.New("not found")
	errNoKey    = errors.New("key not found")
)

// User is an account. Email and Phone are each optional but at least one is set.
type User struct {
	ID        string    `json:"id" bson:"_id"`
	Email     string    `json:"email,omitempty" bson:"email,omitempty"`
	Phone     string    `json:"phone,omitempty" bson:"phone,omitempty"`
	Role      string    `json:"role" bson:"role"`
	CreatedAt time.Time `json:"created_at" bson:"created_at"`
}

// UserStore persists users.
type UserStore interface {
	FindOrCreate(ctx context.Context, channel, dest, role string) (*User, bool, error)
	Get(ctx context.Context, id string) (*User, error)
	SetRole(ctx context.Context, id, role string) error
}

func field(channel string) string {
	if channel == ChannelPhone {
		return "phone"
	}
	return "email"
}

// MongoUsers stores users in the "users" collection with unique, sparse
// email and phone indexes.
type MongoUsers struct{ c *mongo.Collection }

// NewMongoUsers ensures the indexes and returns the store.
func NewMongoUsers(ctx context.Context, db *mongo.Database) (*MongoUsers, error) {
	c := db.Collection("users")
	_, err := c.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "email", Value: 1}}, Options: options.Index().SetUnique(true).SetSparse(true)},
		{Keys: bson.D{{Key: "phone", Value: 1}}, Options: options.Index().SetUnique(true).SetSparse(true)},
	})
	if err != nil {
		return nil, err
	}
	return &MongoUsers{c: c}, nil
}

// FindOrCreate returns the user for dest, creating it on first sign-in. A
// concurrent first sign-in loses the unique-index race and reads the winner.
func (m *MongoUsers) FindOrCreate(ctx context.Context, channel, dest, role string) (*User, bool, error) {
	f := field(channel)
	var u User
	err := m.c.FindOne(ctx, bson.M{f: dest}).Decode(&u)
	if err == nil {
		return &u, false, nil
	}
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return nil, false, err
	}
	id, err := jwt.NewUUID()
	if err != nil {
		return nil, false, err
	}
	u = User{ID: id, Role: role, CreatedAt: time.Now().UTC()}
	if channel == ChannelPhone {
		u.Phone = dest
	} else {
		u.Email = dest
	}
	if _, err := m.c.InsertOne(ctx, u); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			if err := m.c.FindOne(ctx, bson.M{f: dest}).Decode(&u); err != nil {
				return nil, false, err
			}
			return &u, false, nil
		}
		return nil, false, err
	}
	return &u, true, nil
}

// Get returns a user by id.
func (m *MongoUsers) Get(ctx context.Context, id string) (*User, error) {
	var u User
	err := m.c.FindOne(ctx, bson.M{"_id": id}).Decode(&u)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, errNotFound
	}
	return &u, err
}

// SetRole changes a user's role.
func (m *MongoUsers) SetRole(ctx context.Context, id, role string) error {
	res, err := m.c.UpdateByID(ctx, id, bson.M{"$set": bson.M{"role": role}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return errNotFound
	}
	return nil
}

// MemoryUsers is the dev store.
type MemoryUsers struct {
	mu   sync.Mutex
	byID map[string]*User
	keys map[string]string
}

// NewMemoryUsers builds an empty store.
func NewMemoryUsers() *MemoryUsers {
	return &MemoryUsers{byID: map[string]*User{}, keys: map[string]string{}}
}

// FindOrCreate implements UserStore.
func (m *MemoryUsers) FindOrCreate(_ context.Context, channel, dest, role string) (*User, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := channel + ":" + dest
	if id, ok := m.keys[k]; ok {
		u := *m.byID[id]
		return &u, false, nil
	}
	id, err := jwt.NewUUID()
	if err != nil {
		return nil, false, err
	}
	u := &User{ID: id, Role: role, CreatedAt: time.Now().UTC()}
	if channel == ChannelPhone {
		u.Phone = dest
	} else {
		u.Email = dest
	}
	m.byID[id], m.keys[k] = u, id
	cp := *u
	return &cp, true, nil
}

// Get implements UserStore.
func (m *MemoryUsers) Get(_ context.Context, id string) (*User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.byID[id]
	if !ok {
		return nil, errNotFound
	}
	cp := *u
	return &cp, nil
}

// SetRole implements UserStore.
func (m *MemoryUsers) SetRole(_ context.Context, id, role string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.byID[id]
	if !ok {
		return errNotFound
	}
	u.Role = role
	return nil
}

// KV is the short-lived state auth keeps: codes, refresh tokens, markers.
type KV interface {
	Set(ctx context.Context, key, val string, ttl time.Duration) error
	// Keep overwrites the value and keeps the remaining TTL.
	Keep(ctx context.Context, key, val string) error
	Get(ctx context.Context, key string) (string, error)
	Del(ctx context.Context, key string) error
	// DelIfExists deletes key and reports whether this call deleted it, so
	// exactly one of several concurrent callers wins.
	DelIfExists(ctx context.Context, key string) (bool, error)
}

// RedisKV is KV on Redis.
type RedisKV struct{ r *redis.Client }

// NewRedisKV wraps rdb.
func NewRedisKV(rdb *redis.Client) *RedisKV { return &RedisKV{r: rdb} }

func (k *RedisKV) Set(ctx context.Context, key, val string, ttl time.Duration) error {
	return k.r.Set(ctx, key, val, ttl).Err()
}
func (k *RedisKV) Keep(ctx context.Context, key, val string) error {
	return k.r.SetArgs(ctx, key, val, redis.SetArgs{KeepTTL: true, Mode: "XX"}).Err()
}
func (k *RedisKV) Get(ctx context.Context, key string) (string, error) {
	v, err := k.r.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", errNoKey
	}
	return v, err
}
func (k *RedisKV) Del(ctx context.Context, key string) error { return k.r.Del(ctx, key).Err() }
func (k *RedisKV) DelIfExists(ctx context.Context, key string) (bool, error) {
	n, err := k.r.Del(ctx, key).Result()
	return n == 1, err
}

// MemoryKV is the dev KV.
type MemoryKV struct {
	mu sync.Mutex
	m  map[string]memEntry
}

type memEntry struct {
	v   string
	exp time.Time
}

// NewMemoryKV builds an empty KV.
func NewMemoryKV() *MemoryKV { return &MemoryKV{m: map[string]memEntry{}} }

func (k *MemoryKV) live(key string) (memEntry, bool) {
	e, ok := k.m[key]
	if ok && time.Now().After(e.exp) {
		delete(k.m, key)
		return e, false
	}
	return e, ok
}

func (k *MemoryKV) Set(_ context.Context, key, val string, ttl time.Duration) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.m[key] = memEntry{v: val, exp: time.Now().Add(ttl)}
	return nil
}
func (k *MemoryKV) Keep(_ context.Context, key, val string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if e, ok := k.live(key); ok {
		k.m[key] = memEntry{v: val, exp: e.exp}
	}
	return nil
}
func (k *MemoryKV) Get(_ context.Context, key string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	e, ok := k.live(key)
	if !ok {
		return "", errNoKey
	}
	return e.v, nil
}
func (k *MemoryKV) Del(_ context.Context, key string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.m, key)
	return nil
}
func (k *MemoryKV) DelIfExists(_ context.Context, key string) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	_, ok := k.live(key)
	delete(k.m, key)
	return ok, nil
}
