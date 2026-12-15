package events

import (
	"context"
	"log/slog"
	"runtime/debug"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
)

// EventBus handles event publishing and subscription with priority support,
// wildcard matching, and middleware
type EventBus struct {
	mu         sync.RWMutex
	handlers   []handlerEntry
	middleware []EventMiddleware
	closed     bool
	// inFlight counts asynchronous deliveries so Shutdown can wait for them.
	inFlight sync.WaitGroup
	// afterCommit postpones asynchronous deliveries published inside a transaction. Nil starts
	// them immediately.
	afterCommit AfterCommitFunc
}

// AfterCommitFunc runs fn once the transaction carried by ctx has committed and drops it when that
// transaction rolls back. Without a transaction in ctx it must call fn(ctx) before returning.
// database.AfterCommit satisfies it.
type AfterCommitFunc func(ctx context.Context, fn func(ctx context.Context))

// Option configures an EventBus.
type Option func(*EventBus)

// WithAfterCommit makes the bus transaction-aware. An event published with a transaction context
// reaches its async-subscribed handlers, and PublishAsync delivers at all, only after that
// transaction commits; a rollback drops those deliveries. Handlers subscribed synchronously still
// run inline, inside the publisher's transaction.
//
// Shutdown waits for a deferred delivery only once its transaction has committed. A delivery
// whose transaction commits after the bus was closed is dropped and logged.
func WithAfterCommit(afterCommit AfterCommitFunc) Option {
	return func(b *EventBus) { b.afterCommit = afterCommit }
}

// EventMiddleware wraps event handling for cross-cutting concerns
type EventMiddleware func(next EventHandler) EventHandler

// NewEventBus creates a new event bus
func NewEventBus(opts ...Option) *EventBus {
	bus := &EventBus{
		handlers:   make([]handlerEntry, 0),
		middleware: make([]EventMiddleware, 0),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(bus)
		}
	}
	return bus
}

// Subscribe registers a handler for an event pattern with optional configuration.
// Patterns support glob-style matching (e.g., "user.*", "*.created", "*").
// Returns a Subscription that can be used to unsubscribe.
func (b *EventBus) Subscribe(pattern string, handler EventHandler, opts ...SubscribeOption) Subscription {
	options := &subscribeOptions{
		priority: 0,
		async:    false,
	}
	for _, opt := range opts {
		opt(options)
	}

	entry := handlerEntry{
		id:       uuid.New().String(),
		pattern:  pattern,
		handler:  handler,
		priority: options.priority,
		async:    options.async,
	}

	b.mu.Lock()
	b.handlers = append(b.handlers, entry)
	// Sort handlers by priority (higher first)
	sort.SliceStable(b.handlers, func(i, j int) bool {
		return b.handlers[i].priority > b.handlers[j].priority
	})
	b.mu.Unlock()

	return &subscription{
		id:      entry.id,
		pattern: pattern,
		bus:     b,
	}
}

// Unsubscribe removes a subscription by its Subscription interface
func (b *EventBus) Unsubscribe(sub Subscription) {
	b.unsubscribeByID(sub.ID())
}

// unsubscribeByID removes a handler by its unique ID
func (b *EventBus) unsubscribeByID(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for i, entry := range b.handlers {
		if entry.id == id {
			b.handlers = append(b.handlers[:i], b.handlers[i+1:]...)
			return
		}
	}
}

// Use adds middleware to the event bus. Middleware is executed in order.
func (b *EventBus) Use(middleware ...EventMiddleware) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.middleware = append(b.middleware, middleware...)
}

// Publish sends an event to all matching subscribers synchronously. Handlers subscribed with
// WithAsync start in their own goroutine; with WithAfterCommit configured and a transaction in
// ctx they start only after it commits.
// If the event does not satisfy the infra.Event interface, it is automatically wrapped with metadata.
func (b *EventBus) Publish(ctx context.Context, e BasicEvent) error {
	b.mu.RLock()
	if b.closed {
		b.mu.RUnlock()
		return ErrEventBusClosed
	}
	return b.dispatchLocked(ctx, e)
}

// dispatchLocked delivers one event. The caller holds the read lock and has checked that the bus
// is open; the lock is released before any handler runs.
func (b *EventBus) dispatchLocked(ctx context.Context, e BasicEvent) error {
	// Ensure event has metadata by wrapping if necessary
	event := Wrap(e)

	// Find matching handlers
	matchingHandlers := b.findMatchingHandlers(event.EventName())
	middleware := make([]EventMiddleware, len(b.middleware))
	copy(middleware, b.middleware)
	// Count asynchronous deliveries while the lock still excludes Shutdown, so Shutdown never
	// starts waiting before a delivery it must wait for has been counted.
	for _, entry := range matchingHandlers {
		if entry.async {
			b.inFlight.Add(1)
		}
	}
	b.mu.RUnlock()

	// Execute handlers in priority order. After the first failure or cancellation nothing else
	// starts, but every counted asynchronous delivery is still released.
	var firstErr error
	for _, entry := range matchingHandlers {
		if firstErr == nil {
			firstErr = ctx.Err()
		}
		if firstErr != nil {
			if entry.async {
				b.inFlight.Done()
			}
			continue
		}

		// Build middleware chain for this handler
		handler := b.buildMiddlewareChain(entry.handler, middleware)

		if entry.async {
			// Async handlers don't block; errors are logged but not propagated.
			b.startAsync(ctx, event.EventName(), func(deliveryCtx context.Context) {
				defer recoverAsyncHandler(deliveryCtx, event)
				if err := handler(deliveryCtx, event); err != nil {
					slog.ErrorContext(deliveryCtx, "events.async_handler_failed",
						"event", event.EventName(),
						"error", err,
					)
				}
			})
			continue
		}

		// Sync handlers block and propagate errors
		firstErr = handler(ctx, event)
	}

	return firstErr
}

