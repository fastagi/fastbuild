package notification

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/realtime"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/database"
	infraevents "github.com/fastagi/fastbuild/api/internal/infra/events"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

const streamTestWait = 20 * time.Second

type fakeSessions struct{ err atomic.Pointer[error] }

func (f *fakeSessions) VerifySession(context.Context, string) error {
	if err := f.err.Load(); err != nil {
		return *err
	}
	return nil
}

func (f *fakeSessions) fail(err error) { f.err.Store(&err) }

// countingService answers only the unread count; the stream uses nothing else.
type countingService struct {
	Service
	unread atomic.Int64
}

func (s *countingService) UnreadCount(context.Context, uint) (int64, error) {
	return s.unread.Load(), nil
}

type countingEvents struct{ published int }

func (e *countingEvents) Publish(context.Context, infraevents.BasicEvent) error {
	e.published++
	return nil
}

type streamFixture struct {
	server   *httptest.Server
	broker   *realtime.Memory
	service  *countingService
	sessions *fakeSessions
	handler  *Handler
}

func newStreamFixture(t *testing.T, edit func(*config.Config)) *streamFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	if edit != nil {
		edit(cfg)
	}
	fixture := &streamFixture{
		broker:   realtime.NewMemory(realtime.WithBuffer(4)),
		service:  &countingService{},
		sessions: &fakeSessions{},
	}
	fixture.handler = NewHandler(cfg, fixture.service, fixture.broker, fixture.sessions)
	fixture.handler.streams.resyncSpread = 0
	fixture.handler.RegisterErrorMappings(response.DefaultErrorMapper)
	response.DefaultErrorMapper.Register(domain.ErrServiceUnavailable, http.StatusServiceUnavailable, domain.CodeServiceUnavailable)

	engine := gin.New()
	routes := router.New(engine)
	// Stands in for the user starter's middleware: the bearer value is the user ID.
	routes.MiddlewareGroup("auth", func(c *gin.Context) {
		id, err := strconv.ParseUint(strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer "), 10, 32)
		if err != nil {
			response.AbortWithCode(c, http.StatusUnauthorized, response.ErrorCodeUnauthorized, "Authentication required")
			return
		}
		c.Set("userID", uint(id))
		c.Set("authentication_session_id", "session-"+strconv.FormatUint(id, 10))
	})
	fixture.handler.RegisterRoutes(routes)
	fixture.server = httptest.NewServer(engine)
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (f *streamFixture) publish(t *testing.T, userID uint, change, id string) {
	t.Helper()
	require.NoError(t, f.broker.Publish(context.Background(),
		realtime.Message{Topic: UserTopic(userID), Type: change, ID: id}))
}

type streamClient struct {
	response *http.Response
	reader   *bufio.Reader
	cancel   context.CancelFunc
}

func (f *streamFixture) open(t *testing.T, userID uint) *streamClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), streamTestWait)
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, f.server.URL+"/notification-events", http.NoBody)
	require.NoError(t, err)
	if userID != 0 {
		request.Header.Set("Authorization", "Bearer "+strconv.FormatUint(uint64(userID), 10))
	}
	result, err := f.server.Client().Do(request)
	require.NoError(t, err)
	t.Cleanup(func() { _ = result.Body.Close() })
	return &streamClient{response: result, reader: bufio.NewReader(result.Body), cancel: cancel}
}

func (c *streamClient) next(t *testing.T) (event, data string) {
	t.Helper()
	for {
		line, err := c.reader.ReadString('\n')
		require.NoError(t, err, "stream ended early")
		line = strings.TrimSuffix(line, "\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		case line == "" && event != "":
			return event, data
		}
	}
}

func (c *streamClient) assertNext(t *testing.T, event, data string) {
	t.Helper()
	gotEvent, gotData := c.next(t)
	assert.Equal(t, event, gotEvent)
	assert.JSONEq(t, data, gotData)
}

func (c *streamClient) errorCode(t *testing.T) string {
	t.Helper()
	var body struct {
		ErrorCode string `json:"error_code"`
	}
	require.NoError(t, json.NewDecoder(c.reader).Decode(&body))
	return body.ErrorCode
}

func TestStreamSendsASnapshotAndOnlyTheUsersOwnChanges(t *testing.T) {
	fixture := newStreamFixture(t, nil)
	fixture.service.unread.Store(3)
	alice, bob := fixture.open(t, 1), fixture.open(t, 11)
	assert.Equal(t, http.StatusOK, alice.response.StatusCode)
	assert.Equal(t, "text/event-stream", alice.response.Header.Get("Content-Type"))
	assert.Equal(t, "no", alice.response.Header.Get("X-Accel-Buffering"))
	alice.assertNext(t, "snapshot", `{"unread_count":3}`)
	bob.assertNext(t, "snapshot", `{"unread_count":3}`)

	fixture.publish(t, 11, ChangeCreated, "81")
	fixture.publish(t, 1, ChangeReadThrough, "7")
	bob.assertNext(t, "changed", `{"type":"created","notification_id":81}`)
	// Alice's first event is her own: Bob's was published before it and never reached her.
	alice.assertNext(t, "changed", `{"type":"read_through","notification_id":7}`)
}

