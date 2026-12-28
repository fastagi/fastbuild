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

var weatherTool = Tool{
	Name:        "get_weather",
	Description: "Current weather for a city",
	Parameters:  json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}`),
}

func toolManager(t *testing.T, handler http.HandlerFunc) *Manager {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewManager(Config{
		Enabled:         true,
		DefaultProvider: ProviderOpenAI,
		DefaultModel:    "gpt-5",
		RequestTimeout:  5 * time.Second,
		OpenAI:          ProviderConfig{APIKey: "test-key", BaseURL: server.URL},
	})
}

func writeToolResponse(t *testing.T, w http.ResponseWriter, output string) {
	t.Helper()
	if _, err := w.Write([]byte(`{"id":"resp_1","model":"gpt-5","status":"completed","output":` + output + `}`)); err != nil {
		t.Errorf("write response: %v", err)
	}
}

type toolTurn struct {
	Model        string            `json:"model"`
	Instructions string            `json:"instructions"`
	Input        []map[string]any  `json:"input"`
	Tools        []map[string]any  `json:"tools"`
	Raw          map[string]any    `json:"-"`
	Reasoning    map[string]string `json:"reasoning"`
}

func TestGenerateWithToolsRunsATwoTurnConversation(t *testing.T) {
	turn := 0
	manager := toolManager(t, func(w http.ResponseWriter, r *http.Request) {
		turn++
		if r.URL.Path != "/responses" {
			t.Errorf("path = %s, want /responses", r.URL.Path)
		}
		var body toolTurn
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if len(body.Tools) != 1 || body.Tools[0]["type"] != "function" || body.Tools[0]["name"] != "get_weather" {
			t.Errorf("turn %d tools = %v", turn, body.Tools)
		}
		switch turn {
		case 1:
			if len(body.Input) != 1 || body.Input[0]["role"] != "user" || body.Input[0]["content"] != "Weather in Paris?" {
				t.Errorf("turn 1 input = %v", body.Input)
			}
			if body.Instructions != "Be brief." || body.Reasoning["effort"] != "low" {
				t.Errorf("turn 1 instructions/reasoning = %q / %v", body.Instructions, body.Reasoning)
			}
			// A reasoning item with a null field: it must be replayed, without the null.
			writeToolResponse(t, w, `[
				{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":null},
				{"type":"function_call","id":"fc_1","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"Paris\"}","status":"completed"}
			]`)
		case 2:
			if len(body.Input) != 4 {
				t.Fatalf("turn 2 input has %d items, want 4: %v", len(body.Input), body.Input)
			}
			if body.Input[0]["role"] != "user" {
				t.Errorf("turn 2 item 0 = %v, want the original user input", body.Input[0])
			}
			if body.Input[1]["type"] != "reasoning" || body.Input[1]["id"] != "rs_1" {
				t.Errorf("turn 2 item 1 = %v, want the reasoning item replayed", body.Input[1])
			}
			if _, hasNull := body.Input[1]["encrypted_content"]; hasNull {
				t.Error("turn 2 replays a null field; the provider rejects those")
			}
			if body.Input[2]["type"] != "function_call" || body.Input[2]["call_id"] != "call_1" {
				t.Errorf("turn 2 item 2 = %v, want the function call replayed", body.Input[2])
			}
			if body.Input[3]["type"] != "function_call_output" || body.Input[3]["call_id"] != "call_1" || body.Input[3]["output"] != `{"temp_c":18}` {
				t.Errorf("turn 2 item 3 = %v, want the tool result", body.Input[3])
			}
			writeToolResponse(t, w, `[{"type":"message","content":[{"type":"output_text","text":" It is 18°C in Paris. "}]}]`)
		default:
			t.Errorf("unexpected turn %d", turn)
		}
	})

	first, err := manager.GenerateWithTools(context.Background(), &ToolRequest{
		Input: " Weather in Paris? ", Instructions: "Be brief.", ReasoningEffort: "low", Tools: []Tool{weatherTool},
	})
	if err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	if first.Text != "" || len(first.Calls) != 1 {
		t.Fatalf("turn 1 = %+v, want one call and no text", first)
	}
	call := first.Calls[0]
	if call.ID != "call_1" || call.Name != "get_weather" || string(call.Arguments) != `{"city":"Paris"}` {
		t.Fatalf("call = %+v", call)
	}
	if first.Provider != ProviderOpenAI || first.ProviderResponseID != "resp_1" || len(first.State) == 0 {
		t.Fatalf("turn 1 metadata = %+v", first)
	}

	second, err := manager.GenerateWithTools(context.Background(), &ToolRequest{
		Instructions: "Be brief.", ReasoningEffort: "low", Tools: []Tool{weatherTool},
		State: first.State, Results: []ToolResult{{CallID: call.ID, Output: `{"temp_c":18}`}},
	})
	if err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	if second.Text != "It is 18°C in Paris." || len(second.Calls) != 0 {
		t.Fatalf("turn 2 = %+v, want the final text", second)
	}
	if turn != 2 {
		t.Fatalf("provider saw %d turns, want 2", turn)
	}
}

func TestGenerateWithToolsRejectsUnsafeProviderOutput(t *testing.T) {
	cases := map[string]struct {
		output string
		want   error
	}{
		"call to a tool that was not offered": {`[{"type":"function_call","call_id":"c1","name":"delete_everything","arguments":"{}"}]`, ErrInvalidProviderResponse},
		"arguments are not an object":         {`[{"type":"function_call","call_id":"c1","name":"get_weather","arguments":"[1,2]"}]`, ErrInvalidProviderResponse},
		"arguments are not JSON":              {`[{"type":"function_call","call_id":"c1","name":"get_weather","arguments":"{city:"}]`, ErrInvalidProviderResponse},
		"missing call ID":                     {`[{"type":"function_call","name":"get_weather","arguments":"{}"}]`, ErrInvalidProviderResponse},
		"repeated call ID": {`[
			{"type":"function_call","call_id":"c1","name":"get_weather","arguments":"{}"},
			{"type":"function_call","call_id":"c1","name":"get_weather","arguments":"{}"}]`, ErrInvalidProviderResponse},
		"neither text nor calls": {`[{"type":"reasoning","id":"rs_1"}]`, ErrEmptyResponseText},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			manager := toolManager(t, func(w http.ResponseWriter, _ *http.Request) {
				writeToolResponse(t, w, tc.output)
			})
			_, err := manager.GenerateWithTools(context.Background(), &ToolRequest{Input: "hi", Tools: []Tool{weatherTool}})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestGenerateWithToolsRejectsAnIncompleteResponse(t *testing.T) {
	manager := toolManager(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"r","model":"gpt-5","status":"incomplete","output":[{"type":"function_call","call_id":"c1","name":"get_weather","arguments":"{}"}]}`))
	})
	_, err := manager.GenerateWithTools(context.Background(), &ToolRequest{Input: "hi", Tools: []Tool{weatherTool}})
	if !errors.Is(err, ErrInvalidProviderResponse) {
		t.Fatalf("err = %v, want ErrInvalidProviderResponse", err)
	}
}

