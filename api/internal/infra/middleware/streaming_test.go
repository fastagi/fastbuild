package middleware

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

const (
	testGlobalTimeout = 150 * time.Millisecond
	testServerTimeout = 300 * time.Millisecond // read and write deadline of the test server
	testStreamLimit   = 900 * time.Millisecond
)

// tick streams one event every 25ms until the request context ends.
func tick(c *gin.Context) (any, error) {
	return nil, handler.StreamSSE(c, handler.SSEOptions{}, func(stream *handler.SSEStream) error {
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for n := 0; ; n++ {
			if err := stream.Send("tick", n); err != nil {
				return err
			}
			select {
			case <-stream.Context().Done():
				return context.Cause(stream.Context())
			case <-ticker.C:
			}
		}
	})
}

// streamingServer runs the global timeout in front of one streaming and several ordinary
// routes, on a server whose own deadlines are shorter than the stream limit.
func streamingServer(t *testing.T, global ...gin.HandlerFunc) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(RequestIDWithConfig(RequestIDConfig{Generator: func() string { return "req_stream" }}))
	router.Use(global...)
	router.Use(Timeout(testGlobalTimeout))
	router.GET("/stream", Streaming(testStreamLimit, handler.Wrap(tick)))
	router.GET("/stream-silent", Streaming(testGlobalTimeout*2, func(c *gin.Context) {
		<-c.Request.Context().Done()
	}))
	router.GET("/slow", func(c *gin.Context) {
		<-c.Request.Context().Done()
	})
	router.GET("/unmarked-stream", handler.Wrap(tick))
	router.GET("/text", func(c *gin.Context) {
		c.String(http.StatusOK, strings.Repeat("compressible ", 200))
	})
	router.GET("/identity", NoCompress, func(c *gin.Context) {
		c.String(http.StatusOK, "plain body")
	})

	shutdown, endStreams := context.WithCancel(context.Background())
	server := httptest.NewUnstartedServer(router)
	server.Config.ReadTimeout = testServerTimeout
	server.Config.WriteTimeout = testServerTimeout
	server.Config.BaseContext = func(net.Listener) context.Context {
		return WithStreamShutdown(context.Background(), shutdown)
	}
	server.Config.RegisterOnShutdown(endStreams)
	server.Start()
	t.Cleanup(server.Close)
	t.Cleanup(endStreams)
	return server
}

// readStream reads tick events until the terminal error event or the end of the body.
func readStream(t *testing.T, body io.Reader) (ticks int, terminal *handler.SSEErrorEvent, readErr error) {
	t.Helper()
	scanner := bufio.NewScanner(body)
	event := ""
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: ") && event == "tick":
			ticks++
		case strings.HasPrefix(line, "data: ") && event == handler.SSEEventError:
			terminal = &handler.SSEErrorEvent{}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), terminal); err != nil {
				t.Fatalf("decode error event: %v", err)
			}
		}
	}
	return ticks, terminal, scanner.Err()
}

func TestStreamingRouteOutlivesGlobalTimeoutsAndIsCutAtItsOwnLimit(t *testing.T) {
	server := streamingServer(t)

	started := time.Now()
	resp, err := http.Get(server.URL + "/stream")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	ticks, terminal, readErr := readStream(t, resp.Body)
	elapsed := time.Since(started)

	if readErr != nil {
		t.Fatalf("stream was cut by the transport after %s: %v", elapsed, readErr)
	}
	// Both the 150ms request timeout and the 300ms server deadlines passed while it ran.
	if elapsed < testStreamLimit-50*time.Millisecond {
		t.Fatalf("stream ended after %s, want it to live for its %s limit", elapsed, testStreamLimit)
	}
	if elapsed > testStreamLimit+2*time.Second {
		t.Fatalf("stream ended after %s, want it cut at its %s limit", elapsed, testStreamLimit)
	}
	if ticks < 20 {
		t.Fatalf("ticks = %d, want events to keep flowing past the global timeouts", ticks)
	}
	if terminal == nil || terminal.ErrorCode != response.ErrorCodeTimeout || terminal.RequestID != "req_stream" {
		t.Fatalf("terminal event = %+v, want %s", terminal, response.ErrorCodeTimeout)
	}
}

