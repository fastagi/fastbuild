package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	anthropicAnswer = `{"id":"msg_1","model":"claude","stop_reason":"end_turn","content":[{"type":"text","text":"pong"}],"usage":{"input_tokens":5,"cache_creation_input_tokens":20,"cache_read_input_tokens":100,"output_tokens":3}}`
	openAIAnswer    = `{"id":"resp_1","model":"gpt","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"pong"}]}],"usage":{"input_tokens":125,"input_tokens_details":{"cached_tokens":100,"cache_write_tokens":20},"output_tokens":3,"total_tokens":128}}`
)

// upstream serves handler and records the decoded request bodies.
func upstream(t *testing.T, handler http.HandlerFunc) (url string, bodies func() []map[string]any) {
	t.Helper()
	received := make(chan map[string]any, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
		}
		var body map[string]any
		if err = json.Unmarshal(raw, &body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		received <- body
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return server.URL, func() []map[string]any {
		var all []map[string]any
		for {
			select {
			case body := <-received:
				all = append(all, body)
			default:
				return all
			}
		}
	}
}

func answer(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }
}

func realPair(openAIURL, anthropicURL string, timeout time.Duration) *Manager {
	return NewManager(Config{
		Enabled: true, DefaultProvider: ProviderOpenAI, DefaultModel: "gpt", RequestTimeout: timeout,
		Fallbacks: []Target{{Provider: ProviderAnthropic, Model: "claude"}},
		OpenAI:    ProviderConfig{APIKey: "k", BaseURL: openAIURL}, Anthropic: ProviderConfig{APIKey: "k", BaseURL: anthropicURL},
	})
}

func TestAdaptersClassifyOutages(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	untrusted := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(untrusted.Close)
	untrusted.Config.ErrorLog = nil
	serve := func(handler http.HandlerFunc) string {
		url, _ := upstream(t, handler)
		return url
	}
	status := func(code int) string {
		return serve(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
	}
	for name, tt := range map[string]struct {
		url      string
		outcome  AttemptOutcome
		failover bool
	}{
		"overloaded":         {status(503), AttemptUnavailable, true},
		"rate limited":       {status(429), AttemptRateLimited, true},
		"connection refused": {closed.URL, AttemptUnreachable, true},
		"dropped while answering": {serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, `{"id":`)
		}), AttemptUnreachable, true},
		"no answer in time": {serve(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
		}), AttemptTimeout, true},
		"failed by the server": {serve(answer(`{"id":"r","status":"failed","error":{"code":"server_error","message":"private"}}`)), AttemptUnavailable, true},
		"failed by the prompt": {serve(answer(`{"id":"r","status":"failed","error":{"code":"invalid_prompt","message":"private"}}`)), AttemptFailed, false},
		"invalid request":      {status(400), AttemptFailed, false},
		"bad key":              {status(401), AttemptFailed, false},
		"redirect": {serve(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:1/", http.StatusTemporaryRedirect)
		}), AttemptFailed, false},
		"untrusted certificate": {untrusted.URL, AttemptFailed, false},
		"not JSON":              {serve(answer(`<html>`)), AttemptFailed, false},
	} {
		t.Run(name, func(t *testing.T) {
			backup, bodies := upstream(t, answer(anthropicAnswer))
			manager := realPair(tt.url, backup, 500*time.Millisecond)
			check := func(operation string, attempts []Attempt, err error) {
				if !tt.failover {
					if err == nil || classifyFailure(context.Background(), err) != tt.outcome || len(bodies()) != 0 {
						t.Fatalf("%s: err = %v, want one %s attempt", operation, err, tt.outcome)
					}
					return
				}
				if err != nil || len(attempts) != 2 || attempts[0].Outcome != tt.outcome || attempts[1].Provider != ProviderAnthropic {
					t.Fatalf("%s: attempts = %+v, err = %v, want failover after %s", operation, attempts, err, tt.outcome)
				}
				if got := bodies(); len(got) != 1 || got[0]["model"] != "claude" {
					t.Fatalf("%s: backup received %v", operation, got)
				}
			}
			text, err := manager.GenerateText(context.Background(), &TextRequest{Input: "ping"})
			if err != nil {
				text = &TextResponse{}
			}
			check("text", text.Attempts, err)
			turn, err := manager.GenerateWithTools(context.Background(), &ToolRequest{Input: "ping", Tools: []Tool{{Name: "t", Parameters: []byte(`{}`)}}})
			if err != nil {
				turn = &ToolResponse{}
			}
			check("tools", turn.Attempts, err)
		})
	}
}

