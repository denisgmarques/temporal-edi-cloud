package events

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/store"
)

const (
	instanceID = "i-0123456789abcdef0"
	// otherInstanceID starts with instanceID, to catch a prefix without "/".
	otherInstanceID = instanceID + "1"
)

var start = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func event(id string, at time.Time) contract.Event {
	return contract.Event{ID: id, Time: at, Source: contract.SourceRetailer, Type: contract.EventOrderCreated, Message: id}
}

func write(t *testing.T, log *Log, instance string, events ...contract.Event) {
	t.Helper()
	for _, e := range events {
		if err := log.Write(context.Background(), instance, e); err != nil {
			t.Fatal(err)
		}
	}
}

func list(t *testing.T, log *Log, instance string) []contract.Event {
	t.Helper()
	events, err := log.List(context.Background(), instance)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func ids(events []contract.Event) []string {
	var result []string
	for _, e := range events {
		result = append(result, e.ID)
	}
	return result
}

// countingStore counts the downloads, to observe the read cache.
type countingStore struct {
	*store.Memory
	gets int
}

func (s *countingStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.gets++
	return s.Memory.Get(ctx, key)
}

func TestListOrdersByParsedTimeThenID(t *testing.T) {
	log := NewLog(store.NewMemory())
	write(t, log, instanceID,
		event("a-last", start.Add(time.Minute)),
		// As text, ".5Z" sorts before "Z" although it is later.
		event("b-half-second", start.Add(500*time.Millisecond)),
		event("d-tie", start),
		event("c-tie", start),
		// 08:59:59-03:00 is one second before the start, in another offset.
		event("e-first", start.Add(-time.Second).In(time.FixedZone("", -3*60*60))),
	)

	got := ids(list(t, log, instanceID))
	want := []string{"e-first", "c-tie", "d-tie", "b-half-second", "a-last"}
	if !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
}

func TestWritingTheSameIDOverwrites(t *testing.T) {
	objects := store.NewMemory()
	log := NewLog(objects)
	first := event("same", start)
	write(t, log, instanceID, first)
	list(t, log, instanceID) // fill the cache

	quantity := 0
	second := first
	second.Message, second.Quantity = "written again", &quantity
	write(t, log, instanceID, second)

	for name, reader := range map[string]*Log{"writer": log, "fresh reader": NewLog(objects)} {
		got := list(t, reader, instanceID)
		if len(got) != 1 {
			t.Fatalf("%s: %d events, want 1", name, len(got))
		}
		if got[0].Message != "written again" || got[0].Quantity == nil || *got[0].Quantity != 0 {
			t.Errorf("%s: got %+v", name, got[0])
		}
	}
}

func TestListNeverReturnsAnotherInstance(t *testing.T) {
	objects := store.NewMemory()
	log := NewLog(objects)
	write(t, log, instanceID, event("mine", start))
	write(t, log, otherInstanceID, event("theirs", start))

	for instance, want := range map[string]string{instanceID: "mine", otherInstanceID: "theirs"} {
		if got := ids(list(t, log, instance)); !slices.Equal(got, []string{want}) {
			t.Errorf("instance %s lists %v, want [%s]", instance, got, want)
		}
	}
	if got := list(t, log, "i-none"); len(got) != 0 {
		t.Errorf("unknown instance lists %v", ids(got))
	}

	keys, err := objects.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"events/" + instanceID + "/mine.json", "events/" + otherInstanceID + "/theirs.json"}
	if !slices.Equal(keys, want) {
		t.Errorf("stored keys %v, want %v", keys, want)
	}
}

func TestInvalidNamesAreRefused(t *testing.T) {
	log := NewLog(store.NewMemory())
	for _, instance := range []string{"", "a/b"} {
		if err := log.Write(context.Background(), instance, event("id", start)); err == nil {
			t.Errorf("write accepted instance id %q", instance)
		}
		if _, err := log.List(context.Background(), instance); err == nil {
			t.Errorf("list accepted instance id %q", instance)
		}
	}
	for _, id := range []string{"", "../other"} {
		if err := log.Write(context.Background(), instanceID, event(id, start)); err == nil {
			t.Errorf("write accepted event id %q", id)
		}
	}
}

func TestFetchedEventsAreCached(t *testing.T) {
	objects := &countingStore{Memory: store.NewMemory()}
	log := NewLog(objects)
	write(t, log, instanceID, event("one", start))
	list(t, log, instanceID)
	write(t, log, instanceID, event("two", start.Add(time.Second)))

	if got := ids(list(t, log, instanceID)); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("listed %v", got)
	}
	if objects.gets != 2 {
		t.Errorf("%d downloads, want one per event", objects.gets)
	}
}

// The Java supplier writes events too: its JSON must be readable here.
func TestSharedEventFixtureIsListed(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "testdata", "contracts", "event.json"))
	if err != nil {
		t.Fatal(err)
	}
	objects := store.NewMemory()
	key := contract.EventKey(instanceID, "PO261204120000A1B2C3-supplier-awaiting_decision")
	if err := objects.Put(context.Background(), key, content); err != nil {
		t.Fatal(err)
	}

	got := list(t, NewLog(objects), instanceID)
	if len(got) != 1 || got[0].Type != contract.EventAwaitingDecision || !got[0].Time.Equal(start.Add(time.Minute)) {
		t.Errorf("listed %+v", got)
	}
}

func TestMemoryStoreReportsMissingObjectsAndKeepsCopies(t *testing.T) {
	ctx := context.Background()
	objects := store.NewMemory()
	if _, err := objects.Get(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("get of a missing object: %v", err)
	}

	content := []byte("abc")
	if err := objects.Put(ctx, "key", content); err != nil {
		t.Fatal(err)
	}
	content[0] = 'x'
	read, err := objects.Get(ctx, "key")
	if err != nil {
		t.Fatal(err)
	}
	read[1] = 'x'
	if again, _ := objects.Get(ctx, "key"); string(again) != "abc" {
		t.Errorf("stored content changed to %q", again)
	}
}
