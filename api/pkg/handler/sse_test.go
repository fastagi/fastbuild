package handler

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/pkg/response"
)

// flushRecorder counts flushes and remembers how much of the body each one delivered.
type flushRecorder struct {
	*httptest.ResponseRecorder
	mu      sync.Mutex
	flushed []int
}

func (r *flushRecorder) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flushed = append(r.flushed, r.Body.Len())
}

// plainWriter is a ResponseWriter that cannot flush.
type plainWriter struct {
	header http.Header
	status int
	body   strings.Builder
}

func (w *plainWriter) Header() http.Header         { return w.header }
func (w *plainWriter) WriteHeader(status int)      { w.status = status }
func (w *plainWriter) Write(b []byte) (int, error) { return w.body.Write(b) }

func sseRouter(streaming bool, fn func(c *gin.Context) (any, error)) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("request_id", "req_sse") })
	if streaming {
		router.Use(MarkStreaming)
	}
	router.GET("/events", Wrap(fn))
	return router
}

type sseFrame struct {
	Event string
	Data  string
}

// readFrame reads one event, skipping comment lines. Comments are reported through onComment.
func readFrame(reader *bufio.Reader, onComment func(string)) (sseFrame, error) {
	var frame sseFrame
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return frame, err
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, ":"):
			if onComment != nil {
				onComment(line)
			}
		case strings.HasPrefix(line, "event: "):
			frame.Event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			frame.Data = strings.TrimPrefix(line, "data: ")
		case line == "" && frame.Event != "":
			return frame, nil
		}
	}
}

func TestStreamSSEWritesHeadersAndFlushesEachEvent(t *testing.T) {
	router := sseRouter(true, func(c *gin.Context) (any, error) {
		return nil, StreamSSE(c, SSEOptions{}, func(stream *SSEStream) error {
			if err := stream.Send("delta", map[string]string{"text": "line one\nline two"}); err != nil {
				return err
			}
			return stream.Send("completed", map[string]int{"total": 2})
		})
	})

	recorder := &flushRecorder{ResponseRecorder: httptest.NewRecorder()}
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/events", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	for name, want := range map[string]string{
		"Content-Type":      "text/event-stream",
		"Cache-Control":     "no-cache",
		"X-Accel-Buffering": "no",
	} {
		if got := recorder.Header().Get(name); got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}

	first := "event: delta\ndata: {\"text\":\"line one\\nline two\"}\n\n"
	second := "event: completed\ndata: {\"total\":2}\n\n"
	if got := recorder.Body.String(); got != first+second {
		t.Fatalf("body = %q, want %q", got, first+second)
	}
	// One flush for the headers, then one after each event.
	want := []int{0, len(first), len(first) + len(second)}
	if len(recorder.flushed) != len(want) {
		t.Fatalf("flush offsets = %v, want %v", recorder.flushed, want)
	}
	for i := range want {
		if recorder.flushed[i] != want[i] {
			t.Fatalf("flush offsets = %v, want %v", recorder.flushed, want)
		}
	}
}

func TestStreamSSERejectsAnInvalidEventName(t *testing.T) {
	router := sseRouter(true, func(c *gin.Context) (any, error) {
		return nil, StreamSSE(c, SSEOptions{}, func(stream *SSEStream) error {
			for _, name := range []string{"", "a\nb", "a\rb"} {
				if err := stream.Send(name, nil); !errors.Is(err, ErrSSEInvalidEvent) {
					t.Errorf("Send(%q) error = %v, want ErrSSEInvalidEvent", name, err)
				}
			}
			return nil
		})
	})
	recorder := &flushRecorder{ResponseRecorder: httptest.NewRecorder()}
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/events", nil))
	if recorder.Body.Len() != 0 {
		t.Fatalf("body = %q, want no events", recorder.Body.String())
	}
}

func TestStreamSSEReturnsBeforeWritingWhenItCannotStart(t *testing.T) {
	start := func(c *gin.Context) error {
		return StreamSSE(c, SSEOptions{}, func(*SSEStream) error {
			t.Error("producer ran although the stream could not start")
			return nil
		})
	}

	t.Run("writer cannot flush", func(t *testing.T) {
		var got error
		router := sseRouter(true, func(c *gin.Context) (any, error) {
			got = start(c)
			return nil, got
		})
		writer := &plainWriter{header: http.Header{}}
		router.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, "/events", nil))

		if !errors.Is(got, ErrStreamingUnsupported) {
			t.Fatalf("error = %v, want ErrStreamingUnsupported", got)
		}
		// Nothing was written by the helper, so the JSON error envelope is still available.
		if writer.status != http.StatusInternalServerError || writer.header.Get("Content-Type") == "text/event-stream" {
			t.Fatalf("status = %d, content type = %q, want the JSON 500 envelope", writer.status, writer.header.Get("Content-Type"))
		}
		var envelope response.ErrorResponse
		if err := json.Unmarshal([]byte(writer.body.String()), &envelope); err != nil || envelope.ErrorCode != response.ErrorCodeInternal {
			t.Fatalf("body = %q, want error envelope with %s", writer.body.String(), response.ErrorCodeInternal)
		}
	})

	t.Run("route not declared streaming", func(t *testing.T) {
		router := sseRouter(false, func(c *gin.Context) (any, error) { return nil, start(c) })
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/events", nil))
		if recorder.Code != http.StatusInternalServerError || strings.Contains(recorder.Header().Get("Content-Type"), "event-stream") {
			t.Fatalf("status = %d, content type = %q, want the JSON 500 envelope", recorder.Code, recorder.Header().Get("Content-Type"))
		}
	})
}

