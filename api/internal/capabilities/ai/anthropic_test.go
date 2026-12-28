package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func anthropicManager(t *testing.T, server *httptest.Server, timeout time.Duration) *Manager {
	t.Helper()
	return NewManager(Config{
		Enabled:         true,
		DefaultProvider: ProviderAnthropic,
		DefaultModel:    "claude-opus-5-6",
		RequestTimeout:  timeout,
		Anthropic:       ProviderConfig{APIKey: "test-key", BaseURL: server.URL},
	})
}

// messagesServer answers each request with the next body and records what was sent.
func messagesServer(t *testing.T, bodies ...string) (*Manager, *[]map[string]any) {
	t.Helper()
	var requests []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			t.Errorf("request = %s %s, want POST /v1/messages", r.Method, r.URL.Path)
		}
		if r.Header.Get("X-Api-Key") != "test-key" || r.Header.Get("Anthropic-Version") != "2026-10-21" || r.Header.Get("Authorization") != "" {
			t.Errorf("headers = %v", r.Header)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requests = append(requests, body)
		if len(requests) > len(bodies) {
			t.Errorf("unexpected request %d", len(requests))
			return
		}
		_, _ = w.Write([]byte(bodies[len(requests)-1]))
	}))
	t.Cleanup(server.Close)
	return anthropicManager(t, server, 5*time.Second), &requests
}

func anthropicMessageBody(stopReason, content string) string {
	return `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-6","content":` + content +
		`,"stop_reason":"` + stopReason + `","stop_sequence":null,"usage":{"input_tokens":10,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens":7}}`
}

func asJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(encoded)
}

func TestAnthropicGenerateText(t *testing.T) {
	manager, requests := messagesServer(t,
		anthropicMessageBody("end_turn", `[{"type":"thinking","thinking":"","signature":"sig"},{"type":"text","text":"pong"}]`),
		anthropicMessageBody("max_tokens", `[{"type":"text","text":"po"}]`))

	resp, err := manager.GenerateText(context.Background(), &TextRequest{Input: "ping", Instructions: "Be terse.", ReasoningEffort: "low"})
	if err != nil {
		t.Fatalf("GenerateText() error = %v", err)
	}
	if resp.Text != "pong" || resp.Provider != ProviderAnthropic || resp.ProviderResponseID != "msg_1" ||
		resp.Model != "claude-opus-5-6" || resp.FinishReason != FinishReasonCompleted {
		t.Fatalf("response = %+v", resp)
	}
	if resp.Usage == nil || *resp.Usage != (TokenUsage{InputTokens: 15, OutputTokens: 7, TotalTokens: 22, CachedInputTokens: 3, CacheWriteTokens: 2}) {
		t.Fatalf("usage = %+v, want cached input counted", resp.Usage)
	}
	want := `{"max_tokens":16000,"messages":[{"content":"ping","role":"user"}],"model":"claude-opus-5-6","output_config":{"effort":"low"},"system":"Be terse."}`
	if got := asJSON(t, (*requests)[0]); got != want {
		t.Fatalf("request = %s\nwant      %s", got, want)
	}

	cut, err := manager.GenerateText(context.Background(), &TextRequest{Input: "ping", MaxOutputTokens: 5})
	if err != nil || cut.FinishReason != FinishReasonMaxOutputTokens || cut.Text != "po" {
		t.Fatalf("truncated response = %+v, %v", cut, err)
	}
	if (*requests)[1]["max_tokens"] != float64(5) {
		t.Fatalf("max_tokens = %v, want 5", (*requests)[1]["max_tokens"])
	}
}

