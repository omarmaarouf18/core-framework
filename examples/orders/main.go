// Command orders is a complete example service built on the kit: public
// routes behind the gateway with end-user JWT auth, an internal route for
// other services, MongoDB persistence (in-memory in dev), and events on the
// bus in both directions.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/omarmaarouf18/weft/kit/auth"
	"github.com/omarmaarouf18/weft/kit/auth/jwt"
	"github.com/omarmaarouf18/weft/kit/bus"
	"github.com/omarmaarouf18/weft/kit/httpx"
	"github.com/omarmaarouf18/weft/kit/service"
	"go.mongodb.org/mongo-driver/v2/bson"
	gomongo "go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/omarmaarouf18/weft/drivers/mongo"
	"github.com/omarmaarouf18/weft/drivers/redis"
)

func main() {
	// Drivers are the only infrastructure-specific lines: MongoDB holds the
	// orders, Redis provides the event bus, revocation store, pub/sub and
	// rate-limit store. Swap them without touching the handlers.
	db := mongo.New(mongo.Required())
	service.Main("orders", func(s *service.Service) error { return setup(s, db.Database()) },
		service.BehindGateway(), service.With(redis.New(redis.Required()), db))
}

// Order is the stored document.
type Order struct {
	ID        string    `json:"id" bson:"_id"`
	UserID    string    `json:"user_id" bson:"user_id"`
	Item      string    `json:"item" bson:"item"`
	CreatedAt time.Time `json:"created_at" bson:"created_at"`
}

// OrderCreated is published on "orders.created".
type OrderCreated struct {
	OrderID string `json:"order_id"`
	UserID  string `json:"user_id"`
}

// UserDeleted is consumed from "users.deleted".
type UserDeleted struct {
	UserID string `json:"user_id"`
}

// setup wires the routes and the consumer. Orders live in db (nil: in
// memory, dev only).
func setup(s *service.Service, db *gomongo.Database) error {
	jwtm, err := jwt.New(jwt.Options{Secret: s.Env.Secret("JWT_SECRET"), Store: s.KV, Events: s.PubSub, Dev: s.Config.Dev})
	if err != nil {
		return err
	}
	if err := s.Env.Err(); err != nil {
		return err
	}

	var st store = newMemStore()
	if db != nil {
		st = &mongoStore{c: db.Collection("orders")}
	}
	h := &handlers{s: s, st: st}

	user := auth.RequireUser(jwtm, auth.UserOptions{})
	s.Handle("POST /orders", user(http.HandlerFunc(h.create)))
	s.Handle("GET /orders/{id}", user(http.HandlerFunc(h.get)))
	s.Handle("GET /internal/orders/{id}", auth.InternalOnly(s.Config.InternalToken)(http.HandlerFunc(h.internalGet)))

	return bus.SubscribeJSON(s.Context(), s.Bus, "users.deleted", s.Name,
		func(ctx context.Context, ev UserDeleted, _ bus.Message) error {
			return st.deleteByUser(ctx, ev.UserID)
		})
}

type handlers struct {
	s  *service.Service
	st store
}

func (h *handlers) create(w http.ResponseWriter, r *http.Request) {
	c := auth.ClaimsFrom(r.Context())
	var in struct {
		Item string `json:"item"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Item == "" {
		httpx.WriteSafeError(w, r, http.StatusBadRequest, httpx.ErrCodeInvalidJSON, "item is required", err)
		return
	}
	id, _ := jwt.NewUUID()
	o := Order{ID: id, UserID: c.UserID, Item: in.Item, CreatedAt: time.Now().UTC()}
	if err := h.st.insert(r.Context(), o); err != nil {
		httpx.WriteSafeError(w, r, http.StatusInternalServerError, httpx.ErrCodeInternal, "could not save order", err)
		return
	}
	if _, err := h.s.Publish(r.Context(), "orders.created", OrderCreated{OrderID: o.ID, UserID: o.UserID}, bus.WithKey(o.ID)); err != nil {
		// The order is saved; a missed event is logged, not surfaced. For
		// guaranteed delivery use an outbox collection drained by a worker.
		h.s.Log.Error("publish orders.created failed", "order_id", o.ID, "error", err)
	}
	httpx.WriteJSON(w, http.StatusCreated, o)
}

func (h *handlers) get(w http.ResponseWriter, r *http.Request) {
	o, err := h.st.get(r.Context(), r.PathValue("id"))
	// Another user's order is reported as missing, never as forbidden.
	if errors.Is(err, errNotFound) || (err == nil && o.UserID != auth.ClaimsFrom(r.Context()).UserID) {
		httpx.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if err != nil {
		httpx.WriteSafeError(w, r, http.StatusInternalServerError, httpx.ErrCodeInternal, "internal error", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, o)
}

func (h *handlers) internalGet(w http.ResponseWriter, r *http.Request) {
	o, err := h.st.get(r.Context(), r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		httpx.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if err != nil {
		httpx.WriteSafeError(w, r, http.StatusInternalServerError, httpx.ErrCodeInternal, "internal error", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, o)
}

var errNotFound = errors.New("not found")

type store interface {
	insert(ctx context.Context, o Order) error
	get(ctx context.Context, id string) (Order, error)
	deleteByUser(ctx context.Context, userID string) error
}

type mongoStore struct{ c *gomongo.Collection }

func (m *mongoStore) insert(ctx context.Context, o Order) error {
	_, err := m.c.InsertOne(ctx, o)
	return err
}

func (m *mongoStore) get(ctx context.Context, id string) (Order, error) {
	var o Order
	err := m.c.FindOne(ctx, bson.M{"_id": id}).Decode(&o)
	if errors.Is(err, gomongo.ErrNoDocuments) {
		return o, errNotFound
	}
	return o, err
}

func (m *mongoStore) deleteByUser(ctx context.Context, userID string) error {
	_, err := m.c.DeleteMany(ctx, bson.M{"user_id": userID})
	return err
}

type memStore struct {
	mu sync.Mutex
	m  map[string]Order
}

func newMemStore() *memStore { return &memStore{m: map[string]Order{}} }

func (s *memStore) insert(_ context.Context, o Order) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[o.ID] = o
	return nil
}

func (s *memStore) get(_ context.Context, id string) (Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.m[id]
	if !ok {
		return o, errNotFound
	}
	return o, nil
}

func (s *memStore) deleteByUser(_ context.Context, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, o := range s.m {
		if o.UserID == userID {
			delete(s.m, id)
		}
	}
	return nil
}
