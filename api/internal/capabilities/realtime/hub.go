package realtime

import "sync"

// Hub fans messages out to the subscriptions of one process. Sending never blocks: a subscriber
// that leaves its buffer full loses the buffered events and gets one Resync event instead.
type Hub struct {
	buffer int

	mu     sync.RWMutex
	topics map[string]map[*Subscription]struct{}
	closed bool
}

// NewHub creates a Hub whose subscriptions buffer up to buffer events. Zero means DefaultBuffer.
func NewHub(buffer int) *Hub {
	if buffer <= 0 {
		buffer = DefaultBuffer
	}
	return &Hub{buffer: buffer, topics: make(map[string]map[*Subscription]struct{})}
}

// Subscription receives the events of one topic until it is closed.
type Subscription struct {
	hub   *Hub
	topic string

	// mu serializes senders and close. Only a holder of mu sends, so a send after draining fits.
	mu     sync.Mutex
	events chan Event
	closed bool
}

// Subscribe registers a subscription for exactly topic.
func (h *Hub) Subscribe(topic string) (*Subscription, error) {
	if err := validateTopic(topic); err != nil {
		return nil, err
	}
	subscription := &Subscription{hub: h, topic: topic, events: make(chan Event, h.buffer)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	if h.topics[topic] == nil {
		h.topics[topic] = make(map[*Subscription]struct{})
	}
	h.topics[topic][subscription] = struct{}{}
	return subscription, nil
}

// Dispatch delivers message to the subscriptions of its topic.
func (h *Hub) Dispatch(message Message) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for subscription := range h.topics[message.Topic] {
		subscription.offer(Event{Message: message})
	}
}

// ResyncAll tells every subscription that messages may have been missed.
func (h *Hub) ResyncAll() {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, subscriptions := range h.topics {
		for subscription := range subscriptions {
			subscription.resync()
		}
	}
}

// Len returns the number of open subscriptions.
func (h *Hub) Len() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	total := 0
	for _, subscriptions := range h.topics {
		total += len(subscriptions)
	}
	return total
}

// Close ends every subscription and rejects new ones.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for _, subscriptions := range h.topics {
		for subscription := range subscriptions {
			subscription.end()
		}
	}
	clear(h.topics)
}

func (h *Hub) remove(subscription *Subscription) {
	h.mu.Lock()
	defer h.mu.Unlock()
	subscriptions := h.topics[subscription.topic]
	delete(subscriptions, subscription)
	if len(subscriptions) == 0 {
		delete(h.topics, subscription.topic)
	}
}

// Events yields events in order. It is closed when the subscription or its broker is closed.
func (s *Subscription) Events() <-chan Event { return s.events }

// Close ends the subscription. It is safe to call more than once.
func (s *Subscription) Close() {
	s.hub.remove(s)
	s.end()
}

func (s *Subscription) offer(event Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	select {
	case s.events <- event:
	default:
		s.replaceWithResync()
	}
}

func (s *Subscription) resync() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.replaceWithResync()
	}
}

// replaceWithResync drops the unread events, which the resynchronization covers.
func (s *Subscription) replaceWithResync() {
	for {
		select {
		case <-s.events:
			continue
		default:
		}
		break
	}
	s.events <- Event{Resync: true}
}

func (s *Subscription) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
}