// Asynchronous delivery states, see startAsync.
const (
	asyncDeliveryPending int32 = iota
	asyncDeliveryInline
	asyncDeliveryDeferred
)

// startAsync runs deliver in its own goroutine. The caller has already counted the delivery in
// inFlight. Without a transaction that count is released when deliver returns. Inside one, the
// delivery waits for the commit: the count is released now, because a rollback would never
// release it, and taken again when the commit hook runs.
func (b *EventBus) startAsync(ctx context.Context, eventName string, deliver func(context.Context)) {
	launch := func(deliveryCtx context.Context) {
		go func() {
			defer b.inFlight.Done()
			deliver(deliveryCtx)
		}()
	}
	if b.afterCommit == nil {
		launch(ctx)
		return
	}

	var state atomic.Int32
	b.afterCommit(ctx, func(commitCtx context.Context) {
		if state.CompareAndSwap(asyncDeliveryPending, asyncDeliveryInline) {
			launch(commitCtx)
			return
		}
		b.mu.RLock()
		if b.closed {
			b.mu.RUnlock()
			slog.WarnContext(commitCtx, "events.deferred_delivery_dropped",
				"event", eventName,
				"reason", "event bus closed before the transaction committed",
			)
			return
		}
		b.inFlight.Add(1)
		b.mu.RUnlock()
		launch(commitCtx)
	})
	if state.CompareAndSwap(asyncDeliveryPending, asyncDeliveryDeferred) {
		b.inFlight.Done()
	}
}

// recoverAsyncHandler keeps a panicking asynchronous handler from terminating the process.
func recoverAsyncHandler(ctx context.Context, e Event) {
	if recovered := recover(); recovered != nil {
		slog.ErrorContext(ctx, "events.async_handler_panicked",
			"event", e.EventName(),
			"panic", recovered,
			"stack", string(debug.Stack()),
		)
	}
}

// PublishAsync sends an event to all matching subscribers asynchronously.
// Does not wait for handlers to complete and does not return errors. Shutdown waits for it.
// With WithAfterCommit configured and a transaction in ctx, the whole delivery, synchronous
// handlers included, waits for the commit and runs outside the transaction.
func (b *EventBus) PublishAsync(ctx context.Context, e BasicEvent) {
	b.mu.RLock()
	if b.closed {
		b.mu.RUnlock()
		return
	}
	b.inFlight.Add(1)
	b.mu.RUnlock()

	b.startAsync(ctx, e.EventName(), func(deliveryCtx context.Context) {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.ErrorContext(deliveryCtx, "events.async_publish_panicked",
					"event", e.EventName(),
					"panic", recovered,
					"stack", string(debug.Stack()),
				)
			}
		}()
		// Deliver even if Shutdown began after this publish was accepted.
		b.mu.RLock()
		_ = b.dispatchLocked(deliveryCtx, e) //nolint:errcheck // fire-and-forget by API contract
	})
}

// findMatchingHandlers returns all handlers that match the event name
func (b *EventBus) findMatchingHandlers(eventName string) []handlerEntry {
	var matching []handlerEntry
	for _, entry := range b.handlers {
		if matchPattern(entry.pattern, eventName) {
			matching = append(matching, entry)
		}
	}
	return matching
}

// buildMiddlewareChain wraps a handler with all middleware
func (b *EventBus) buildMiddlewareChain(handler EventHandler, middleware []EventMiddleware) EventHandler {
	// Apply middleware in reverse order so they execute in registration order
	for i := len(middleware) - 1; i >= 0; i-- {
		handler = middleware[i](handler)
	}
	return handler
}

// HasSubscribers checks if an event has any matching subscribers
func (b *EventBus) HasSubscribers(eventName string) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()

	for _, entry := range b.handlers {
		if matchPattern(entry.pattern, eventName) {
			return true
		}
	}
	return false
}

// Close closes the event bus, preventing further publishing
func (b *EventBus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
}

// Shutdown closes the bus and waits for asynchronous deliveries that were already accepted. It
// returns the context error when they do not finish in time.
func (b *EventBus) Shutdown(ctx context.Context) error {
	b.Close()
	done := make(chan struct{})
	go func() {
		b.inFlight.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Clear removes all handlers and middleware
func (b *EventBus) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers = make([]handlerEntry, 0)
	b.middleware = make([]EventMiddleware, 0)
}

// HandlerCount returns the number of registered handlers
func (b *EventBus) HandlerCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.handlers)
}
