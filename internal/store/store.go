// Package store is the small view of object storage that the Go applications
// need, with an S3 implementation for the lab and an in-memory one for tests.
package store

import (
	"context"
	"errors"
)

// ErrNotFound is wrapped by the error of Get when no object has the key.
var ErrNotFound = errors.New("object not found")

// ObjectStore holds EDI files and timeline events.
type ObjectStore interface {
	// Put creates the object, or replaces the one with the same key.
	Put(ctx context.Context, key string, content []byte) error
	// Get returns the content of an object.
	Get(ctx context.Context, key string) ([]byte, error)
	// List returns the keys that start with prefix, in ascending order.
	List(ctx context.Context, prefix string) ([]string, error)
}