func TestAdapterStreamFailsOverOnEarlyFailure(t *testing.T) {
	backupLines := strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude","usage":{"input_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":20,"output_tokens":1}}}`,
		`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"pong"}}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
		`data: {"type":"message_stop"}`,
	}, "\n\n") + "\n\n"
	for name, tt := range map[string]struct {
		body     string
		cut      bool
		failover bool
	}{
		"error event":            {`data: {"type":"error","code":"server_error","message":"private"}` + "\n\n", false, true},
		"failed response":        {`data: {"type":"response.failed","response":{"error":{"code":"rate_limit_exceeded"}}}` + "\n\n", false, true},
		"connection drops":       {`data: {"type":"response.created"}` + "\n\n", true, true},
		"permanent failure":      {`data: {"type":"response.failed","response":{"error":{"code":"invalid_prompt"}}}` + "\n\n", false, false},
		"drops after some text":  {`data: {"type":"response.output_text.delta","delta":"po"}` + "\n\n", true, false},
		"malformed event":        {"data: {\n\n", false, false},
		"ends without any event": {"", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			primary, _ := upstream(t, func(w http.ResponseWriter, _ *http.Request) {
				if tt.cut {
					w.Header().Set("Content-Length", "100000")
				}
				_, _ = io.WriteString(w, tt.body)
			})
			backup, bodies := upstream(t, answer(backupLines))
			chunks, err := realPair(primary, backup, 5*time.Second).GenerateTextStream(context.Background(), &TextRequest{Input: "ping"})
			if err != nil {
				t.Fatal(err)
			}
			all := collect(chunks)
			last := all[len(all)-1]
			if !tt.failover {
				if last.Kind != StreamEventError || len(bodies()) != 0 {
					t.Fatalf("last = %+v, want an error without failover", last)
				}
				return
			}
			want := TokenUsage{InputTokens: 125, OutputTokens: 3, TotalTokens: 128, CachedInputTokens: 100, CacheWriteTokens: 20}
			if last.Kind != StreamEventCompleted || last.Completion.Provider != ProviderAnthropic || len(last.Completion.Attempts) != 2 || *last.Completion.Usage != want {
				t.Fatalf("last = %+v", last)
			}
		})
	}
}

func TestRetryAfterHeader(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for name, tt := range map[string]struct {
		header map[string]string
		want   time.Duration
	}{
		"seconds":      {map[string]string{"Retry-After": "7"}, 7 * time.Second},
		"milliseconds": {map[string]string{"Retry-After-Ms": "250", "Retry-After": "7"}, 250 * time.Millisecond},
		"date":         {map[string]string{"Retry-After": now.Add(9 * time.Second).Format(http.TimeFormat)}, 9 * time.Second},
		"past date":    {map[string]string{"Retry-After": now.Add(-time.Hour).Format(http.TimeFormat)}, 0},
		"negative":     {map[string]string{"Retry-After": "-5"}, 0},
		"malformed":    {map[string]string{"Retry-After": "soon", "Retry-After-Ms": "x"}, 0},
		"missing":      {nil, 0},
	} {
		header := http.Header{}
		for key, value := range tt.header {
			header.Set(key, value)
		}
		if got := retryAfter(header, now); got != tt.want {
			t.Errorf("%s: retryAfter = %s, want %s", name, got, tt.want)
		}
	}

	url, _ := upstream(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err := NewOpenAIProvider(ProviderConfig{APIKey: "k", BaseURL: url}, time.Second, RequestLimits{}).
		GenerateText(context.Background(), &TextRequest{Model: "gpt", Input: "x"})
	var providerErr *ProviderError
	if !errors.As(err, &providerErr) || providerErr.RetryAfter != 3*time.Second {
		t.Fatalf("err = %#v, want RetryAfter 3s", err)
	}
}

// jsonValue decodes a literal for comparison with a recorded body.
func jsonValue(t *testing.T, raw string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatalf("%v in %s", err, raw)
	}
	return value
}

func requireField(t *testing.T, body map[string]any, field, want string) {
	t.Helper()
	got, present := body[field]
	if want == "" {
		if present {
			t.Errorf("%s = %v, want it absent", field, got)
		}
		return
	}
	if !reflect.DeepEqual(got, jsonValue(t, want)) {
		t.Errorf("%s = %v, want %s", field, got, want)
	}
}

var cacheTools = []Tool{{Name: "a", Parameters: []byte(`{}`)}, {Name: "b", Parameters: []byte(`{}`)}}

func TestAnthropicPromptCacheMarkers(t *testing.T) {
	url, bodies := upstream(t, answer(anthropicAnswer))
	provider := NewAnthropicProvider(ProviderConfig{APIKey: "k", BaseURL: url}, time.Second, RequestLimits{})
	cache := &PromptCache{Context: " Book. ", Key: "tenant-1"}

	resp, err := provider.GenerateText(context.Background(), &TextRequest{Model: "claude", Input: "Q", Instructions: "Rules.", Cache: cache})
	if err != nil {
		t.Fatal(err)
	}
	want := TokenUsage{InputTokens: 125, OutputTokens: 3, TotalTokens: 128, CachedInputTokens: 100, CacheWriteTokens: 20}
	if *resp.Usage != want {
		t.Fatalf("usage = %+v, want %+v", *resp.Usage, want)
	}
	body := bodies()[0]
	requireField(t, body, "system", `[{"type":"text","text":"Rules.","cache_control":{"type":"ephemeral"}}]`)
	requireField(t, body, "messages", `[{"role":"user","content":[{"type":"text","text":"Book.","cache_control":{"type":"ephemeral"}},{"type":"text","text":"Q"}]}]`)
	requireField(t, body, "cache_control", "") // the question changes, so it is not written to the cache
	requireField(t, body, "prompt_cache_key", "")

	if _, err = provider.GenerateText(context.Background(), &TextRequest{Model: "claude", Input: "Q", Instructions: "Rules."}); err != nil {
		t.Fatal(err)
	}
	body = bodies()[0]
	requireField(t, body, "system", `"Rules."`)
	requireField(t, body, "messages", `[{"role":"user","content":"Q"}]`)

	// A conversation: tools carry the marker without instructions, and later turns add no block.
	turn, err := provider.GenerateWithTools(context.Background(), &ToolRequest{Model: "claude", Input: "Q", Tools: cacheTools, Cache: cache})
	if err != nil {
		t.Fatal(err)
	}
	body = bodies()[0]
	requireField(t, body, "system", "")
	requireField(t, body, "tools", `[{"name":"a","input_schema":{}},{"name":"b","input_schema":{},"cache_control":{"type":"ephemeral"}}]`)
	requireField(t, body, "cache_control", `{"type":"ephemeral"}`)
	if _, err = provider.GenerateWithTools(context.Background(), &ToolRequest{
		Model: "claude", Input: "More", Instructions: "Rules.", Tools: cacheTools, Cache: cache, State: turn.State,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(bodies()[0])
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(raw), `"cache_control"`); got != 3 {
		t.Fatalf("second turn has %d cache markers, want 3 of the 4 allowed: %s", got, raw)
	}
	if got := strings.Count(string(raw), "Book."); got != 1 {
		t.Fatalf("second turn repeats the context %d times", got)
	}
}

func TestOpenAIPromptCacheOrder(t *testing.T) {
	url, bodies := upstream(t, answer(openAIAnswer))
	provider := NewOpenAIProvider(ProviderConfig{APIKey: "k", BaseURL: url}, time.Second, RequestLimits{})
	cache := &PromptCache{Context: "Book.", Key: "tenant-1"}

	resp, err := provider.GenerateText(context.Background(), &TextRequest{Model: "gpt", Input: "Q", Instructions: "Rules.", Cache: cache})
	if err != nil {
		t.Fatal(err)
	}
	want := TokenUsage{InputTokens: 125, OutputTokens: 3, TotalTokens: 128, CachedInputTokens: 100, CacheWriteTokens: 20}
	if *resp.Usage != want {
		t.Fatalf("usage = %+v, want %+v", *resp.Usage, want)
	}
	const rules, book, question = `{"role":"developer","content":"Rules."}`, `{"role":"user","content":"Book."}`, `{"role":"user","content":"Q"}`
	body := bodies()[0]
	requireField(t, body, "instructions", "")
	requireField(t, body, "input", `[`+rules+`,`+book+`,`+question+`]`)
	requireField(t, body, "prompt_cache_key", `"tenant-1"`)

	turn, err := provider.GenerateWithTools(context.Background(), &ToolRequest{Model: "gpt", Input: "Q", Instructions: "Rules.", Tools: cacheTools, Cache: cache})
	if err != nil {
		t.Fatal(err)
	}
	body = bodies()[0]
	requireField(t, body, "instructions", "")
	requireField(t, body, "input", `[`+rules+`,`+book+`,`+question+`]`)
	if strings.Contains(string(turn.State), "Rules.") {
		t.Fatalf("state holds the instructions, which every turn sends: %s", turn.State)
	}
	if _, err = provider.GenerateWithTools(context.Background(), &ToolRequest{
		Model: "gpt", Input: "More", Instructions: "Rules.", Tools: cacheTools, Cache: cache, State: turn.State,
	}); err != nil {
		t.Fatal(err)
	}
	input, ok := bodies()[0]["input"].([]any)
	if !ok || len(input) != 5 || !reflect.DeepEqual(input[:3], jsonValue(t, `[`+rules+`,`+book+`,`+question+`]`)) {
		t.Fatalf("second turn input = %v, want the first turn's input as its prefix", input)
	}
}

func TestPromptCacheValidation(t *testing.T) {
	manager := realPair("http://127.0.0.1:1", "http://127.0.0.1:1", time.Second)
	for name, tt := range map[string]struct {
		cache *PromptCache
		want  error
	}{
		"key with a space":  {&PromptCache{Key: "a b"}, ErrInvalidPromptCache},
		"long key":          {&PromptCache{Key: strings.Repeat("k", 65)}, ErrInvalidPromptCache},
		"context not UTF-8": {&PromptCache{Context: "\xff"}, ErrInvalidInput},
		"context too large": {&PromptCache{Context: strings.Repeat("x", DefaultMaxInputBytes)}, ErrInputTooLarge},
	} {
		if _, err := manager.GenerateText(context.Background(), &TextRequest{Input: "x", Cache: tt.cache}); !errors.Is(err, tt.want) {
			t.Errorf("text, %s: err = %v, want %v", name, err, tt.want)
		}
		if _, err := manager.GenerateWithTools(context.Background(), &ToolRequest{Input: "x", Tools: cacheTools, Cache: tt.cache}); !errors.Is(err, tt.want) {
			t.Errorf("tools, %s: err = %v, want %v", name, err, tt.want)
		}
	}
	negative := int64(-1)
	if _, ok := (&openAIUsage{InputTokensDetails: struct {
		CachedTokens     int64 `json:"cached_tokens"`
		CacheWriteTokens int64 `json:"cache_write_tokens"`
	}{CachedTokens: negative}}).neutral(); ok {
		t.Error("a negative cached count was accepted")
	}
}
