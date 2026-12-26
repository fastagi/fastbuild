package aistream

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
	"github.com/fastagi/fastbuild/api/pkg/handler"
)

func serve(t *testing.T, chunks <-chan ai.StreamChunk, opts Options) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("request_id", "req_ai") })
	router.GET("/stream", handler.MarkStreaming, handler.Wrap(func(c *gin.Context) (any, error) {
		return nil, SSE(c, chunks, opts)
	}))
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/stream", nil))
	return recorder
}

func feed(chunks ...ai.StreamChunk) <-chan ai.StreamChunk {
	ch := make(chan ai.StreamChunk, len(chunks))
	for _, chunk := range chunks {
		ch <- chunk
	}
	close(ch)
	return ch
}

func TestSSEWritesDeltasThenCompletion(t *testing.T) {
	var seen []ai.StreamEventKind
	recorder := serve(t, feed(
		ai.StreamChunk{Delta: "Hi"},
		ai.StreamChunk{Delta: ""},
		ai.StreamChunk{Delta: " there"},
		ai.StreamChunk{Kind: ai.StreamEventCompleted, Completion: &ai.StreamCompletion{
			ProviderResponseID: "resp_1",
			Model:              "gpt-5",
			FinishReason:       ai.FinishReasonCompleted,
			Usage:              &ai.TokenUsage{InputTokens: 37, OutputTokens: 11, TotalTokens: 48},
		}},
	), Options{OnChunk: func(chunk ai.StreamChunk) { seen = append(seen, chunk.Kind) }})

	want := "event: delta\ndata: {\"text\":\"Hi\"}\n\n" +
		"event: delta\ndata: {\"text\":\" there\"}\n\n" +
		"event: completed\ndata: {\"provider_response_id\":\"resp_1\",\"model\":\"gpt-5\",\"finish_reason\":\"completed\"," +
		"\"usage\":{\"input_tokens\":37,\"output_tokens\":11,\"total_tokens\":48}}\n\n"
	if got := recorder.Body.String(); got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
	if got := recorder.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", got)
	}
	if fmt.Sprint(seen) != "[0 0 0 1]" {
		t.Fatalf("OnChunk kinds = %v, want every chunk including the completion", seen)
	}
}

func TestSSECompletionWithoutUsageOmitsIt(t *testing.T) {
	recorder := serve(t, feed(ai.StreamChunk{Kind: ai.StreamEventCompleted, Completion: &ai.StreamCompletion{FinishReason: "max_output_tokens"}}), Options{})
	if got, want := recorder.Body.String(), "event: completed\ndata: {\"finish_reason\":\"max_output_tokens\"}\n\n"; got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
}

func TestSSEErrorEventCarriesOnlyAStableCode(t *testing.T) {
	const secret = "provider-diagnostic-sk-live-123"
	tests := []struct {
		name string
		feed <-chan ai.StreamChunk
		code string
	}{
		{"provider failure", feed(ai.StreamChunk{Delta: "partial"}, ai.StreamChunk{Kind: ai.StreamEventError, Err: fmt.Errorf("%w: %s", &ai.ProviderError{Provider: "openai"}, secret)}), "COMMON.SERVICE_UNAVAILABLE"},
		{"invalid provider response", feed(ai.StreamChunk{Delta: "partial"}, ai.StreamChunk{Err: fmt.Errorf("%w: %s", ai.ErrInvalidProviderResponse, secret)}), "COMMON.SERVICE_UNAVAILABLE"},
		{"provider timeout", feed(ai.StreamChunk{Delta: "partial"}, ai.StreamChunk{Kind: ai.StreamEventError, Err: fmt.Errorf("%w: %w", ai.ErrProviderRequestFailed, context.DeadlineExceeded)}), "COMMON.TIMEOUT"},
		{"unknown error", feed(ai.StreamChunk{Delta: "partial"}, ai.StreamChunk{Kind: ai.StreamEventError, Err: errors.New(secret)}), "COMMON.INTERNAL"},
		{"channel closed without a terminal chunk", feed(ai.StreamChunk{Delta: "partial"}), "COMMON.INTERNAL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := serve(t, tt.feed, Options{}).Body.String()
			if strings.Contains(body, "sk-live") || strings.Contains(body, "diagnostic") {
				t.Fatalf("stream exposes provider text: %q", body)
			}
			prefix := "event: delta\ndata: {\"text\":\"partial\"}\n\nevent: error\ndata: {\"error_code\":\"" + tt.code + "\",\"message\":\""
			if !strings.HasPrefix(body, prefix) || !strings.HasSuffix(body, "\",\"request_id\":\"req_ai\"}\n\n") {
				t.Fatalf("body = %q, want a delta then an error event with %s", body, tt.code)
			}
			if strings.Count(body, "event: ") != 2 {
				t.Fatalf("body = %q, want nothing after the terminal error", body)
			}
		})
	}
}

func TestSSEStopsWhenTheClientDisconnects(t *testing.T) {
	chunks := make(chan ai.StreamChunk) // never closed: only the request context can end the pump
	returned := make(chan struct{})
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/stream", handler.MarkStreaming, func(c *gin.Context) {
		defer close(returned)
		if err := SSE(c, chunks, Options{}); err != nil {
			t.Errorf("SSE() error = %v", err)
		}
	})
	server := httptest.NewServer(router)
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/stream", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()

	chunks <- ai.StreamChunk{Delta: "first"}
	buf := make([]byte, 64)
	if n, err := resp.Body.Read(buf); err != nil || !strings.Contains(string(buf[:n]), `"first"`) {
		t.Fatalf("first read = %q, %v", buf[:n], err)
	}
	cancel()

	select {
	case <-returned:
	case <-time.After(3 * time.Second):
		t.Fatal("pump still running after the client disconnected")
	}
}

func TestSSEReturnsAnErrorBeforeWritingOnAnOrdinaryRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/stream", handler.Wrap(func(c *gin.Context) (any, error) {
		return nil, SSE(c, feed(ai.StreamChunk{Delta: "x"}), Options{})
	}))
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/stream", nil))
	if recorder.Code != http.StatusInternalServerError || !strings.Contains(recorder.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("status = %d, content type = %q, want the JSON 500 envelope", recorder.Code, recorder.Header().Get("Content-Type"))
	}
}
