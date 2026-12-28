package realtime

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hint(topic, id string) Message { return Message{Topic: topic, Type: "changed", ID: id} }

func next(t *testing.T, subscription *Subscription) (Event, bool) {
	t.Helper()
	select {
	case event, open := <-subscription.Events():
		return event, open
	case <-time.After(5 * time.Second):
		t.Fatal("no event arrived")
		return Event{}, false
	}
}

func assertQuiet(t *testing.T, subscription *Subscription) {
	t.Helper()
	select {
	case event, open := <-subscription.Events():
		t.Fatalf("unexpected event %+v (open=%v)", event, open)
	default:
	}
}

func TestMessageValidation(t *testing.T) {
	valid := Message{Topic: "notifications:user:7", Type: "created", ID: "81"}
	require.NoError(t, valid.Validate())
	require.NoError(t, Message{Topic: "a", Type: "b"}.Validate(), "an ID is optional")

	for name, message := range map[string]Message{
		"no topic":     {Type: "created"},
		"no type":      {Topic: "a"},
		"topic space":  {Topic: "a b", Type: "created"},
		"free text ID": {Topic: "a", Type: "created", ID: "Invoice paid"},
		"long topic":   {Topic: strings.Repeat("a", MaxTopicLength+1), Type: "created"},
		"long type":    {Topic: "a", Type: strings.Repeat("a", MaxTypeLength+1)},
		"long ID":      {Topic: "a", Type: "created", ID: strings.Repeat("1", MaxIDLength+1)},
	} {
		assert.ErrorIs(t, message.Validate(), ErrInvalidMessage, name)
	}
}

func TestSubscriberReceivesOnlyItsTopic(t *testing.T) {
	broker := NewMemory()
	alice, err := broker.Subscribe(context.Background(), "user:1")
	require.NoError(t, err)
	// A topic that is a prefix of another must not match it.
	bob, err := broker.Subscribe(context.Background(), "user:11")
	require.NoError(t, err)

	require.NoError(t, broker.Publish(context.Background(), hint("user:11", "9")))
	event, _ := next(t, bob)
	assert.Equal(t, Event{Message: hint("user:11", "9")}, event)
	assertQuiet(t, alice)
}

func TestSlowSubscriberResynchronizesWithoutBlockingOthers(t *testing.T) {
	const buffer = 4
	broker := NewMemory(WithBuffer(buffer))
	slow, err := broker.Subscribe(context.Background(), "topic")
	require.NoError(t, err)
	fast, err := broker.Subscribe(context.Background(), "topic")
	require.NoError(t, err)

	for id := range buffer * 3 {
		require.NoError(t, broker.Publish(context.Background(), hint("topic", strconv.Itoa(id))))
		event, _ := next(t, fast)
		assert.Equal(t, strconv.Itoa(id), event.Message.ID, "the fast subscriber sees every event")
	}

	event, _ := next(t, slow)
	assert.True(t, event.Resync, "lost events are replaced by one resync")
	unread := len(slow.Events())
	assert.Less(t, unread, buffer)
	for range unread {
		later, _ := next(t, slow)
		assert.False(t, later.Resync)
	}
	require.NoError(t, broker.Publish(context.Background(), hint("topic", "after")))
	event, _ = next(t, slow)
	assert.Equal(t, "after", event.Message.ID, "a subscriber that catches up keeps receiving")
}

func TestResyncAllReplacesUnreadEvents(t *testing.T) {
	hub := NewHub(8)
	subscription, err := hub.Subscribe("topic")
	require.NoError(t, err)
	hub.Dispatch(hint("topic", "1"))
	hub.ResyncAll()

	event, _ := next(t, subscription)
	assert.True(t, event.Resync)
	assertQuiet(t, subscription)
}

func TestCloseEndsSubscriptions(t *testing.T) {
	broker := NewMemory()
	first, err := broker.Subscribe(context.Background(), "topic")
	require.NoError(t, err)
	second, err := broker.Subscribe(context.Background(), "topic")
	require.NoError(t, err)

	first.Close()
	first.Close()
	_, open := next(t, first)
	assert.False(t, open)
	assert.Equal(t, 1, broker.hub.Len())

	require.NoError(t, broker.Shutdown(context.Background()))
	require.NoError(t, broker.Shutdown(context.Background()))
	_, open = next(t, second)
	assert.False(t, open)
	second.Close()
	_, err = broker.Subscribe(context.Background(), "topic")
	assert.ErrorIs(t, err, ErrClosed)
	assert.NoError(t, broker.Publish(context.Background(), hint("topic", "1")))
}

func TestConcurrentPublishSubscribeAndClose(t *testing.T) {
	broker := NewMemory(WithBuffer(2))
	var group sync.WaitGroup
	for worker := range 8 {
		group.Go(func() {
			for id := range 200 {
				subscription, err := broker.Subscribe(context.Background(), "topic")
				if err != nil {
					return
				}
				_ = broker.Publish(context.Background(), hint("topic", strconv.Itoa(id)))
				if worker%2 == 0 {
					broker.hub.ResyncAll()
				}
				subscription.Close()
			}
		})
	}
	group.Wait()
	assert.Zero(t, broker.hub.Len())
}

func TestMemoryWaitsForCommit(t *testing.T) {
	var hooks []func(context.Context)
	broker := NewMemory(WithAfterCommit(func(_ context.Context, fn func(context.Context)) {
		hooks = append(hooks, fn)
	}))
	subscription, err := broker.Subscribe(context.Background(), "topic")
	require.NoError(t, err)
	require.NoError(t, broker.Publish(context.Background(), hint("topic", "1")))
	assertQuiet(t, subscription)
	require.Len(t, hooks, 1)
	hooks[0](context.Background())
	event, _ := next(t, subscription)
	assert.Equal(t, "1", event.Message.ID)
}

func TestDisabledRefusesSubscriptions(t *testing.T) {
	broker := Disabled{}
	require.NoError(t, broker.Publish(context.Background(), hint("topic", "1")))
	_, err := broker.Subscribe(context.Background(), "topic")
	assert.ErrorIs(t, err, ErrUnavailable)
	assert.NoError(t, broker.Shutdown(context.Background()))
}

func TestLimiterBoundsTotalAndPerKey(t *testing.T) {
	limiter := NewLimiter(3, 2)
	releaseFirst, err := limiter.Acquire("alice")
	require.NoError(t, err)
	_, err = limiter.Acquire("alice")
	require.NoError(t, err)
	_, err = limiter.Acquire("alice")
	require.ErrorIs(t, err, ErrKeyLimit)
	_, err = limiter.Acquire("bob")
	require.NoError(t, err)
	_, err = limiter.Acquire("carol")
	require.ErrorIs(t, err, ErrTotalLimit)

	releaseFirst()
	releaseFirst()
	_, err = limiter.Acquire("carol")
	require.NoError(t, err)
	_, err = limiter.Acquire("dave")
	require.ErrorIs(t, err, ErrTotalLimit, "releasing twice must free one slot only")
}