func TestAnthropicGenerateTextFailures(t *testing.T) {
	tests := []struct {
		name string
		body string
		want []error
	}{
		{"refusal discards partial text", anthropicMessageBody("refusal", `[{"type":"text","text":"partial"}]`), []error{ErrRefused}},
		{"schema failure", anthropicMessageBody("schema_enforcement_failed", `[]`), []error{ErrOutputMismatch}},
		{"nothing before the limit", anthropicMessageBody("max_tokens", `[]`), []error{ErrEmptyResponseText, ErrOutputTruncated}},
		{"empty answer", anthropicMessageBody("end_turn", `[]`), []error{ErrEmptyResponseText}},
		{"no stop reason", `{"id":"msg_1","content":[{"type":"text","text":"x"}]}`, []error{ErrInvalidProviderResponse}},
		{"negative usage", `{"stop_reason":"end_turn","content":[{"type":"text","text":"x"}],"usage":{"input_tokens":-1}}`, []error{ErrInvalidProviderResponse}},
		{"not JSON", `<html>`, []error{ErrInvalidProviderResponse}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager, _ := messagesServer(t, tt.body)
			_, err := manager.GenerateText(context.Background(), &TextRequest{Input: "ping"})
			for _, want := range tt.want {
				if !errors.Is(err, want) {
					t.Fatalf("error = %v, want %v", err, want)
				}
			}
		})
	}
}

func TestAnthropicHidesTheProviderErrorBody(t *testing.T) {
	const secret = "private-provider-diagnostic"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(529)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"` + secret + `"}}`))
	}))
	t.Cleanup(server.Close)
	manager := anthropicManager(t, server, 5*time.Second)
	ctx := context.Background()

	_, textErr := manager.GenerateText(ctx, &TextRequest{Input: "ping"})
	_, streamErr := manager.GenerateTextStream(ctx, &TextRequest{Input: "ping"})
	_, toolErr := manager.GenerateWithTools(ctx, &ToolRequest{Input: "ping", Tools: []Tool{weatherTool}})
	for _, err := range []error{textErr, streamErr, toolErr} {
		var providerErr *ProviderError
		if !errors.As(err, &providerErr) || providerErr.StatusCode != 529 || !providerErr.Retryable || providerErr.Provider != ProviderAnthropic {
			t.Fatalf("error = %#v, want a retryable 529", err)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "test-key") {
			t.Fatalf("error exposes private text: %v", err)
		}
	}
}

func TestAnthropicBlocksRedirectsAndOversizedResponses(t *testing.T) {
	reached := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	t.Cleanup(target.Close)
	redirect := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	t.Cleanup(redirect.Close)
	_, err := anthropicManager(t, redirect, 5*time.Second).GenerateText(context.Background(), &TextRequest{Input: "ping"})
	if !errors.Is(err, ErrProviderRequestFailed) || reached {
		t.Fatalf("redirect error = %v, reached target = %v", err, reached)
	}

	manager, _ := messagesServer(t, strings.Repeat("x", int(DefaultMaxResponseBytes)+1))
	if _, err = manager.GenerateText(context.Background(), &TextRequest{Input: "ping"}); !errors.Is(err, ErrProviderResponseTooLarge) {
		t.Fatalf("error = %v, want ErrProviderResponseTooLarge", err)
	}
}

func TestAnthropicHasNoEmbeddingsAndNeedsAValidConfig(t *testing.T) {
	manager, _ := messagesServer(t)
	_, err := manager.Embed(context.Background(), &EmbeddingRequest{Model: "m", Inputs: []string{"a"}})
	if !errors.Is(err, ErrEmbeddingUnsupported) {
		t.Fatalf("Embed() error = %v, want ErrEmbeddingUnsupported", err)
	}
	for _, cfg := range []ProviderConfig{{}, {APIKey: "k", BaseURL: "https://user:pass@example.com"}} {
		_, err = NewAnthropicProvider(cfg, time.Second, RequestLimits{}).GenerateText(context.Background(), &TextRequest{Model: "m", Input: "x"})
		if !errors.Is(err, ErrProviderNotConfigured) {
			t.Fatalf("config %+v error = %v, want ErrProviderNotConfigured", cfg, err)
		}
	}
}

const anthropicStart = "event: message_start\n" + `data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"claude-opus-5-6","stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":25,"output_tokens":1}}}`

func anthropicStream(t *testing.T, lines ...string) []StreamChunk {
	t.Helper()
	server := streamServer(t, false, nil, lines...)
	ch, err := anthropicManager(t, server, 5*time.Second).GenerateTextStream(context.Background(), &TextRequest{Input: "ping"})
	if err != nil {
		t.Fatalf("GenerateTextStream() error = %v", err)
	}
	return collect(ch)
}

func TestAnthropicStreamEmitsDeltasThenCompletionWithUsage(t *testing.T) {
	chunks := anthropicStream(t,
		anthropicStart,
		"event: content_block_start\n"+`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		"event: content_block_delta\n"+`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hidden"}}`,
		"event: content_block_delta\n"+`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}`,
		"event: content_block_stop\n"+`data: {"type":"content_block_stop","index":0}`,
		"event: content_block_start\n"+`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		"event: ping\n"+`data: {"type": "ping"}`,
		"event: content_block_delta\n"+`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hel"}}`,
		"event: added_later\n"+`data: {"type":"added_later"}`,
		"event: content_block_delta\n"+`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"lo"}}`,
		"event: message_delta\n"+`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":15}}`,
		"event: message_stop\n"+`data: {"type":"message_stop"}`,
	)
	if len(chunks) != 3 || chunks[0].Delta != "Hel" || chunks[1].Delta != "lo" {
		t.Fatalf("chunks = %+v, want two deltas and a completion", chunks)
	}
	completion := chunks[2].Completion
	if chunks[2].Kind != StreamEventCompleted || completion == nil || completion.ProviderResponseID != "msg_1" ||
		completion.Model != "claude-opus-5-6" || completion.FinishReason != FinishReasonCompleted {
		t.Fatalf("terminal chunk = %+v", chunks[2])
	}
	if completion.Usage == nil || *completion.Usage != (TokenUsage{InputTokens: 25, OutputTokens: 15, TotalTokens: 40}) {
		t.Fatalf("usage = %+v, want cumulative 25/15/40", completion.Usage)
	}
}