func TestOrdinaryRouteKeepsTheGlobalTimeout(t *testing.T) {
	server := streamingServer(t)

	started := time.Now()
	resp, err := http.Get(server.URL + "/slow")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	elapsed := time.Since(started)

	var payload response.ErrorResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable || payload.ErrorCode != response.ErrorCodeTimeout {
		t.Fatalf("status = %d, error_code = %q, want 503 %s", resp.StatusCode, payload.ErrorCode, response.ErrorCodeTimeout)
	}
	if elapsed < testGlobalTimeout || elapsed > testGlobalTimeout+time.Second {
		t.Fatalf("ordinary route answered after %s, want the %s global timeout", elapsed, testGlobalTimeout)
	}
}

func TestEventStreamOnAnOrdinaryRouteIsRefused(t *testing.T) {
	server := streamingServer(t)
	resp, err := http.Get(server.URL + "/unmarked-stream")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError || strings.Contains(resp.Header.Get("Content-Type"), "event-stream") {
		t.Fatalf("status = %d, content type = %q, want the JSON 500 envelope", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

func TestStreamingRouteThatWroteNothingAnswersItsOwnTimeout(t *testing.T) {
	server := streamingServer(t)

	started := time.Now()
	resp, err := http.Get(server.URL + "/stream-silent")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	elapsed := time.Since(started)

	var payload response.ErrorResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable || payload.ErrorCode != response.ErrorCodeTimeout {
		t.Fatalf("status = %d, error_code = %q, want 503 %s", resp.StatusCode, payload.ErrorCode, response.ErrorCodeTimeout)
	}
	if elapsed < testGlobalTimeout*2 {
		t.Fatalf("answered after %s, want the route's own %s limit", elapsed, testGlobalTimeout*2)
	}
}

func TestStreamingFallsBackToTheDefaultForAnUnboundedLimit(t *testing.T) {
	for _, limit := range []time.Duration{0, -time.Second, 24 * time.Hour} {
		gin.SetMode(gin.TestMode)
		router := gin.New()
		var deadline time.Time
		router.GET("/stream", Streaming(limit, func(c *gin.Context) {
			deadline, _ = c.Request.Context().Deadline()
		}))
		router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/stream", nil))

		if left := time.Until(deadline); left < 9*time.Minute || left > 10*time.Minute {
			t.Fatalf("Streaming(%s) deadline in %s, want the 10m default", limit, left)
		}
	}
}

func TestStreamingWorksOnTheFluentRouter(t *testing.T) {
	// The project router runs route guards before the handler instead of around it, so the
	// declaration has to wrap the handler to stay in force while it streams.
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(Timeout(testGlobalTimeout))
	router.New(engine).GET("/stream", Streaming(testGlobalTimeout*3, handler.Wrap(tick)))
	server := httptest.NewServer(engine)
	defer server.Close()

	started := time.Now()
	resp, err := http.Get(server.URL + "/stream")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	_, terminal, readErr := readStream(t, resp.Body)
	if elapsed := time.Since(started); readErr != nil || elapsed < testGlobalTimeout*3-50*time.Millisecond {
		t.Fatalf("stream ended after %s (%v), want its own %s limit", elapsed, readErr, testGlobalTimeout*3)
	}
	if terminal == nil || terminal.ErrorCode != response.ErrorCodeTimeout {
		t.Fatalf("terminal event = %+v, want %s", terminal, response.ErrorCodeTimeout)
	}
}

func TestServerShutdownEndsOpenStreams(t *testing.T) {
	server := streamingServer(t)

	resp, err := http.Get(server.URL + "/stream")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()

	type result struct {
		terminal *handler.SSEErrorEvent
		err      error
	}
	done := make(chan result, 1)
	go func() {
		_, terminal, err := readStream(t, resp.Body)
		done <- result{terminal, err}
	}()

	time.Sleep(100 * time.Millisecond)
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Config.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown() error = %v, want open streams to end so shutdown can finish", err)
	}
	if elapsed := time.Since(started); elapsed > testStreamLimit/2 {
		t.Fatalf("shutdown took %s, want it not to wait for the stream limit", elapsed)
	}

	select {
	case got := <-done:
		if got.err != nil || got.terminal == nil || got.terminal.ErrorCode != response.ErrorCodeServiceUnavailable {
			t.Fatalf("terminal event = %+v, %v, want %s", got.terminal, got.err, response.ErrorCodeServiceUnavailable)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stream still open after shutdown")
	}
}

func TestCompressLeavesStreamingRoutesAlone(t *testing.T) {
	server := streamingServer(t, Compress())

	get := func(path string) *http.Response {
		req, _ := http.NewRequest(http.MethodGet, server.URL+path, nil)
		// Setting the header by hand turns off the client's transparent decompression.
		req.Header.Set("Accept-Encoding", "gzip")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		return resp
	}

	t.Run("streaming route is not compressed and still flushes", func(t *testing.T) {
		resp := get("/stream")
		defer resp.Body.Close()
		if encoding := resp.Header.Get("Content-Encoding"); encoding != "" {
			t.Fatalf("Content-Encoding = %q, want none on a stream", encoding)
		}
		first := make(chan string, 1)
		go func() {
			line, _ := bufio.NewReader(resp.Body).ReadString('\n')
			first <- line
		}()
		select {
		case line := <-first:
			if line != "event: tick\n" {
				t.Fatalf("first line = %q, want an uncompressed event", line)
			}
		case <-time.After(testStreamLimit / 2):
			t.Fatal("first event was buffered instead of flushed")
		}
	})

	t.Run("ordinary route is still compressed", func(t *testing.T) {
		resp := get("/text")
		defer resp.Body.Close()
		if encoding := resp.Header.Get("Content-Encoding"); encoding != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", encoding)
		}
		reader, err := gzip.NewReader(resp.Body)
		if err != nil {
			t.Fatalf("gzip reader: %v", err)
		}
		body, err := io.ReadAll(reader)
		if err != nil || string(body) != strings.Repeat("compressible ", 200) {
			t.Fatalf("decompressed body = %d bytes, %v", len(body), err)
		}
	})

	t.Run("NoCompress route sends the body it announces", func(t *testing.T) {
		resp := get("/identity")
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || string(body) != "plain body" {
			t.Fatalf("body = %q, %v, want the uncompressed body", body, err)
		}
		if encoding := resp.Header.Get("Content-Encoding"); encoding != "identity" {
			t.Fatalf("Content-Encoding = %q, want identity", encoding)
		}
	})
}

type routeValueKey struct{}

func TestStreamingKeepsContextValuesSetByRouteMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(Timeout(testGlobalTimeout))
	// Stands in for organization, audit, and feature middleware, which run after the global
	// timeout and store what they resolved in the request context.
	engine.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), routeValueKey{}, "org_42"))
		c.Next()
	})
	engine.GET("/stream", Streaming(testStreamLimit, func(c *gin.Context) {
		value, _ := c.Request.Context().Value(routeValueKey{}).(string)
		// The value must still be there after the global deadline has passed.
		time.Sleep(testGlobalTimeout * 2)
		if err := c.Request.Context().Err(); err != nil {
			c.String(http.StatusInternalServerError, "context ended early: %v", err)
			return
		}
		c.String(http.StatusOK, value)
	}))

	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/stream", nil))

	if recorder.Code != http.StatusOK || recorder.Body.String() != "org_42" {
		t.Fatalf("status %d body %q: the streaming handler lost a context value set by route middleware",
			recorder.Code, recorder.Body.String())
	}
}

func TestStreamingStillEndsWhenTheClientGoesAway(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(Timeout(testGlobalTimeout))
	ended := make(chan error, 1)
	engine.GET("/stream", Streaming(testStreamLimit, func(c *gin.Context) {
		<-c.Request.Context().Done()
		ended <- context.Cause(c.Request.Context())
	}))

	clientCtx, disconnect := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodGet, "/stream", nil).WithContext(clientCtx)
	go func() {
		time.Sleep(50 * time.Millisecond)
		disconnect()
	}()
	engine.ServeHTTP(httptest.NewRecorder(), request)

	select {
	case cause := <-ended:
		if cause != context.Canceled {
			t.Fatalf("cause = %v, want the client's cancellation", cause)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end when the client disconnected")
	}
}
