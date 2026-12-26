package ai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// streamServer answers every request with the given SSE lines, flushing after each one. When
// hold is true it then keeps the response open until the client goes away.
func streamServer(t *testing.T, hold bool, gone chan<- struct{}, lines ...string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("test server does not support flushing")
			return
		}
		for _, line := range lines {
			_, _ = w.Write([]byte(line + "\n\n"))
			flusher.Flush()
		}
		if hold {
			<-r.Context().Done()
			if gone != nil {
				close(gone)
			}
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func openStream(t *testing.T, ctx context.Context, server *httptest.Server) <-chan StreamChunk {
	t.Helper()
	provider := NewOpenAIProvider(ProviderConfig{APIKey: "test-key", BaseURL: server.URL}, 5*time.Second, RequestLimits{})
	ch, err := provider.GenerateTextStream(ctx, &TextRequest{Model: "gpt-5", Input: "ping"})
	if err != nil {
		t.Fatalf("GenerateTextStream() error = %v", err)
	}
	return ch
}

func collect(ch <-chan StreamChunk) []StreamChunk {
	var chunks []StreamChunk
	for chunk := range ch {
		chunks = append(chunks, chunk)
	}
	return chunks
}

func TestOpenAIStreamEmitsDeltasThenCompletionWithUsage(t *testing.T) {
	// Shapes follow the streaming example in the Responses API reference: lifecycle events the
	// adapter ignores, text deltas, then response.completed carrying the response object.
	server := streamServer(t, false, nil,
		"event: response.created\n"+`data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress","usage":null},"sequence_number":0}`,
		"event: response.output_text.delta\n"+`data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"Hi","sequence_number":4,"logprobs":[]}`,
		"event: response.output_text.delta\n"+`data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":" there","sequence_number":5,"logprobs":[]}`,
		"event: response.output_text.done\n"+`data: {"type":"response.output_text.done","text":"Hi there","sequence_number":10}`,
		"event: response.completed\n"+`data: {"type":"response.completed","response":{"id":"resp_1","object":"response","status":"completed","error":null,"incomplete_details":null,"model":"gpt-5-2026","usage":{"input_tokens":37,"output_tokens":11,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":48,"input_tokens_details":{"cached_tokens":0}}},"sequence_number":13}`,
	)

	chunks := collect(openStream(t, context.Background(), server))
	if len(chunks) != 3 {
		t.Fatalf("chunks = %+v, want two deltas and one completion", chunks)
	}
	for i, want := range []string{"Hi", " there"} {
		if chunks[i].Kind != StreamEventDelta || chunks[i].Delta != want || chunks[i].Err != nil {
			t.Fatalf("chunk %d = %+v, want delta %q", i, chunks[i], want)
		}
	}
	last := chunks[2]
	if last.Kind != StreamEventCompleted || last.Err != nil || last.Delta != "" || last.Completion == nil {
		t.Fatalf("terminal chunk = %+v, want completion", last)
	}
	if got := *last.Completion; got.ProviderResponseID != "resp_1" || got.Model != "gpt-5-2026" || got.FinishReason != FinishReasonCompleted {
		t.Fatalf("completion = %+v", got)
	}
	if last.Completion.Usage == nil || *last.Completion.Usage != (TokenUsage{InputTokens: 37, OutputTokens: 11, TotalTokens: 48}) {
		t.Fatalf("usage = %+v, want 37/11/48", last.Completion.Usage)
	}
}

func TestOpenAIStreamReportsIncompleteReason(t *testing.T) {
	tests := []struct {
		name    string
		details string
		want    string
	}{
		{"provider reason", `{"reason":"max_output_tokens"}`, "max_output_tokens"},
		{"no reason", `null`, FinishReasonIncomplete},
		{"unsafe reason", `{"reason":"two words"}`, FinishReasonIncomplete},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := streamServer(t, false, nil,
				`data: {"type":"response.output_text.delta","delta":"partial"}`,
				`data: {"type":"response.incomplete","response":{"id":"resp_2","model":"gpt-5","status":"incomplete","incomplete_details":`+tt.details+`,"usage":{"input_tokens":5,"output_tokens":16,"total_tokens":21}}}`,
			)
			chunks := collect(openStream(t, context.Background(), server))
			last := chunks[len(chunks)-1]
			if last.Kind != StreamEventCompleted || last.Completion == nil {
				t.Fatalf("terminal chunk = %+v, want completion", last)
			}
			if last.Completion.FinishReason != tt.want {
				t.Fatalf("finish reason = %q, want %q", last.Completion.FinishReason, tt.want)
			}
			if last.Completion.Usage == nil || last.Completion.Usage.OutputTokens != 16 {
				t.Fatalf("usage = %+v, want output tokens 16", last.Completion.Usage)
			}
		})
	}
}

