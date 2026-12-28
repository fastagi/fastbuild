package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/pkg/response"
)

const (
	// SSEEventError names the terminal event that ends a failed stream.
	SSEEventError = "error"
	// DefaultSSEKeepAlive is how long a stream may stay silent before a comment line is sent.
	DefaultSSEKeepAlive = 15 * time.Second

	streamingRouteKey = "fastbuild.streaming_route"
)

var (
	// ErrStreamingUnsupported means the connection cannot deliver a response in pieces.
	ErrStreamingUnsupported = errors.New("handler: response writer cannot flush a stream")
	// ErrStreamingRouteRequired means the route was not declared streaming, so the ordinary
	// request deadline would cut the stream short.
	ErrStreamingRouteRequired = errors.New("handler: route is not declared streaming")
	// ErrSSEClosed means the stream already ended.
	ErrSSEClosed = errors.New("handler: event stream is closed")
	// ErrSSEInvalidEvent means an event name is empty or contains a line break.
	ErrSSEInvalidEvent = errors.New("handler: event name is invalid")
)

// MarkStreaming declares that the current route streams its response. The Streaming route
// wrapper calls it once the route has its own time limit; StreamSSE refuses to start without it.
func MarkStreaming(c *gin.Context) {
	c.Set(streamingRouteKey, true)
}

// IsStreaming reports whether the current route was declared streaming.
func IsStreaming(c *gin.Context) bool {
	return c.GetBool(streamingRouteKey)
}

// SSEOptions tunes one event stream.
type SSEOptions struct {
	// KeepAlive is the idle time before a comment line is sent. Zero means DefaultSSEKeepAlive.
	KeepAlive time.Duration
	// WriteTimeout bounds each write. A client that stops reading fails the write, which ends the
	// stream. Zero leaves only the route's own limit, so a stalled client can hold it that long.
	WriteTimeout time.Duration
}

