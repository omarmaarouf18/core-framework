// Package mongox connects to MongoDB with bounded timeouts and a ping, and
// offers the small helpers every store repeats.
package mongox

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/omarmaarouf18/core-framework/kit/redact"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"
)

// Connect opens a client for uri, pings the primary (10 s bound) and returns
// the named database. Errors never contain the raw URI.
func Connect(ctx context.Context, uri, database string) (*mongo.Client, *mongo.Database, error) {
	if uri == "" || database == "" {
		return nil, nil, errors.New("mongox: uri and database are required")
	}
	opts := options.Client().ApplyURI(uri).
		SetServerSelectionTimeout(10 * time.Second).
		SetConnectTimeout(10 * time.Second)
	client, err := mongo.Connect(opts)
	if err != nil {
		return nil, nil, fmt.Errorf("mongox: connect %s: %w", redact.RedactURI(uri), err)
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := client.Ping(pctx, readpref.Primary()); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, nil, fmt.Errorf("mongox: ping %s: %w", redact.RedactURI(uri), err)
	}
	return client, client.Database(database), nil
}

// Ping is a readiness check for client.
func Ping(client *mongo.Client) func(context.Context) error {
	return func(ctx context.Context) error { return client.Ping(ctx, readpref.Primary()) }
}

// IsDuplicateKey reports a unique-index violation.
func IsDuplicateKey(err error) bool { return mongo.IsDuplicateKeyError(err) }

// IsNotFound reports an empty single-document result.
func IsNotFound(err error) bool { return errors.Is(err, mongo.ErrNoDocuments) }
