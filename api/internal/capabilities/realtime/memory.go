package realtime

import "context"

// Memory is a Broker for one process. It suits tests and single-process deployments: a message
// published in another process, including a worker, never arrives.
type Memory struct {
	hub         *Hub
	afterCommit func(ctx context.Context, fn func(ctx context.Context))
}

var _ Broker = (*Memory)(nil)

// MemoryOption configures a Memory broker.
type MemoryOption func(*Memory)

// WithAfterCommit defers a message published inside a transaction until it commits. The
// composition root passes database.AfterCommit.
func WithAfterCommit(afterCommit func(ctx context.Context, fn func(ctx context.Context))) MemoryOption {
	return func(m *Memory) { m.afterCommit = afterCommit }
}

// WithBuffer sets how many events one subscriber may leave unread.
func WithBuffer(buffer int) MemoryOption {
	return func(m *Memory) { m.hub = NewHub(buffer) }
}

// NewMemory creates a process-local broker.
func NewMemory(options ...MemoryOption) *Memory {
	memory := &Memory{hub: NewHub(0)}
	for _, option := range options {
		option(memory)
	}
	return memory
}

// Publish delivers message to this process's subscribers.
func (m *Memory) Publish(ctx context.Context, message Message) error {
	if err := message.Validate(); err != nil {
		return err
	}
	if m.afterCommit == nil {
		m.hub.Dispatch(message)
		return nil
	}
	m.afterCommit(ctx, func(context.Context) { m.hub.Dispatch(message) })
	return nil
}

// Subscribe opens a subscription for topic.
func (m *Memory) Subscribe(_ context.Context, topic string) (*Subscription, error) {
	return m.hub.Subscribe(topic)
}

// Shutdown ends every subscription.
func (m *Memory) Shutdown(context.Context) error {
	m.hub.Close()
	return nil
}

// Disabled is a Broker that drops messages and refuses subscriptions with ErrUnavailable, so
// callers fall back to reading state on their own schedule.
type Disabled struct{}

var _ Broker = Disabled{}

// Publish validates and drops message.
func (Disabled) Publish(_ context.Context, message Message) error { return message.Validate() }

// Subscribe always returns ErrUnavailable.
func (Disabled) Subscribe(context.Context, string) (*Subscription, error) {
	return nil, ErrUnavailable
}

// Shutdown does nothing.
func (Disabled) Shutdown(context.Context) error { return nil }