func TestOpenAIStreamCompletionWithoutUsage(t *testing.T) {
	server := streamServer(t, false, nil, `data: {"type":"response.completed","response":{"id":"resp_3","model":"gpt-5","usage":null}}`)
	chunks := collect(openStream(t, context.Background(), server))
	if len(chunks) != 1 || chunks[0].Kind != StreamEventCompleted || chunks[0].Completion.Usage != nil {
		t.Fatalf("chunks = %+v, want one completion without usage", chunks)
	}
}

func TestOpenAIStreamUpstreamErrorMidStream(t *testing.T) {
	const secret = "private-provider-diagnostic"
	for _, event := range []string{
		`data: {"type":"error","code":"server_error","message":"` + secret + `","param":null,"sequence_number":3}`,
		`data: {"type":"response.failed","response":{"id":"resp_4","status":"failed","error":{"code":"server_error","message":"` + secret + `"}}}`,
	} {
		server := streamServer(t, false, nil, `data: {"type":"response.output_text.delta","delta":"partial"}`, event)
		chunks := collect(openStream(t, context.Background(), server))
		if len(chunks) != 2 || chunks[0].Delta != "partial" {
			t.Fatalf("chunks = %+v, want one delta then an error", chunks)
		}
		last := chunks[1]
		var providerErr *ProviderError
		if last.Kind != StreamEventError || !errors.As(last.Err, &providerErr) || !errors.Is(last.Err, ErrProviderRequestFailed) {
			t.Fatalf("terminal chunk = %+v, want provider error", last)
		}
		if strings.Contains(last.Err.Error(), secret) {
			t.Fatalf("stream error exposes provider text: %v", last.Err)
		}
	}
}

func TestOpenAIStreamWithoutCompletionIsAnError(t *testing.T) {
	tests := map[string][]string{
		"body ends after a delta":      {`data: {"type":"response.output_text.delta","delta":"partial"}`},
		"end marker without completed": {`data: {"type":"response.output_text.delta","delta":"partial"}`, `data: [DONE]`},
		"completed without a response": {`data: {"type":"response.completed"}`},
		"negative usage":               {`data: {"type":"response.completed","response":{"id":"r","usage":{"input_tokens":-1,"output_tokens":1,"total_tokens":0}}}`},
		"malformed event":              {`data: {"type":`},
		"empty body":                   {},
	}
	for name, lines := range tests {
		t.Run(name, func(t *testing.T) {
			chunks := collect(openStream(t, context.Background(), streamServer(t, false, nil, lines...)))
			if len(chunks) == 0 {
				t.Fatal("stream closed without a terminal chunk")
			}
			last := chunks[len(chunks)-1]
			if last.Kind != StreamEventError || !errors.Is(last.Err, ErrInvalidProviderResponse) {
				t.Fatalf("terminal chunk = %+v, want ErrInvalidProviderResponse", last)
			}
			for _, chunk := range chunks[:len(chunks)-1] {
				if chunk.Kind != StreamEventDelta {
					t.Fatalf("non-terminal chunk = %+v, want delta", chunk)
				}
			}
		})
	}
}

func TestOpenAIStreamCancellationStopsUpstreamAndClosesChannel(t *testing.T) {
	gone := make(chan struct{})
	server := streamServer(t, true, gone, `data: {"type":"response.output_text.delta","delta":"partial"}`)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := openStream(t, ctx, server)

	select {
	case first := <-ch:
		if first.Delta != "partial" {
			t.Fatalf("first chunk = %+v, want delta", first)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no delta before cancellation")
	}
	cancel()

	closed := make(chan []StreamChunk, 1)
	go func() { closed <- collect(ch) }()
	select {
	case rest := <-closed:
		for _, chunk := range rest {
			if chunk.Kind != StreamEventError || !errors.Is(chunk.Err, context.Canceled) {
				t.Fatalf("chunk after cancellation = %+v, want a cancellation error", chunk)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("channel still open after cancellation")
	}
	select {
	case <-gone:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream request still open after cancellation")
	}
}

func TestOpenAIStreamCancellationDoesNotBlockOnAnAbandonedConsumer(t *testing.T) {
	// More deltas than the channel buffers, and nobody reading: the reader must still exit.
	lines := make([]string, 64)
	for i := range lines {
		lines[i] = `data: {"type":"response.output_text.delta","delta":"x"}`
	}
	gone := make(chan struct{})
	server := streamServer(t, true, gone, lines...)

	ctx, cancel := context.WithCancel(context.Background())
	_ = openStream(t, ctx, server)
	cancel()

	select {
	case <-gone:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream request still open after cancellation")
	}
}
