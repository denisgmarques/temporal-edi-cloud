// Package events is the timeline of the lab. There is no database: every event
// is one JSON object stored under events/<instanceId>/.
package events

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/store"
)

// Log writes and reads timeline events. It is safe for concurrent use.
type Log struct {
	objects store.ObjectStore

	// cache holds the events already fetched, by object key, so that a panel
	// refresh downloads only the new ones. An event overwritten by another
	// process is a retry of the same step, so the version read first is kept.
	mu    sync.Mutex
	cache map[string]contract.Event
}

// NewLog returns the event log kept in an object store.
func NewLog(objects store.ObjectStore) *Log {
	return &Log{objects: objects, cache: map[string]contract.Event{}}
}

// Write stores an event of an instance. Writing the same event id again
// replaces the event.
func (l *Log) Write(ctx context.Context, instanceID string, event contract.Event) error {
	if !validName(instanceID) || !validName(event.ID) {
		return fmt.Errorf("invalid instance id %q or event id %q", instanceID, event.ID)
	}
	content, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode event %q: %w", event.ID, err)
	}
	key := contract.EventKey(instanceID, event.ID)
	if err := l.objects.Put(ctx, key, content); err != nil {
		return fmt.Errorf("write event %q: %w", event.ID, err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.cache, key)
	return nil
}

// List returns the events of one instance, ordered by time and then by id.
func (l *Log) List(ctx context.Context, instanceID string) ([]contract.Event, error) {
	if !validName(instanceID) {
		return nil, fmt.Errorf("invalid instance id %q", instanceID)
	}
	keys, err := l.objects.List(ctx, contract.EventPrefix(instanceID))
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	events := make([]contract.Event, 0, len(keys))
	for _, key := range keys {
		event, err := l.read(ctx, key)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	// Times are compared as instants: as text, RFC 3339 values with different
	// offsets or fractions of a second do not sort correctly.
	slices.SortFunc(events, func(a, b contract.Event) int {
		return cmp.Or(a.Time.Compare(b.Time), strings.Compare(a.ID, b.ID))
	})
	return events, nil
}

func (l *Log) read(ctx context.Context, key string) (contract.Event, error) {
	l.mu.Lock()
	event, cached := l.cache[key]
	l.mu.Unlock()
	if cached {
		return event, nil
	}
	content, err := l.objects.Get(ctx, key)
	if err != nil {
		return contract.Event{}, fmt.Errorf("read event: %w", err)
	}
	if err := json.Unmarshal(content, &event); err != nil {
		return contract.Event{}, fmt.Errorf("decode event %q: %w", key, err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cache[key] = event
	return event, nil
}

// validName reports whether s can be one segment of an object key. A slash would
// let one instance reach into the events of another.
func validName(s string) bool {
	return s != "" && !strings.Contains(s, "/")
}
