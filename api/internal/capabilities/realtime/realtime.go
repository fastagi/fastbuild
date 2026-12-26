// Package realtime is a product-neutral publish/subscribe capability for small change hints.
//
// A message says that something changed: a topic, an event type, and an identifier. It never
// carries content, because every process that listens receives it and because the PostgreSQL
// transport limits one payload to 8000 bytes. A subscriber reads the current state through the
// owning service, which applies the ordinary authorization.
//
// Delivery is best effort. Whenever a subscriber may have missed messages (it was too slow, or the
// transport reconnected) it receives one Event with Resync set and must read the state again.
// Work that must not be lost belongs in a durable queue row, not here.
package realtime

import (
	"context"
	"errors"
	"fmt"
	"regexp"
)

const (
	// MaxTopicLength bounds a topic.
	MaxTopicLength = 200
	// MaxTypeLength bounds an event type.
	MaxTypeLength = 100
	// MaxIDLength bounds an identifier.
	MaxIDLength = 100
	// DefaultBuffer is how many events one subscriber may leave unread before it must resynchronize.
	DefaultBuffer = 32
)

var (
	// ErrInvalidMessage reports a topic, type, or ID that is empty where required, too long, or not
	// a plain identifier.
	ErrInvalidMessage = errors.New("realtime: message is invalid")
	// ErrUnavailable means events cannot be delivered now, so a subscription would stay silent.
	ErrUnavailable = errors.New("realtime: event delivery is unavailable")
	// ErrClosed means the broker was shut down.
	ErrClosed = errors.New("realtime: broker is closed")
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// Message is one change hint. All fields are code-owned identifiers or record IDs.
type Message struct {
	Topic string `json:"topic"`
	Type  string `json:"type"`
	// ID names the changed record. It may be empty when the hint covers more than one.
	ID string `json:"id,omitempty"`
}

// Validate rejects a message that could not be carried by every transport.
func (m Message) Validate() error {
	if err := validateTopic(m.Topic); err != nil {
		return err
	}
	if len(m.Type) > MaxTypeLength || !identifier.MatchString(m.Type) {
		return fmt.Errorf("%w: type", ErrInvalidMessage)
	}
	if m.ID != "" && (len(m.ID) > MaxIDLength || !identifier.MatchString(m.ID)) {
		return fmt.Errorf("%w: id", ErrInvalidMessage)
	}
	return nil
}

func validateTopic(topic string) error {
	if len(topic) > MaxTopicLength || !identifier.MatchString(topic) {
		return fmt.Errorf("%w: topic", ErrInvalidMessage)
	}
	return nil
}

// Event is what a subscriber receives: a message, or an instruction to read the state again.
type Event struct {
	// Resync means messages may have been missed. Message is empty.
	Resync  bool
	Message Message
}

// Publisher sends hints. A message published inside a database transaction is delivered only after
// that transaction commits, and never when it rolls back.
type Publisher interface {
	Publish(ctx context.Context, message Message) error
}

// Subscriber opens subscriptions. Subscribe before reading the initial state, so a change between
// the two is not missed.
type Subscriber interface {
	Subscribe(ctx context.Context, topic string) (*Subscription, error)
}

// Broker is one process's connection to the event transport.
type Broker interface {
	Publisher
	Subscriber
	// Shutdown ends every subscription and stops background work. It is safe to call twice.
	Shutdown(ctx context.Context) error
}