func TestStreamSSETerminalErrorHidesTheRealError(t *testing.T) {
	const secret = "upstream said: api key sk-live-123 is over quota"
	tests := []struct {
		name string
		err  error
		code string
	}{
		{"unmapped error", errors.New(secret), response.ErrorCodeInternal},
		{"explicit code", SSEError(response.ErrorCodeServiceUnavailable, errors.New(secret)), response.ErrorCodeServiceUnavailable},
		{"deadline", errors.Join(errors.New(secret), context.DeadlineExceeded), response.ErrorCodeTimeout},
		{"mapped sentinel", errors.Join(errors.New(secret), response.ErrForbidden), response.ErrorCodeForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var recorded []*gin.Error
			router := sseRouter(true, func(c *gin.Context) (any, error) {
				err := StreamSSE(c, SSEOptions{}, func(stream *SSEStream) error {
					if err := stream.Send("delta", map[string]string{"text": "partial"}); err != nil {
						return err
					}
					return tt.err
				})
				recorded = c.Errors
				return nil, err
			})
			recorder := &flushRecorder{ResponseRecorder: httptest.NewRecorder()}
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/events", nil))

			body := recorder.Body.String()
			if strings.Contains(body, "sk-live") || strings.Contains(body, "quota") {
				t.Fatalf("stream exposes the real error: %q", body)
			}
			reader := bufio.NewReader(strings.NewReader(body))
			if frame, err := readFrame(reader, nil); err != nil || frame.Event != "delta" {
				t.Fatalf("first frame = %+v, %v, want delta", frame, err)
			}
			frame, err := readFrame(reader, nil)
			if err != nil || frame.Event != SSEEventError {
				t.Fatalf("terminal frame = %+v, %v, want error", frame, err)
			}
			var event map[string]any
			if err := json.Unmarshal([]byte(frame.Data), &event); err != nil {
				t.Fatalf("decode error event: %v", err)
			}
			if len(event) != 3 || event["error_code"] != tt.code || event["request_id"] != "req_sse" || event["message"] == "" {
				t.Fatalf("error event = %v, want only error_code %s, a generic message, and the request ID", event, tt.code)
			}
			if _, err := readFrame(reader, nil); err == nil {
				t.Fatal("events followed the terminal error")
			}
			// The real error stays available to request middleware and logs.
			if len(recorded) != 1 || !strings.Contains(recorded[0].Error(), "sk-live-123") {
				t.Fatalf("recorded errors = %v, want the real error", recorded)
			}
		})
	}
}

// sseServer runs the producer behind a real HTTP server so flushing and disconnects are real.
func sseServer(t *testing.T, opts SSEOptions, wrap func(context.Context) (context.Context, context.CancelFunc), fn func(stream *SSEStream) error) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	returned := make(chan struct{})
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/events", MarkStreaming, func(c *gin.Context) {
		defer close(returned)
		if wrap != nil {
			ctx, cancel := wrap(c.Request.Context())
			defer cancel()
			c.Request = c.Request.WithContext(ctx)
		}
		if err := StreamSSE(c, opts, fn); err != nil {
			t.Errorf("StreamSSE() error = %v", err)
		}
	})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return server, returned
}

func TestStreamSSESendsKeepAliveCommentsWhileIdle(t *testing.T) {
	release := make(chan struct{})
	server, _ := sseServer(t, SSEOptions{KeepAlive: 20 * time.Millisecond}, nil, func(stream *SSEStream) error {
		select {
		case <-release:
		case <-stream.Context().Done():
		}
		return stream.Send("completed", nil)
	})

	resp, err := http.Get(server.URL + "/events")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()

	comments := 0
	frame, err := readFrame(bufio.NewReader(resp.Body), func(line string) {
		if line != ": keep-alive" {
			t.Errorf("comment = %q, want \": keep-alive\"", line)
		}
		comments++
		if comments == 3 {
			close(release)
		}
	})
	if err != nil || frame.Event != "completed" || frame.Data != "null" {
		t.Fatalf("frame = %+v, %v, want completed after keep-alives", frame, err)
	}
	if comments < 3 {
		t.Fatalf("keep-alive comments = %d, want at least 3", comments)
	}
}