func TestStreamRequiresAuthentication(t *testing.T) {
	client := newStreamFixture(t, nil).open(t, 0)
	assert.Equal(t, http.StatusUnauthorized, client.response.StatusCode)
	assert.Equal(t, response.ErrorCodeUnauthorized, client.errorCode(t))
}

func TestStreamSendsHeartbeatsWhileIdle(t *testing.T) {
	fixture := newStreamFixture(t, nil)
	fixture.handler.streams.keepAlive = 10 * time.Millisecond
	client := fixture.open(t, 1)
	client.next(t)
	line, err := client.reader.ReadString('\n')
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(line, ":"), "want a comment line, got %q", line)
}

func TestStreamLimits(t *testing.T) {
	fixture := newStreamFixture(t, func(cfg *config.Config) {
		cfg.Realtime.MaxStreams, cfg.Realtime.MaxStreamsPerUser = 3, 2
	})
	first := fixture.open(t, 1)
	fixture.open(t, 1)

	refused := fixture.open(t, 1)
	assert.Equal(t, http.StatusTooManyRequests, refused.response.StatusCode)
	assert.Equal(t, "30", refused.response.Header.Get("Retry-After"))
	assert.Equal(t, domain.CodeNotificationStreamLimit, refused.errorCode(t))

	assert.Equal(t, http.StatusOK, fixture.open(t, 2).response.StatusCode)
	refused = fixture.open(t, 3)
	assert.Equal(t, http.StatusServiceUnavailable, refused.response.StatusCode)
	assert.Equal(t, "30", refused.response.Header.Get("Retry-After"))
	assert.Equal(t, domain.CodeNotificationStreamCapacity, refused.errorCode(t))

	first.cancel()
	assert.Eventually(t, func() bool {
		return fixture.open(t, 1).response.StatusCode == http.StatusOK
	}, streamTestWait, 10*time.Millisecond, "a closed stream frees its slot")
}

func TestStreamEndsWithItsSession(t *testing.T) {
	tests := []struct {
		name string
		err  error
		code string
	}{
		{"revoked or expired", domain.ErrAuthenticationRequired, response.ErrorCodeUnauthorized},
		{"account disabled", domain.ErrAccountDisabled, domain.CodeAccountDisabled},
		{"cannot be checked", domain.ErrServiceUnavailable, domain.CodeServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixture := newStreamFixture(t, func(cfg *config.Config) {
				cfg.Realtime.SessionCheckInterval = 10 * time.Millisecond
			})
			client := fixture.open(t, 1)
			client.next(t)
			fixture.sessions.fail(tt.err)
			event, data := client.next(t)
			assert.Equal(t, "error", event)
			assert.Contains(t, data, `"error_code":"`+tt.code+`"`)
			_, err := client.reader.ReadByte()
			assert.Error(t, err, "nothing follows the terminal event")
		})
	}
}

func TestStreamEndsCleanlyBeforeTheRouteLimit(t *testing.T) {
	fixture := newStreamFixture(t, func(cfg *config.Config) { cfg.Middleware.StreamMaxDuration = time.Second })
	client := fixture.open(t, 1)
	client.next(t)
	rest, err := client.reader.ReadString(0)
	assert.Equal(t, "EOF", err.Error(), "the body ends normally")
	assert.NotContains(t, rest, "event:", "reaching the limit is not an error")
}

func TestStreamSendsANewSnapshotAfterMissedEvents(t *testing.T) {
	fixture := newStreamFixture(t, nil)
	client := fixture.open(t, 1)
	client.next(t)
	fixture.service.unread.Store(9)
	// The four-event buffer overflows because publishing outruns the network writes. Publish until
	// the snapshot arrives rather than guess how many events that takes.
	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				_ = fixture.broker.Publish(context.Background(), realtime.Message{Topic: UserTopic(1), Type: ChangeCreated})
			}
		}
	}()
	defer func() { close(stop); <-stopped }()
	for {
		event, data := client.next(t)
		if event == "snapshot" {
			assert.JSONEq(t, `{"unread_count":9}`, data)
			return
		}
	}
}