// SSEErrorEvent is the data of the terminal "error" event. Once the first byte of a stream is
// sent the JSON error envelope can no longer be used, so this event carries its stable parts:
// the error_code clients branch on, a generic message, and the request ID. It never carries the
// underlying error text.
type SSEErrorEvent struct {
	ErrorCode string `json:"error_code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

// SSEError attaches the error_code a stream reports for err. It returns nil when err is nil.
// Without it a failure is reported as COMMON.TIMEOUT when a deadline passed, and otherwise as the
// central error mapping resolves it.
func SSEError(errorCode string, err error) error {
	if err == nil {
		return nil
	}
	return &sseError{code: errorCode, cause: err}
}

type sseError struct {
	code  string
	cause error
}

func (e *sseError) Error() string { return e.cause.Error() }
func (e *sseError) Unwrap() error { return e.cause }

// SSEStream writes Server-Sent Events to one client. It is safe for concurrent use and is only
// valid inside the function passed to StreamSSE.
type SSEStream struct {
	c            *gin.Context
	ctx          context.Context
	keepAlive    time.Duration
	writeTimeout time.Duration

	mu        sync.Mutex
	closed    bool
	lastWrite time.Time
}

// StreamSSE answers the request with a Server-Sent Events stream and runs fn to produce it.
//
// It returns an error, and writes nothing, when the stream cannot start: the route is not
// declared streaming, a response was already written, or the connection cannot flush. A handler
// returns that error like any other, so the client still gets the JSON error envelope.
//
// Once the stream starts StreamSSE returns nil. Each event is flushed as it is sent, and a
// comment line keeps an idle connection open. An error returned by fn, and a stream cut off by
// its time limit or by server shutdown, ends with one terminal "error" event (see SSEErrorEvent)
// while the real error is logged. A client that went away gets nothing more.
//
//	func (h *Handler) Watch(c *gin.Context) (any, error) {
//	    return nil, handler.StreamSSE(c, handler.SSEOptions{}, func(stream *handler.SSEStream) error {
//	        for update := range h.updates(stream.Context()) {
//	            if err := stream.Send("update", update); err != nil {
//	                return err
//	            }
//	        }
//	        return nil
//	    })
//	}
func StreamSSE(c *gin.Context, opts SSEOptions, fn func(stream *SSEStream) error) error {
	if !IsStreaming(c) {
		return ErrStreamingRouteRequired
	}
	if c.Writer.Written() {
		return ErrSSEClosed
	}
	if !canFlush(c.Writer) {
		return ErrStreamingUnsupported
	}
	keepAlive := opts.KeepAlive
	if keepAlive <= 0 {
		keepAlive = DefaultSSEKeepAlive
	}

	header := c.Writer.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("X-Accel-Buffering", "no")
	header.Del("Content-Length")
	c.Writer.WriteHeader(http.StatusOK)
	c.Writer.Flush()

	stream := &SSEStream{c: c, ctx: c.Request.Context(), keepAlive: keepAlive, writeTimeout: opts.WriteTimeout, lastWrite: time.Now()}

	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stream.keepAliveLoop(stop)
	}()

	err := fn(stream)
	stream.finish(err)

	// The keep-alive writer must be gone before Gin reuses this context for another request.
	close(stop)
	<-stopped
	stream.mu.Lock()
	if !stream.closed {
		// The server still has to write the end of the body, and the last deadline may have passed.
		stream.extendWriteDeadline()
	}
	stream.closed = true
	stream.mu.Unlock()
	return nil
}

// Context ends when the client goes away, the stream reaches its time limit, or the server
// shuts down. Producers should stop when it is done.
func (s *SSEStream) Context() context.Context {
	return s.ctx
}

// Send writes one named event whose data is the JSON encoding of data, and flushes it. It
// returns an error when the stream has ended or the client cannot be reached; stop producing.
func (s *SSEStream) Send(event string, data any) error {
	if event == "" || strings.ContainsAny(event, "\r\n") {
		return ErrSSEInvalidEvent
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("handler: encode event data: %w", err)
	}
	if err := s.ctx.Err(); err != nil {
		return context.Cause(s.ctx)
	}
	// json.Marshal never emits a raw line break, so the payload is always one data line.
	return s.write("event: " + event + "\ndata: " + string(payload) + "\n\n")
}

func (s *SSEStream) write(frame string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSSEClosed
	}
	s.extendWriteDeadline()
	if _, err := s.c.Writer.WriteString(frame); err != nil {
		s.closed = true
		return fmt.Errorf("handler: write event: %w", err)
	}
	s.c.Writer.Flush()
	s.lastWrite = time.Now()
	return nil
}

// extendWriteDeadline is a no-op without a WriteTimeout or when the connection has no deadlines.
func (s *SSEStream) extendWriteDeadline() {
	if s.writeTimeout <= 0 {
		return
	}
	//nolint:errcheck // a connection without deadlines keeps the route's own limit
	_ = http.NewResponseController(s.c.Writer).SetWriteDeadline(time.Now().Add(s.writeTimeout))
}

func (s *SSEStream) keepAliveLoop(stop <-chan struct{}) {
	timer := time.NewTimer(s.keepAlive)
	defer timer.Stop()
	for {
		select {
		case <-stop:
			return
		case <-s.ctx.Done():
			return
		case <-timer.C:
		}
		s.mu.Lock()
		idle := time.Since(s.lastWrite)
		s.mu.Unlock()
		if idle < s.keepAlive {
			timer.Reset(s.keepAlive - idle)
			continue
		}
		// A line starting with a colon is a comment: clients ignore it, proxies see traffic.
		if err := s.write(": keep-alive\n\n"); err != nil {
			return
		}
		timer.Reset(s.keepAlive)
	}
}

// finish writes the terminal error event when the stream did not end cleanly and the client is
// still there to read it.
func (s *SSEStream) finish(err error) {
	if s.ctx.Err() != nil {
		cause := context.Cause(s.ctx)
		if errors.Is(cause, context.Canceled) {
			// The client went away; there is nobody to tell.
			return
		}
		err = cause
	}
	if err == nil {
		return
	}

	code := sseErrorCode(err)
	requestID := s.c.GetString("request_id")
	slog.ErrorContext(s.ctx, "http.stream_failed",
		"error_code", code,
		"error", err.Error(),
		"request_id", requestID,
		"path", s.c.FullPath(),
	)
	_ = s.c.Error(err) //nolint:errcheck // recorded for request middleware; Gin returns the same error
	if writeErr := s.write("event: " + SSEEventError + "\ndata: " + sseErrorData(code, requestID) + "\n\n"); writeErr != nil {
		slog.WarnContext(s.ctx, "http.stream_error_event_undelivered", "error_code", code, "request_id", requestID)
	}
}

func sseErrorCode(err error) string {
	var coded *sseError
	if errors.As(err, &coded) && coded.code != "" {
		return coded.code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return response.ErrorCodeTimeout
	}
	return response.DefaultErrorMapper.Resolve(err).ErrorCode
}

func sseErrorData(code, requestID string) string {
	message := "The stream ended with an error"
	switch code {
	case response.ErrorCodeTimeout:
		message = "The stream reached its time limit"
	case response.ErrorCodeServiceUnavailable:
		message = "The service is temporarily unavailable"
	}
	payload, err := json.Marshal(SSEErrorEvent{ErrorCode: code, Message: message, RequestID: requestID})
	if err != nil {
		return `{"error_code":"` + response.ErrorCodeInternal + `","message":"The stream ended with an error"}`
	}
	return string(payload)
}

// canFlush reports whether the connection under any wrappers can flush. Gin's writer always
// has a Flush method and silently does nothing when the connection cannot, so the innermost
// writer is the one that counts.
func canFlush(w http.ResponseWriter) bool {
	for w != nil {
		unwrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = unwrapper.Unwrap()
	}
	if w == nil {
		return false
	}
	if _, ok := w.(interface{ FlushError() error }); ok {
		return true
	}
	_, ok := w.(http.Flusher)
	return ok
}