func TestStreamSSEKeepAliveStaysQuietWhileEventsFlow(t *testing.T) {
	server, _ := sseServer(t, SSEOptions{KeepAlive: 200 * time.Millisecond}, nil, func(stream *SSEStream) error {
		for i := 0; i < 10; i++ {
			if err := stream.Send("tick", i); err != nil {
				return err
			}
			time.Sleep(40 * time.Millisecond)
		}
		return nil
	})

	resp, err := http.Get(server.URL + "/events")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	for i := 0; i < 10; i++ {
		if _, err := readFrame(reader, func(line string) { t.Errorf("unexpected comment %q on a busy stream", line) }); err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
	}
}

func TestStreamSSEStopsWhenTheClientDisconnects(t *testing.T) {
	sendErr := make(chan error, 1)
	server, returned := sseServer(t, SSEOptions{}, nil, func(stream *SSEStream) error {
		if err := stream.Send("delta", "first"); err != nil {
			return err
		}
		<-stream.Context().Done()
		err := stream.Send("delta", "after disconnect")
		sendErr <- err
		return err
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if frame, err := readFrame(bufio.NewReader(resp.Body), nil); err != nil || frame.Data != `"first"` {
		t.Fatalf("first frame = %+v, %v", frame, err)
	}
	cancel()

	select {
	case err := <-sendErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Send after disconnect error = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("producer was not told the client disconnected")
	}
	select {
	case <-returned:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not return after the client disconnected")
	}
}

func TestStreamSSEReportsWhyTheContextEnded(t *testing.T) {
	tests := []struct {
		name string
		wrap func(context.Context) (context.Context, context.CancelFunc)
		code string
	}{
		{
			name: "deadline",
			wrap: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, 30*time.Millisecond)
			},
			code: response.ErrorCodeTimeout,
		},
		{
			name: "canceled with a coded cause",
			wrap: func(ctx context.Context) (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancelCause(ctx)
				timer := time.AfterFunc(30*time.Millisecond, func() {
					cancel(SSEError(response.ErrorCodeServiceUnavailable, errors.New("shutting down")))
				})
				return ctx, func() { timer.Stop(); cancel(nil) }
			},
			code: response.ErrorCodeServiceUnavailable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, _ := sseServer(t, SSEOptions{}, tt.wrap, func(stream *SSEStream) error {
				<-stream.Context().Done()
				// A producer that swallows the cancellation still ends with the terminal event.
				return nil
			})
			resp, err := http.Get(server.URL + "/events")
			if err != nil {
				t.Fatalf("GET: %v", err)
			}
			defer resp.Body.Close()
			frame, err := readFrame(bufio.NewReader(resp.Body), nil)
			if err != nil || frame.Event != SSEEventError {
				t.Fatalf("frame = %+v, %v, want terminal error", frame, err)
			}
			var event SSEErrorEvent
			if err := json.Unmarshal([]byte(frame.Data), &event); err != nil || event.ErrorCode != tt.code {
				t.Fatalf("error event = %q, want error_code %s", frame.Data, tt.code)
			}
		})
	}
}

func TestStreamSSERejectsSendAfterTheStreamEnded(t *testing.T) {
	var leaked *SSEStream
	router := sseRouter(true, func(c *gin.Context) (any, error) {
		return nil, StreamSSE(c, SSEOptions{}, func(stream *SSEStream) error {
			leaked = stream
			return nil
		})
	})
	recorder := &flushRecorder{ResponseRecorder: httptest.NewRecorder()}
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/events", nil))
	if err := leaked.Send("late", nil); !errors.Is(err, ErrSSEClosed) {
		t.Fatalf("Send after return error = %v, want ErrSSEClosed", err)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("body = %q, want nothing written after the stream ended", recorder.Body.String())
	}
}

func TestStreamSSEWriteTimeoutEndsAStalledClient(t *testing.T) {
	ended := make(chan error, 1)
	server := httptest.NewServer(sseRouter(true, func(c *gin.Context) (any, error) {
		return nil, StreamSSE(c, SSEOptions{WriteTimeout: 100 * time.Millisecond}, func(stream *SSEStream) error {
			payload := strings.Repeat("x", 1<<20)
			for {
				if err := stream.Send("bulk", payload); err != nil {
					ended <- err
					return err
				}
			}
		})
	}))
	defer server.Close()

	resp, err := http.Get(server.URL + "/events")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close() // the body is never read, so the socket buffers fill up
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("a stalled client must fail the write")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a stalled client kept the stream blocked")
	}
}

func TestStreamSSEEndsCleanlyAfterItsLastWriteDeadlinePassed(t *testing.T) {
	const writeTimeout = 250 * time.Millisecond
	server := httptest.NewServer(sseRouter(true, func(c *gin.Context) (any, error) {
		return nil, StreamSSE(c, SSEOptions{WriteTimeout: writeTimeout}, func(stream *SSEStream) error {
			err := stream.Send("only", nil)
			time.Sleep(2 * writeTimeout)
			return err
		})
	}))
	defer server.Close()

	resp, err := http.Get(server.URL + "/events")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || !strings.Contains(string(body), "event: only") {
		t.Fatalf("body = %q, %v, want a complete stream", body, err)
	}
}
