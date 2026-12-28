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

func embeddingManager(t *testing.T, handler http.HandlerFunc) *Manager {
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

func writeEmbeddings(t *testing.T, w http.ResponseWriter, data []map[string]any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"model":  "text-embedding-3-small",
		"data":   data,
		"usage":  map[string]any{"prompt_tokens": 7, "total_tokens": 7},
	}); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

func TestManagerEmbedReturnsVectorsInInputOrder(t *testing.T) {
	manager := embeddingManager(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/embeddings" {
			t.Errorf("path = %s, want /embeddings", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authorization = %s, want Bearer test-key", got)
		}
		var body struct {
			Model          string   `json:"model"`
			Input          []string `json:"input"`
			Dimensions     int      `json:"dimensions"`
			EncodingFormat string   `json:"encoding_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if body.Model != "text-embedding-3-small" || body.Dimensions != 2 || body.EncodingFormat != "float" {
			t.Errorf("request = %+v", body)
		}
		if len(body.Input) != 2 || body.Input[0] != " first " || body.Input[1] != "second" {
			t.Errorf("input = %q; inputs must be sent unchanged and in order", body.Input)
		}
		// Out of order on purpose: the adapter must place each vector by its index.
		writeEmbeddings(t, w, []map[string]any{
			{"index": 1, "embedding": []float32{0.3, 0.4}},
			{"index": 0, "embedding": []float32{0.1, 0.2}},
		})
	})

	resp, err := manager.Embed(context.Background(), &EmbeddingRequest{
		Model:      " text-embedding-3-small ",
		Inputs:     []string{" first ", "second"},
		Dimensions: 2,
	})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if resp.Provider != ProviderOpenAI || resp.Model != "text-embedding-3-small" || resp.InputTokens != 7 {
		t.Fatalf("response metadata = %+v", resp)
	}
	if len(resp.Vectors) != 2 || resp.Vectors[0][0] != 0.1 || resp.Vectors[1][0] != 0.3 {
		t.Fatalf("vectors = %v, want input order", resp.Vectors)
	}
}

func TestManagerEmbedRejectsMisalignedProviderResponses(t *testing.T) {
	cases := map[string][]map[string]any{
		"fewer vectors than inputs": {{"index": 0, "embedding": []float32{0.1, 0.2}}},
		"repeated index": {
			{"index": 0, "embedding": []float32{0.1, 0.2}},
			{"index": 0, "embedding": []float32{0.3, 0.4}},
		},
		"index out of range": {
			{"index": 0, "embedding": []float32{0.1, 0.2}},
			{"index": 5, "embedding": []float32{0.3, 0.4}},
		},
		"empty vector": {
			{"index": 0, "embedding": []float32{0.1, 0.2}},
			{"index": 1, "embedding": []float32{}},
		},
		"ragged sizes": {
			{"index": 0, "embedding": []float32{0.1, 0.2}},
			{"index": 1, "embedding": []float32{0.3}},
		},
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			manager := embeddingManager(t, func(w http.ResponseWriter, _ *http.Request) {
				writeEmbeddings(t, w, data)
			})
			_, err := manager.Embed(context.Background(), &EmbeddingRequest{
				Model:  "text-embedding-3-small",
				Inputs: []string{"a", "b"},
			})
			if !errors.Is(err, ErrInvalidProviderResponse) {
				t.Fatalf("err = %v, want ErrInvalidProviderResponse", err)
			}
		})
	}
}

func TestManagerEmbedRejectsAVectorSizeOtherThanRequested(t *testing.T) {
	manager := embeddingManager(t, func(w http.ResponseWriter, _ *http.Request) {
		writeEmbeddings(t, w, []map[string]any{{"index": 0, "embedding": []float32{0.1, 0.2, 0.3}}})
	})
	_, err := manager.Embed(context.Background(), &EmbeddingRequest{
		Model: "text-embedding-3-small", Inputs: []string{"a"}, Dimensions: 2,
	})
	if !errors.Is(err, ErrInvalidProviderResponse) {
		t.Fatalf("err = %v, want ErrInvalidProviderResponse", err)
	}
}

func TestManagerEmbedValidatesBeforeCallingTheProvider(t *testing.T) {
	manager := embeddingManager(t, func(http.ResponseWriter, *http.Request) {
		t.Error("the provider must not be called for an invalid request")
	})
	tooMany := make([]string, MaxEmbeddingInputs+1)
	for i := range tooMany {
		tooMany[i] = "x"
	}
	cases := map[string]struct {
		req  *EmbeddingRequest
		want error
	}{
		"nil request":      {nil, ErrInputRequired},
		"no inputs":        {&EmbeddingRequest{Model: "m"}, ErrInputRequired},
		"blank input":      {&EmbeddingRequest{Model: "m", Inputs: []string{"a", "  "}}, ErrInputRequired},
		"invalid utf-8":    {&EmbeddingRequest{Model: "m", Inputs: []string{"\xff"}}, ErrInvalidInput},
		"too many inputs":  {&EmbeddingRequest{Model: "m", Inputs: tooMany}, ErrTooManyInputs},
		"missing model":    {&EmbeddingRequest{Inputs: []string{"a"}}, ErrModelRequired},
		"invalid model":    {&EmbeddingRequest{Model: "bad model", Inputs: []string{"a"}}, ErrInvalidModel},
		"negative size":    {&EmbeddingRequest{Model: "m", Inputs: []string{"a"}, Dimensions: -1}, ErrInvalidDimensions},
		"implausible size": {&EmbeddingRequest{Model: "m", Inputs: []string{"a"}, Dimensions: maxEmbeddingDimensions + 1}, ErrInvalidDimensions},
		"total too large": {&EmbeddingRequest{Model: "m", Inputs: []string{
			strings.Repeat("a", DefaultMaxInputBytes/2+1), strings.Repeat("b", DefaultMaxInputBytes/2+1),
		}}, ErrInputTooLarge},
		"unknown provider": {&EmbeddingRequest{Provider: "other", Model: "m", Inputs: []string{"a"}}, ErrProviderNotConfigured},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := manager.Embed(context.Background(), tc.req); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
	//nolint:staticcheck // The nil-context result is part of the capability contract.
	if _, err := manager.Embed(nil, &EmbeddingRequest{Model: "m", Inputs: []string{"a"}}); !errors.Is(err, ErrContextRequired) {
		t.Fatalf("nil context: err = %v, want ErrContextRequired", err)
	}
}

func TestManagerEmbedHidesTheProviderErrorBody(t *testing.T) {
	const secret = "sk-live-leaked-key"
	manager := embeddingManager(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key ` + secret + `"}}`))
	})
	_, err := manager.Embed(context.Background(), &EmbeddingRequest{Model: "m", Inputs: []string{"a"}})
	var providerErr *ProviderError
	if !errors.As(err, &providerErr) || providerErr.StatusCode != http.StatusTooManyRequests || !providerErr.Retryable {
		t.Fatalf("err = %v, want a retryable 429 ProviderError", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaks the provider body: %v", err)
	}
}

func TestManagerEmbedReportsDisabledAndUnsupported(t *testing.T) {
	disabled := NewManager(Config{Enabled: false})
	if _, err := disabled.Embed(context.Background(), &EmbeddingRequest{Model: "m", Inputs: []string{"a"}}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled: err = %v, want ErrDisabled", err)
	}

	textOnly := &Manager{
		enabled:         true,
		defaultProvider: "text-only",
		limits:          normalizeRequestLimits(RequestLimits{}),
		providers:       map[string]Provider{"text-only": textOnlyProvider{}},
	}
	if _, err := textOnly.Embed(context.Background(), &EmbeddingRequest{Model: "m", Inputs: []string{"a"}}); !errors.Is(err, ErrEmbeddingUnsupported) {
		t.Fatalf("text-only provider: err = %v, want ErrEmbeddingUnsupported", err)
	}
}

type textOnlyProvider struct{}

func (textOnlyProvider) Name() string { return "text-only" }

func (textOnlyProvider) GenerateText(context.Context, *TextRequest) (*TextResponse, error) {
	return &TextResponse{Text: "ok"}, nil
}
