package notification

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/capabilities/realtime"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/modules/user"
	httphandler "github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// Change types carried by a hint and by the "changed" stream event.
const (
	// ChangeCreated announces a new in-app notification.
	ChangeCreated = "created"
	// ChangeUpdated announces a replaced read state.
	ChangeUpdated = "updated"
	// ChangeReadThrough announces that notifications up to the ID were marked read.
	ChangeReadThrough = "read_through"
	// ChangeDeleted is for a downstream retention job. The starter itself deletes nothing.
	ChangeDeleted = "deleted"
)

// Events of the notification stream.
const (
	streamEventSnapshot = "snapshot"
	streamEventChanged  = "changed"
)

const (
	streamWriteTimeout = 10 * time.Second
	// streamResyncSpread keeps every open stream from reading its unread count at the same moment
	// after the event transport reconnects.
	streamResyncSpread = 2 * time.Second
	streamRetryAfter   = "30"
)

// UserTopic is the realtime topic of one user's notification changes. Code that changes
// notification rows outside this starter publishes to it in the same transaction:
//
//	broker.Publish(ctx, realtime.Message{Topic: notification.UserTopic(userID), Type: notification.ChangeDeleted})
func UserTopic(userID uint) string {
	return "notifications:user:" + strconv.FormatUint(uint64(userID), 10)
}

func (r *repository) publishChange(ctx context.Context, userID uint, change string, id uint) error {
	if r.changes == nil {
		return nil
	}
	return r.changes.Publish(ctx, realtime.Message{
		Topic: UserTopic(userID),
		Type:  change,
		ID:    strconv.FormatUint(uint64(id), 10),
	})
}

// NotificationChangedEvent is the data of a "changed" event. It names what changed and carries no
// notification content.
type NotificationChangedEvent struct {
	Type           string `json:"type"`
	NotificationID uint   `json:"notification_id,omitempty"`
}

// streamServer serves the notification event stream of one process.
type streamServer struct {
	service      Service
	changes      realtime.Subscriber
	sessions     domain.SessionVerifier
	limiter      *realtime.Limiter
	maxDuration  time.Duration
	sessionCheck time.Duration
	resyncSpread time.Duration
	keepAlive    time.Duration
}

func newStreamServer(
	cfg *config.Config,
	service Service,
	changes realtime.Subscriber,
	sessions domain.SessionVerifier,
) *streamServer {
	if cfg == nil {
		cfg = &config.Config{}
	}
	maxDuration := cfg.Middleware.StreamMaxDuration
	if maxDuration <= 0 || maxDuration > config.MaxStreamMaxDuration {
		maxDuration = config.DefaultStreamMaxDuration
	}
	return &streamServer{
		service:  service,
		changes:  changes,
		sessions: sessions,
		limiter: realtime.NewLimiter(
			positiveOr(cfg.Realtime.MaxStreams, config.DefaultRealtimeMaxStreams),
			positiveOr(cfg.Realtime.MaxStreamsPerUser, config.DefaultRealtimeMaxStreamsPerUser),
		),
		maxDuration:  maxDuration,
		sessionCheck: positiveOr(cfg.Realtime.SessionCheckInterval, config.DefaultRealtimeSessionCheckInterval),
		resyncSpread: streamResyncSpread,
	}
}

func positiveOr[T int | time.Duration](value, fallback T) T {
	if value > 0 {
		return value
	}
	return fallback
}

// Events streams change hints for the signed-in user's own notifications.
func (h *Handler) Events(c *gin.Context) {
	userID, ok := httphandler.GetUserID(c)
	if !ok {
		return
	}
	sessionID, ok := user.AuthenticatedSessionID(c)
	if !ok {
		response.HandleError(c, "Authentication required", domain.ErrAuthenticationRequired)
		return
	}
	if err := h.streams.serve(c, userID, sessionID); err != nil {
		if errors.Is(err, domain.ErrNotificationStreamLimit) || errors.Is(err, domain.ErrNotificationStreamCapacity) {
			c.Header("Retry-After", streamRetryAfter)
		}
		response.HandleError(c, "Failed to open the notification stream", err)
	}
}