func TestAnthropicStreamFinishReasons(t *testing.T) {
	for stop, want := range map[string]string{
		"max_tokens": FinishReasonMaxOutputTokens, "refusal": FinishReasonRefusal,
		"stop_sequence": FinishReasonCompleted, "model_context_window_exceeded": "model_context_window_exceeded",
	} {
		chunks := anthropicStream(t, anthropicStart,
			`data: {"type":"message_delta","delta":{"stop_reason":"`+stop+`"},"usage":{"output_tokens":1}}`,
			`data: {"type":"message_stop"}`)
		if len(chunks) != 1 || chunks[0].Completion == nil || chunks[0].Completion.FinishReason != want {
			t.Fatalf("stop reason %q: chunks = %+v, want %q", stop, chunks, want)
		}
	}
}

func TestAnthropicStreamFailures(t *testing.T) {
	const delta = `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`
	const stop = `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`
	tests := map[string]struct {
		lines []string
		want  error
	}{
		"malformed event":       {[]string{anthropicStart, delta, `data: {"type":`}, ErrInvalidProviderResponse},
		"body ends early":       {[]string{anthropicStart, delta}, ErrInvalidProviderResponse},
		"body ends before stop": {[]string{anthropicStart, delta, stop}, ErrInvalidProviderResponse},
		"no stop reason":        {[]string{anthropicStart, delta, `data: {"type":"message_stop"}`}, ErrInvalidProviderResponse},
		"no message start":      {[]string{delta, stop, `data: {"type":"message_stop"}`}, ErrInvalidProviderResponse},
		"negative usage":        {[]string{anthropicStart, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":-1}}`, `data: {"type":"message_stop"}`}, ErrInvalidProviderResponse},
		"schema failure":        {[]string{anthropicStart, `data: {"type":"message_delta","delta":{"stop_reason":"schema_enforcement_failed"}}`, `data: {"type":"message_stop"}`}, ErrOutputMismatch},
		"oversized event":       {[]string{anthropicStart, `data: {"type":"ping","x":"` + strings.Repeat("x", DefaultMaxStreamEventBytes) + `"}`}, ErrInvalidProviderResponse},
		"error event":           {[]string{anthropicStart, delta, `data: {"type":"error","error":{"type":"overloaded_error","message":"private"}}`}, ErrProviderRequestFailed},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			chunks := anthropicStream(t, tt.lines...)
			if len(chunks) == 0 {
				t.Fatal("stream closed without a terminal chunk")
			}
			last := chunks[len(chunks)-1]
			if last.Kind != StreamEventError || !errors.Is(last.Err, tt.want) || strings.Contains(last.Err.Error(), "private") {
				t.Fatalf("terminal chunk = %+v, want %v", last, tt.want)
			}
			var providerErr *ProviderError
			if errors.As(last.Err, &providerErr) && !providerErr.Retryable {
				t.Fatal("an overloaded provider must be retryable")
			}
		})
	}
}

