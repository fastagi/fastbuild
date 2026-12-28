package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

type contact struct {
	Name string `json:"name"`
	Age  int    `json:"age"`
}

func contactRequest() *TextRequest {
	return &TextRequest{Input: "Ada, 36", OutputSchema: &OutputSchema{
		Name: "contact", Description: "One person",
		Schema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"age":{"type":"integer"}},"required":["name","age"],"additionalProperties":false}`),
	}}
}

func openAITextBody(status, content string) string {
	return `{"id":"resp_1","model":"gpt-5","status":"` + status + `","incomplete_details":{"reason":"max_output_tokens"},` +
		`"output":[{"type":"message","content":[` + content + `]}],"usage":{"input_tokens":3,"output_tokens":4,"total_tokens":7}}`
}

func TestGenerateStructuredUsesEachProvidersMechanism(t *testing.T) {
	var sent map[string]any
	openAI := toolManager(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = w.Write([]byte(openAITextBody("completed", `{"type":"output_text","text":"{\"name\":\"Ada\",\"age\":36}"}`)))
	})
	got, resp, err := GenerateStructured[contact](context.Background(), openAI, contactRequest())
	if err != nil || got != (contact{"Ada", 36}) || resp.Usage == nil || resp.Usage.TotalTokens != 7 {
		t.Fatalf("OpenAI = %+v, %+v, %v", got, resp, err)
	}
	const schema = `{"additionalProperties":false,"properties":{"age":{"type":"integer"},"name":{"type":"string"}},"required":["name","age"],"type":"object"}`
	if format := asJSON(t, sent["text"]); format != `{"format":{"description":"One person","name":"contact","schema":`+schema+`,"strict":true,"type":"json_schema"}}` {
		t.Fatalf("OpenAI text config = %s", format)
	}

	anthropic, requests := messagesServer(t, anthropicMessageBody("end_turn", `[{"type":"text","text":"Here it is."},{"type":"text","text":"{\"name\":\"Ada\",\"age\":36}"}]`))
	req := contactRequest()
	req.ReasoningEffort = "high"
	got, _, err = GenerateStructured[contact](context.Background(), anthropic, req)
	if err != nil || got != (contact{"Ada", 36}) {
		t.Fatalf("Anthropic = %+v, %v", got, err)
	}
	if config := asJSON(t, (*requests)[0]["output_config"]); config != `{"effort":"high","format":{"schema":`+schema+`,"type":"json_schema"}}` {
		t.Fatalf("Anthropic output config = %s", config)
	}
}

func TestGenerateStructuredReportsWhyThereIsNoValue(t *testing.T) {
	const secret = "generated-private-text"
	tests := []struct {
		name, status, content string
		want                  error
	}{
		{"refusal", "completed", `{"type":"refusal","refusal":"` + secret + `"}`, ErrRefused},
		{"truncated", "incomplete", `{"type":"output_text","text":"{\"name\":\"` + secret + `"}`, ErrOutputTruncated},
		{"truncated before any text", "incomplete", ``, ErrOutputTruncated},
		{"not JSON", "completed", `{"type":"output_text","text":"` + secret + `"}`, ErrOutputMismatch},
		{"two values", "completed", `{"type":"output_text","text":"{\"name\":\"a\",\"age\":1}{}"}`, ErrOutputMismatch},
		{"breaks the schema", "completed", `{"type":"output_text","text":"{\"name\":\"a\",\"` + secret + `\":1,\"age\":1}"}`, ErrOutputMismatch},
		{"provider failure", "failed", ``, ErrProviderRequestFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager := toolManager(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(openAITextBody(tt.status, tt.content)))
			})
			got, _, err := GenerateStructured[contact](context.Background(), manager, contactRequest())
			if !errors.Is(err, tt.want) || got != (contact{}) {
				t.Fatalf("GenerateStructured() = %+v, %v, want %v", got, err, tt.want)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error exposes generated text: %v", err)
			}
		})
	}
}

func TestGenerateStructuredRejectsATypeTheSchemaDoesNotFit(t *testing.T) {
	manager := toolManager(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(openAITextBody("completed", `{"type":"output_text","text":"{\"name\":\"Ada\",\"age\":36}"}`)))
	})
	type nameOnly struct {
		Name string `json:"name"`
	}
	if _, resp, err := GenerateStructured[nameOnly](context.Background(), manager, contactRequest()); !errors.Is(err, ErrOutputMismatch) || resp == nil {
		t.Fatalf("missing field: %+v, %v, want ErrOutputMismatch with the response", resp, err)
	}
	if _, _, err := GenerateStructured[[]string](context.Background(), manager, contactRequest()); !errors.Is(err, ErrOutputMismatch) {
		t.Fatalf("wrong type: %v, want ErrOutputMismatch", err)
	}
}

func TestOutputSchemaIsValidatedBeforeTheProviderIsCalled(t *testing.T) {
	manager := toolManager(t, func(http.ResponseWriter, *http.Request) { t.Error("provider was called") })
	for name, schema := range map[string]*OutputSchema{
		"absent":              nil,
		"no name":             {Schema: json.RawMessage(`{}`)},
		"bad name":            {Name: "a b", Schema: json.RawMessage(`{}`)},
		"not an object":       {Name: "a", Schema: json.RawMessage(`[]`)},
		"unsupported keyword": {Name: "a", Schema: json.RawMessage(`{"nullable":true}`)},
	} {
		if _, _, err := GenerateStructured[contact](context.Background(), manager, &TextRequest{Input: "x", OutputSchema: schema}); !errors.Is(err, ErrInvalidOutputSchema) {
			t.Fatalf("%s: error = %v, want ErrInvalidOutputSchema", name, err)
		}
	}
	big := contactRequest()
	big.OutputSchema.Description = strings.Repeat("x", DefaultMaxInputBytes)
	if _, err := manager.GenerateText(context.Background(), big); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("error = %v, want ErrInputTooLarge", err)
	}
	for _, tokens := range []int{-1, MaxOutputTokensLimit + 1} {
		if _, err := manager.GenerateText(context.Background(), &TextRequest{Input: "x", MaxOutputTokens: tokens}); !errors.Is(err, ErrInvalidMaxOutputTokens) {
			t.Fatalf("error = %v, want ErrInvalidMaxOutputTokens", err)
		}
	}
}

func TestOpenAIReportsRefusalAndFinishReason(t *testing.T) {
	server := streamServer(t, false, nil,
		`data: {"type":"response.refusal.delta","delta":"I cannot"}`,
		`data: {"type":"response.completed","response":{"id":"r","model":"gpt-5"}}`)
	chunks := collect(openStream(t, context.Background(), server))
	if len(chunks) != 1 || chunks[0].Completion == nil || chunks[0].Completion.FinishReason != FinishReasonRefusal {
		t.Fatalf("chunks = %+v, want a refusal completion and no refusal text", chunks)
	}

	manager := toolManager(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(openAITextBody("incomplete", `{"type":"output_text","text":"partial"}`)))
	})
	resp, err := manager.GenerateText(context.Background(), &TextRequest{Input: "x"})
	if err != nil || resp.Text != "partial" || resp.FinishReason != FinishReasonMaxOutputTokens {
		t.Fatalf("GenerateText() = %+v, %v", resp, err)
	}
	refusing := toolManager(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(openAITextBody("completed", `{"type":"refusal","refusal":"no"}`)))
	})
	if _, err = refusing.GenerateWithTools(context.Background(), &ToolRequest{Input: "x", Tools: []Tool{weatherTool}}); !errors.Is(err, ErrRefused) {
		t.Fatalf("GenerateWithTools() error = %v, want ErrRefused", err)
	}
}
