package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/omarmaarouf18/weft/kit/auth/jwt"
	"github.com/omarmaarouf18/weft/kit/kv"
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

// storeKV adapts the kit's kv.Store (a driver's, or the dev stand-in) to KV.
type storeKV struct{ s kv.Store }

func (k storeKV) Set(ctx context.Context, key, val string, ttl time.Duration) error {
	return k.s.Set(ctx, key, []byte(val), ttl)
}
func (k storeKV) Keep(ctx context.Context, key, val string) error {
	_, err := k.s.Replace(ctx, key, []byte(val))
	return err
}
func (k storeKV) Get(ctx context.Context, key string) (string, error) {
	v, ok, err := k.s.Get(ctx, key)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errNoKey
	}
	return string(v), nil
}
func (k storeKV) Del(ctx context.Context, key string) error { return k.s.Delete(ctx, key) }
func (k storeKV) DelIfExists(ctx context.Context, key string) (bool, error) {
	_, ok, err := k.s.Take(ctx, key)
	return ok, err
}