func TestAnthropicStreamHonorsTheRequestTimeout(t *testing.T) {
	gone := make(chan struct{})
	server := streamServer(t, true, gone, anthropicStart)
	ch, err := anthropicManager(t, server, 100*time.Millisecond).GenerateTextStream(context.Background(), &TextRequest{Input: "ping"})
	if err != nil {
		t.Fatalf("GenerateTextStream() error = %v", err)
	}
	chunks := collect(ch)
	if len(chunks) != 1 || !errors.Is(chunks[0].Err, context.DeadlineExceeded) {
		t.Fatalf("chunks = %+v, want a deadline error", chunks)
	}
	<-gone
}

func TestAnthropicToolConversation(t *testing.T) {
	first := `[{"type":"thinking","thinking":"","signature":"sig=="},{"type":"text","text":"Checking."},` +
		`{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{"city":"Paris"}},` +
		`{"type":"tool_use","id":"toolu_2","name":"get_weather","input":{"city":"Rome"}}]`
	manager, requests := messagesServer(t,
		anthropicMessageBody("tool_use", first),
		anthropicMessageBody("end_turn", `[{"type":"text","text":"Mild."}]`))
	ctx := context.Background()

	resp, err := manager.GenerateWithTools(ctx, &ToolRequest{Input: "Weather?", Instructions: "Be brief.", Tools: []Tool{weatherTool}})
	if err != nil {
		t.Fatalf("first turn: %v", err)
	}
	if resp.Text != "Checking." || len(resp.Calls) != 2 || resp.Calls[0].ID != "toolu_1" || string(resp.Calls[1].Arguments) != `{"city":"Rome"}` {
		t.Fatalf("first turn = %+v", resp)
	}
	if resp.Usage == nil || resp.Usage.TotalTokens != 22 {
		t.Fatalf("usage = %+v", resp.Usage)
	}

	for name, results := range map[string][]ToolResult{
		"missing":  {{CallID: "toolu_1"}},
		"repeated": {{CallID: "toolu_1"}, {CallID: "toolu_1"}},
		"unknown":  {{CallID: "toolu_1"}, {CallID: "toolu_9"}},
	} {
		if _, err = manager.GenerateWithTools(ctx, &ToolRequest{Tools: []Tool{weatherTool}, State: resp.State, Results: results}); !errors.Is(err, ErrToolResultsMismatch) {
			t.Fatalf("%s results: error = %v, want ErrToolResultsMismatch", name, err)
		}
	}

	final, err := manager.GenerateWithTools(ctx, &ToolRequest{
		Input: "Celsius please.", Tools: []Tool{weatherTool}, State: resp.State,
		Results: []ToolResult{{CallID: "toolu_1", Output: "18"}, {CallID: "toolu_2", Output: "unavailable", IsError: true}},
	})
	if err != nil || final.Text != "Mild." || len(final.Calls) != 0 {
		t.Fatalf("second turn = %+v, %v", final, err)
	}
	if len(*requests) != 2 {
		t.Fatalf("requests = %d, want 2: a mismatch must not reach the provider", len(*requests))
	}
	tools := asJSON(t, (*requests)[0]["tools"])
	if tools != `[{"description":"Current weather for a city","input_schema":{"properties":{"city":{"type":"string"}},"required":["city"],"type":"object"},"name":"get_weather"}]` {
		t.Fatalf("tools = %s", tools)
	}
	messages, ok := (*requests)[1]["messages"].([]any)
	if !ok || len(messages) != 3 {
		t.Fatalf("messages = %v", (*requests)[1]["messages"])
	}
	var replayed any
	if err = json.Unmarshal([]byte(`{"role":"assistant","content":`+first+`}`), &replayed); err != nil {
		t.Fatal(err)
	}
	if asJSON(t, messages[1]) != asJSON(t, replayed) {
		t.Fatalf("assistant turn was not replayed unchanged: %s", asJSON(t, messages[1]))
	}
	want := `{"content":[{"content":"18","tool_use_id":"toolu_1","type":"tool_result"},{"content":"unavailable","is_error":true,"tool_use_id":"toolu_2","type":"tool_result"},{"text":"Celsius please.","type":"text"}],"role":"user"}`
	if got := asJSON(t, messages[2]); got != want {
		t.Fatalf("results message = %s\nwant              %s", got, want)
	}
}