// serve returns an error only while no stream has started.
func (s *streamServer) serve(c *gin.Context, userID uint, sessionID string) error {
	ctx := c.Request.Context()
	if s.changes == nil || s.sessions == nil {
		return domain.ErrServiceUnavailable
	}
	release, err := s.limiter.Acquire(strconv.FormatUint(uint64(userID), 10))
	switch {
	case errors.Is(err, realtime.ErrKeyLimit):
		return domain.ErrNotificationStreamLimit
	case err != nil:
		return domain.ErrNotificationStreamCapacity
	}
	defer release()

	// Subscribe before counting, so a change between the two still arrives as an event.
	subscription, err := s.changes.Subscribe(ctx, UserTopic(userID))
	if err != nil {
		if errors.Is(err, realtime.ErrUnavailable) || errors.Is(err, realtime.ErrClosed) {
			return domain.ErrServiceUnavailable
		}
		return err
	}
	defer subscription.Close()
	unread, err := s.service.UnreadCount(ctx, userID)
	if err != nil {
		return err
	}

	options := httphandler.SSEOptions{KeepAlive: s.keepAlive, WriteTimeout: streamWriteTimeout}
	return httphandler.StreamSSE(c, options, func(stream *httphandler.SSEStream) error {
		if err := stream.Send(streamEventSnapshot, NotificationStatusResponse{UnreadCount: unread}); err != nil {
			return nil //nolint:nilerr // the client went away; nobody is left to tell
		}
		return s.relay(stream, subscription, userID, sessionID, c.GetString("request_id"))
	})
}

// relay forwards events until the client leaves, the session ends, or the stream has lived long
// enough. A failed write means the client is gone, which is a normal end.
func (s *streamServer) relay(
	stream *httphandler.SSEStream,
	subscription *realtime.Subscription,
	userID uint,
	sessionID string,
	requestID string,
) error {
	ctx := stream.Context()
	check := time.NewTicker(s.sessionCheck)
	defer check.Stop()
	// End cleanly up to a tenth before the route limit. The spread keeps clients that connected
	// together, for example after a deployment, from reconnecting together.
	end := time.NewTimer(s.maxDuration - s.maxDuration/20 - rand.N(s.maxDuration/20+1))
	defer end.Stop()
	resync := time.NewTimer(time.Hour)
	resync.Stop()
	defer resync.Stop()
	resyncPending := false

	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-end.C:
			return nil
		case <-check.C:
			if err := s.sessions.VerifySession(ctx, sessionID); err != nil {
				return endForSession(stream, err, requestID)
			}
		case event, open := <-subscription.Events():
			switch {
			case !open:
				return httphandler.SSEError(response.ErrorCodeServiceUnavailable, realtime.ErrClosed)
			case event.Resync:
				if !resyncPending {
					resyncPending = true
					resync.Reset(rand.N(s.resyncSpread + 1))
				}
			default:
				if err := stream.Send(streamEventChanged, changedEvent(event.Message)); err != nil {
					return nil //nolint:nilerr // the client went away
				}
			}
		case <-resync.C:
			resyncPending = false
			unread, err := s.service.UnreadCount(ctx, userID)
			if err != nil {
				return err
			}
			if err := stream.Send(streamEventSnapshot, NotificationStatusResponse{UnreadCount: unread}); err != nil {
				return nil //nolint:nilerr // the client went away
			}
		}
	}
}

// endForSession ends a stream whose session check failed. A revoked or expired session is an
// ordinary end, so the terminal event is written here rather than reported as a stream failure.
// Any other failure also ends the stream: a session that cannot be checked is not trusted.
func endForSession(stream *httphandler.SSEStream, err error, requestID string) error {
	var code string
	switch {
	case errors.Is(err, domain.ErrAuthenticationRequired):
		code = response.ErrorCodeUnauthorized
	case errors.Is(err, domain.ErrAccountDisabled):
		code = domain.CodeAccountDisabled
	default:
		return err
	}
	slog.InfoContext(stream.Context(), "notification.stream_session_ended", "error_code", code, "request_id", requestID)
	//nolint:errcheck // the stream ends either way
	_ = stream.Send(httphandler.SSEEventError, httphandler.SSEErrorEvent{
		ErrorCode: code,
		Message:   "The session is no longer valid",
		RequestID: requestID,
	})
	return nil
}

func changedEvent(message realtime.Message) NotificationChangedEvent {
	event := NotificationChangedEvent{Type: message.Type}
	if id, err := strconv.ParseUint(message.ID, 10, 0); err == nil {
		event.NotificationID = uint(id)
	}
	return event
}