func TestGenerateWithToolsAcceptsEmptyArgumentsAsAnEmptyObject(t *testing.T) {
	manager := toolManager(t, func(w http.ResponseWriter, _ *http.Request) {
		writeToolResponse(t, w, `[{"type":"function_call","call_id":"c1","name":"get_weather","arguments":""}]`)
	})
	resp, err := manager.GenerateWithTools(context.Background(), &ToolRequest{Input: "hi", Tools: []Tool{weatherTool}})
	if err != nil || len(resp.Calls) != 1 || string(resp.Calls[0].Arguments) != `{}` {
		t.Fatalf("resp = %+v, err = %v", resp, err)
	}
}

func TestGenerateWithToolsRequiresResultsForExactlyThePendingCalls(t *testing.T) {
	calls := 0
	manager := toolManager(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		writeToolResponse(t, w, `[
			{"type":"function_call","call_id":"c1","name":"get_weather","arguments":"{}"},
			{"type":"function_call","call_id":"c2","name":"get_weather","arguments":"{}"}]`)
	})
	first, err := manager.GenerateWithTools(context.Background(), &ToolRequest{Input: "hi", Tools: []Tool{weatherTool}})
	if err != nil {
		t.Fatalf("turn 1: %v", err)
	}

	cases := map[string][]ToolResult{
		"no results":          nil,
		"one of two":          {{CallID: "c1", Output: "ok"}},
		"an unknown call":     {{CallID: "c1", Output: "ok"}, {CallID: "c9", Output: "ok"}},
		"the same call twice": {{CallID: "c1", Output: "ok"}, {CallID: "c1", Output: "ok"}},
		"a blank call ID":     {{CallID: "c1", Output: "ok"}, {CallID: " ", Output: "ok"}},
	}
	for name, results := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := manager.GenerateWithTools(context.Background(), &ToolRequest{
				Tools: []Tool{weatherTool}, State: first.State, Results: results,
			})
			if !errors.Is(err, ErrToolResultsMismatch) {
				t.Fatalf("err = %v, want ErrToolResultsMismatch", err)
			}
		})
	}
	if calls != 1 {
		t.Fatalf("provider was called %d times; mismatched results must not reach it", calls)
	}
}

