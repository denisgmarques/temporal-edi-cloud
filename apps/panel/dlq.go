package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/events"
	"temporal-edi-cloud/internal/store"
)

// maxPeeks limits the receive calls of one poll; each returns up to 10 messages.
const maxPeeks = 10

// DeadLetter is one message of the dead-letter queue.
type DeadLetter struct {
	MessageID string
	Body      string
}

// DeadLetterQueue can only look at the queue: there is deliberately no way to
// delete a message.
type DeadLetterQueue interface {
	// Peek receives some messages and hides them from further receives for the
	// visibility timeout, after which they are visible again.
	Peek(ctx context.Context, visibility time.Duration) ([]DeadLetter, error)
}

// sqsQueue is the dead-letter queue in SQS.
type sqsQueue struct {
	client *sqs.Client
	url    string
}

var _ DeadLetterQueue = (*sqsQueue)(nil)

func (q *sqsQueue) Peek(ctx context.Context, visibility time.Duration) ([]DeadLetter, error) {
	out, err := q.client.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl:            aws.String(q.url),
		MaxNumberOfMessages: 10,
		VisibilityTimeout:   int32(visibility / time.Second),
	})
	if err != nil {
		return nil, fmt.Errorf("receive from the dead-letter queue: %w", err)
	}
	letters := make([]DeadLetter, 0, len(out.Messages))
	for _, message := range out.Messages {
		letters = append(letters, DeadLetter{MessageID: aws.ToString(message.MessageId), Body: aws.ToString(message.Body)})
	}
	return letters, nil
}

// peekVisibility is shorter than the refresh interval, so that the messages are
// visible again at the next poll. One second is the minimum: the SDK does not
// send a zero, and the queue default would apply instead.
func peekVisibility(refresh time.Duration) time.Duration {
	return max(refresh-time.Second, time.Second)
}

// Watcher adds a timeline event for every message of the current instance that
// shows up in the dead-letter queue. It is not safe for concurrent use.
type Watcher struct {
	queue      DeadLetterQueue
	objects    store.ObjectStore
	events     *events.Log
	instanceID string
	interval   time.Duration
	now        func() time.Time
	// done holds the ids of the messages that need no further attention.
	done map[string]bool
}

// NewWatcher returns a watcher that polls once per refresh interval.
func NewWatcher(queue DeadLetterQueue, objects store.ObjectStore, instanceID string, interval time.Duration) *Watcher {
	return &Watcher{
		queue:      queue,
		objects:    objects,
		events:     events.NewLog(objects),
		instanceID: instanceID,
		interval:   interval,
		now:        time.Now,
		done:       map[string]bool{},
	}
}

// Run polls until the context ends. A failure is logged and tried again later.
func (w *Watcher) Run(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		if err := w.Poll(ctx); err != nil {
			log.Printf("dead-letter watcher: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Poll looks through the queue once. It stops as soon as a receive brings
// nothing that this poll has not seen.
func (w *Watcher) Poll(ctx context.Context) error {
	seen := map[string]bool{}
	for range maxPeeks {
		letters, err := w.queue.Peek(ctx, peekVisibility(w.interval))
		if err != nil {
			return err
		}
		fresh := false
		for _, letter := range letters {
			if seen[letter.MessageID] {
				continue
			}
			seen[letter.MessageID] = true
			fresh = true
			if err := w.note(ctx, letter); err != nil {
				return err
			}
		}
		if !fresh {
			break
		}
	}
	return nil
}

// note records a dead letter, once per message id.
func (w *Watcher) note(ctx context.Context, letter DeadLetter) error {
	if w.done[letter.MessageID] {
		return nil
	}
	key := w.currentKey(letter.Body)
	if key == "" {
		w.done[letter.MessageID] = true // not about a file of this instance
		return nil
	}
	id := contract.SourcePanel + "-" + contract.EventDeadLettered + "-" + letter.MessageID
	// After a restart of the panel the event may exist already; keep its time.
	switch _, err := w.objects.Get(ctx, contract.EventKey(w.instanceID, id)); {
	case err == nil:
		w.done[letter.MessageID] = true
		return nil
	case !errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("look up the event of message %s: %w", letter.MessageID, err)
	}
	// A broken file has no order number.
	parsed, _ := contract.ParseFileKey(key)
	err := w.events.Write(ctx, w.instanceID, contract.Event{
		ID:          id,
		Time:        w.now().UTC(),
		Source:      contract.SourcePanel,
		Type:        contract.EventDeadLettered,
		Message:     "Message moved to the dead-letter queue",
		OrderNumber: parsed.OrderNumber,
		Key:         key,
	})
	if err != nil {
		return err
	}
	w.done[letter.MessageID] = true
	return nil
}

// currentKey returns the key of the first file of the current instance named in
// an S3 notification, or "" when there is none.
func (w *Watcher) currentKey(body string) string {
	var notification contract.S3Notification
	if err := json.Unmarshal([]byte(body), &notification); err != nil {
		return ""
	}
	for _, record := range notification.Records {
		key, err := url.QueryUnescape(record.S3.Object.Key)
		if err != nil {
			continue
		}
		if strings.HasPrefix(key, contract.PurchaseOrderPrefix(w.instanceID)) ||
			strings.HasPrefix(key, contract.AcknowledgmentPrefix(w.instanceID)) {
			return key
		}
	}
	return ""
}