func TestStreamIsRefusedWithoutEventDelivery(t *testing.T) {
	fixture := newStreamFixture(t, nil)
	fixture.handler.streams.changes = realtime.Disabled{}
	client := fixture.open(t, 1)
	assert.Equal(t, http.StatusServiceUnavailable, client.response.StatusCode)
	assert.Equal(t, domain.CodeServiceUnavailable, client.errorCode(t))
}

func TestStreamLeavesNoGoroutineBehind(t *testing.T) {
	fixture := newStreamFixture(t, nil)
	clients := make([]*streamClient, 5)
	for index := range clients {
		clients[index] = fixture.open(t, uint(index+1))
		clients[index].next(t)
	}
	streams := func() int {
		stacks := make([]byte, 4<<20)
		return strings.Count(string(stacks[:runtime.Stack(stacks, true)]), "(*streamServer).relay(")
	}
	require.Equal(t, len(clients), streams())
	for _, client := range clients {
		client.cancel()
	}
	assert.Eventually(t, func() bool { return streams() == 0 }, streamTestWait, 10*time.Millisecond)

	last := fixture.open(t, 1)
	last.next(t)
	require.NoError(t, fixture.broker.Shutdown(context.Background()))
	event, data := last.next(t)
	assert.Equal(t, "error", event)
	assert.Contains(t, data, domain.CodeServiceUnavailable)
}

func TestNotificationChangesPublishHintsWithTheirTransaction(t *testing.T) {
	service, db, _, _ := newNotificationTestService(t)
	broker := realtime.NewMemory(realtime.WithAfterCommit(database.AfterCommit))
	service.store = NewRepository(db, broker)
	events := &countingEvents{}
	service.events = events
	alice, bob := createNotificationTestUser(t, db, "alice"), createNotificationTestUser(t, db, "bob")
	ctx := context.Background()
	hints, err := broker.Subscribe(ctx, UserTopic(alice))
	require.NoError(t, err)
	expect := func(change string, id uint) {
		t.Helper()
		select {
		case event := <-hints.Events():
			assert.Equal(t, realtime.Message{
				Topic: UserTopic(alice), Type: change, ID: strconv.FormatUint(uint64(id), 10),
			}, event.Message)
		default:
			t.Fatalf("no %s hint", change)
		}
	}
	quiet := func(reason string) {
		t.Helper()
		assert.Empty(t, hints.Events(), reason)
	}

	created, err := service.Publish(ctx, testPublication(alice, "one"))
	require.NoError(t, err)
	expect(ChangeCreated, created.ID)
	_, err = service.Publish(ctx, testPublication(alice, "one"))
	require.NoError(t, err)
	quiet("an idempotent replay changes nothing")
	emailOnly := testPublication(alice, "email-only")
	emailOnly.Channels = []domain.NotificationChannel{domain.NotificationChannelEmail}
	_, err = service.Publish(ctx, emailOnly)
	require.NoError(t, err)
	quiet("an email-only notification is not in the center")

	_, err = service.ReplaceReadState(ctx, alice, created.ID, true)
	require.NoError(t, err)
	expect(ChangeUpdated, created.ID)
	_, err = service.ReplaceReadState(ctx, bob, created.ID, true)
	require.ErrorIs(t, err, domain.ErrNotificationNotFound)
	_, _, err = service.MarkReadThrough(ctx, alice, created.ID)
	require.NoError(t, err)
	quiet("nothing was unread")
	_, err = service.ReplaceReadState(ctx, alice, created.ID, false)
	require.NoError(t, err)
	expect(ChangeUpdated, created.ID)
	_, _, err = service.MarkReadThrough(ctx, alice, created.ID)
	require.NoError(t, err)
	expect(ChangeReadThrough, created.ID)

	events.published = 0
	// A publication made in the caller's transaction, with its hint, shares that transaction's fate.
	rolledBack := errors.New("rolled back")
	err = database.RunInTransaction(ctx, db, func(ctx context.Context) error {
		_, publishErr := service.Publish(ctx, testPublication(alice, "rolled-back"))
		require.NoError(t, publishErr)
		return rolledBack
	})
	require.ErrorIs(t, err, rolledBack)
	quiet("the transaction rolled back")
	assert.Zero(t, events.published, "notification.created must not announce a rolled-back row")
	var count int64
	require.NoError(t, db.Model(&NotificationPO{}).Where("idempotency_key = ?", "rolled-back").Count(&count).Error)
	assert.Zero(t, count)

	var committed *domain.Notification
	require.NoError(t, database.RunInTransaction(ctx, db, func(ctx context.Context) error {
		var publishErr error
		committed, publishErr = service.Publish(ctx, testPublication(alice, "committed"))
		quiet("the transaction has not committed yet")
		return publishErr
	}))
	expect(ChangeCreated, committed.ID)
	assert.Equal(t, 1, events.published)
}