func TestGenerateWithToolsValidatesBeforeCallingTheProvider(t *testing.T) {
	manager := toolManager(t, func(http.ResponseWriter, *http.Request) {
		t.Error("the provider must not be called for an invalid request")
	})
	tooMany := make([]Tool, MaxTools+1)
	for i := range tooMany {
		tooMany[i] = Tool{Name: "t" + strings.Repeat("x", i), Parameters: weatherTool.Parameters}
	}
	object := json.RawMessage(`{"type":"object"}`)
	cases := map[string]struct {
		req  *ToolRequest
		want error
	}{
		"nil request":             {nil, ErrInputRequired},
		"no tools":                {&ToolRequest{Input: "hi"}, ErrToolsRequired},
		"too many tools":          {&ToolRequest{Input: "hi", Tools: tooMany}, ErrInvalidTool},
		"bad tool name":           {&ToolRequest{Input: "hi", Tools: []Tool{{Name: "get weather", Parameters: object}}}, ErrInvalidTool},
		"duplicate tool name":     {&ToolRequest{Input: "hi", Tools: []Tool{weatherTool, weatherTool}}, ErrInvalidTool},
		"parameters not object":   {&ToolRequest{Input: "hi", Tools: []Tool{{Name: "t", Parameters: json.RawMessage(`"string"`)}}}, ErrInvalidTool},
		"parameters missing":      {&ToolRequest{Input: "hi", Tools: []Tool{{Name: "t"}}}, ErrInvalidTool},
		"no input and no state":   {&ToolRequest{Tools: []Tool{weatherTool}}, ErrInputRequired},
		"results without state":   {&ToolRequest{Input: "hi", Tools: []Tool{weatherTool}, Results: []ToolResult{{CallID: "c1"}}}, ErrToolResultsMismatch},
		"state is not ours":       {&ToolRequest{Tools: []Tool{weatherTool}, State: []byte(`{"not":"a list"}`)}, ErrInvalidToolState},
		"state is empty list":     {&ToolRequest{Tools: []Tool{weatherTool}, State: []byte(`[]`)}, ErrInvalidToolState},
		"invalid model":           {&ToolRequest{Input: "hi", Model: "bad model", Tools: []Tool{weatherTool}}, ErrInvalidModel},
		"invalid reasoning":       {&ToolRequest{Input: "hi", ReasoningEffort: "a b", Tools: []Tool{weatherTool}}, ErrInvalidReasoningEffort},
		"invalid utf-8":           {&ToolRequest{Input: "\xff", Tools: []Tool{weatherTool}}, ErrInvalidInput},
		"input too large":         {&ToolRequest{Input: strings.Repeat("a", DefaultMaxInputBytes+1), Tools: []Tool{weatherTool}}, ErrInputTooLarge},
		"state counts toward cap": {&ToolRequest{Input: "hi", Tools: []Tool{weatherTool}, State: []byte(`["` + strings.Repeat("a", DefaultMaxInputBytes) + `"]`)}, ErrInputTooLarge},
		"unknown provider":        {&ToolRequest{Provider: "other", Input: "hi", Tools: []Tool{weatherTool}}, ErrProviderNotConfigured},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := manager.GenerateWithTools(context.Background(), tc.req); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestGenerateWithToolsReportsDisabledAndUnsupported(t *testing.T) {
	req := &ToolRequest{Input: "hi", Model: "m", Tools: []Tool{weatherTool}}
	if _, err := NewManager(Config{Enabled: false}).GenerateWithTools(context.Background(), req); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled: err = %v, want ErrDisabled", err)
	}
	textOnly := &Manager{
		enabled:         true,
		defaultProvider: "text-only",
		limits:          normalizeRequestLimits(RequestLimits{}),
		providers:       map[string]Provider{"text-only": textOnlyProvider{}},
	}
	if _, err := textOnly.GenerateWithTools(context.Background(), req); !errors.Is(err, ErrToolsUnsupported) {
		t.Fatalf("text-only provider: err = %v, want ErrToolsUnsupported", err)
	}
}

func TestGenerateWithToolsHidesTheProviderErrorBody(t *testing.T) {
	const secret = "sk-live-leaked-key"
	manager := toolManager(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"` + secret + `"}}`))
	})
	_, err := manager.GenerateWithTools(context.Background(), &ToolRequest{Input: "hi", Tools: []Tool{weatherTool}})
	var providerErr *ProviderError
	if !errors.As(err, &providerErr) || providerErr.StatusCode != http.StatusBadRequest || providerErr.Retryable {
		t.Fatalf("err = %v, want a non-retryable 400 ProviderError", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaks the provider body: %v", err)
	}
}