func TestAnthropicToolTurnRejectsUnsafeOutput(t *testing.T) {
	const call = `{"type":"tool_use","id":"t1","name":"get_weather","input":{"city":"Paris"}}`
	tests := []struct {
		name, stop, content string
		want                error
	}{
		{"tool that was not offered", "tool_use", `[{"type":"tool_use","id":"t1","name":"other","input":{}}]`, ErrInvalidProviderResponse},
		{"repeated ID", "tool_use", `[` + call + `,` + call + `]`, ErrInvalidProviderResponse},
		{"arguments not an object", "tool_use", `[{"type":"tool_use","id":"t1","name":"get_weather","input":"x"}]`, ErrInvalidProviderResponse},
		{"stopped for tools without a call", "tool_use", `[{"type":"text","text":"x"}]`, ErrInvalidProviderResponse},
		{"call without stopping for tools", "end_turn", `[` + call + `]`, ErrInvalidProviderResponse},
		{"half-written call", "max_tokens", `[` + call + `]`, ErrOutputTruncated},
		{"refusal", "refusal", `[` + call + `]`, ErrRefused},
		{"paused", "pause_turn", `[` + call + `]`, ErrInvalidProviderResponse},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager, _ := messagesServer(t, anthropicMessageBody(tt.stop, tt.content))
			resp, err := manager.GenerateWithTools(context.Background(), &ToolRequest{Input: "x", Tools: []Tool{weatherTool}})
			if !errors.Is(err, tt.want) || resp != nil {
				t.Fatalf("GenerateWithTools() = %+v, %v, want %v", resp, err, tt.want)
			}
		})
	}
}

func TestAnthropicRejectsForeignState(t *testing.T) {
	manager, _ := messagesServer(t)
	for _, state := range []string{`nope`, `[]`, `[{"role":"system","content":"x"}]`, `[{"role":"user","content":"x"}]`, `[{"type":"function_call","call_id":"c"}]`} {
		_, err := manager.GenerateWithTools(context.Background(), &ToolRequest{Input: "x", Tools: []Tool{weatherTool}, State: []byte(state)})
		if !errors.Is(err, ErrInvalidToolState) {
			t.Fatalf("state %s: error = %v, want ErrInvalidToolState", state, err)
		}
	}
	_, err := manager.GenerateWithTools(context.Background(), &ToolRequest{Tools: []Tool{weatherTool}, State: []byte(`[{"role":"user","content":"x"},{"role":"assistant","content":[]}]`)})
	if !errors.Is(err, ErrInputRequired) {
		t.Fatalf("error = %v, want ErrInputRequired", err)
	}
}
