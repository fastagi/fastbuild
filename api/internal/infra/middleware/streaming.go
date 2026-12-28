package middleware

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

const (
	// streamWriteGrace is the time left after a stream's limit to deliver its terminal event.
	streamWriteGrace = 10 * time.Second

	requestBaseContextKey = "fastbuild.request_base_context"
)

var (
	// ErrStreamDurationExceeded is the cancellation cause of a stream that reached its limit.
	ErrStreamDurationExceeded = handler.SSEError(response.ErrorCodeTimeout,
		errors.New("middleware: stream reached its maximum duration"))
	// ErrServerShuttingDown is the cancellation cause of a stream ended by server shutdown.
	ErrServerShuttingDown = handler.SSEError(response.ErrorCodeServiceUnavailable,
		errors.New("middleware: server is shutting down"))
)

type streamShutdownKey struct{}

// WithStreamShutdown returns the base context for an HTTP server whose streaming routes end when
// shutdown is done. Ordinary requests ignore it and keep draining normally. Use the result as
// http.Server.BaseContext and cancel shutdown from http.Server.RegisterOnShutdown.
func WithStreamShutdown(parent, shutdown context.Context) context.Context {
	return context.WithValue(parent, streamShutdownKey{}, shutdown)
}

// Streaming declares a route as streaming by wrapping its handler:
//
//	r.POST("/reports/:id/events", middleware.Streaming(cfg.Middleware.StreamMaxDuration, handler.Wrap(h.Events)))
//
// It wraps the handler, rather than being a middleware, because the limit must stay in force
// while the handler runs; router.Route.Middleware guards return before the handler starts.
//
// The route trades the global request deadline (MIDDLEWARE_REQUEST_TIMEOUT) and the server write
// deadline (SERVER_WRITE_TIMEOUT) for one bounded limit of its own. The request context ends
// when that limit passes, when the client goes away, or when the server shuts down, and the
// response is never compressed. A limit that is zero, negative, or above
// config.MaxStreamMaxDuration falls back to config.DefaultStreamMaxDuration, so no route can be
// declared unbounded.
func Streaming(limit time.Duration, next gin.HandlerFunc) gin.HandlerFunc {
	if limit <= 0 || limit > config.MaxStreamMaxDuration {
		limit = config.DefaultStreamMaxDuration
	}

	return func(c *gin.Context) {
		handler.MarkStreaming(c)

		// A deadline cannot be extended, so the global one has to go. Keep everything route
		// middleware stored in the context (organization, audit, feature scope) by detaching
		// the current context from its deadline, then re-attach the cancellation of the
		// context that predates the global deadline: it still ends when the client goes away.
		current := c.Request.Context()
		base := current
		if stored, ok := c.Get(requestBaseContextKey); ok {
			if original, ok := stored.(context.Context); ok {
				base = original
			}
		}

		cancellable, cancelCause := context.WithCancelCause(context.WithoutCancel(current))
		defer cancelCause(nil)
		if base != current {
			stopBase := context.AfterFunc(base, func() { cancelCause(context.Cause(base)) })
			defer stopBase()
		} else {
			// No global deadline was installed, so the current context is safe to follow.
			stopCurrent := context.AfterFunc(current, func() { cancelCause(context.Cause(current)) })
			defer stopCurrent()
		}
		ctx, cancel := context.WithTimeoutCause(cancellable, limit, ErrStreamDurationExceeded)
		defer cancel()

		if shutdown, ok := base.Value(streamShutdownKey{}).(context.Context); ok && shutdown != nil {
			stop := context.AfterFunc(shutdown, func() { cancelCause(ErrServerShuttingDown) })
			defer stop()
		}

		// The server write deadline is an absolute time set when the request arrived. Move it
		// to this route's limit, plus room to write the terminal event.
		deadline := time.Now().Add(limit + streamWriteGrace)
		if err := http.NewResponseController(c.Writer).SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
			slog.WarnContext(ctx, "http.stream_write_deadline_not_set", "error", err.Error(), "path", c.FullPath())
		}

		c.Request = c.Request.WithContext(ctx)
		next(c)

		if c.Writer.Written() || !errors.Is(context.Cause(ctx), ErrStreamDurationExceeded) {
			return
		}
		response.AbortWithCode(c, http.StatusServiceUnavailable, response.ErrorCodeTimeout, "Request timeout")
	}
}
