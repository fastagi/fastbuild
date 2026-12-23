package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"strings"
	"testing"
)

// realisticEmbeddingBody is a provider response with full-precision floats, the shape that decides
// how many vectors fit under the response size limit.
func realisticEmbeddingBody(inputs, dimensions int) []byte {
	rng := rand.New(rand.NewSource(1))
	type item struct {
		Index     int       `json:"index"`
		Object    string    `json:"object"`
		Embedding []float32 `json:"embedding"`
	}
	data := make([]item, inputs)
	for i := range data {
		vector := make([]float32, dimensions)
		for j := range vector {
			vector[j] = rng.Float32()*2 - 1
		}
		data[i] = item{Index: i, Object: "embedding", Embedding: vector}
	}
	body, _ := json.Marshal(map[string]any{
		"object": "list", "model": "text-embedding-3-small", "data": data,
		"usage": map[string]int{"prompt_tokens": inputs * 8},
	})
	return body
}

func embedBatch(t *testing.T, inputs, dimensions int) (int, error) {
	t.Helper()
	body := realisticEmbeddingBody(inputs, dimensions)
	manager := embeddingManager(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	})
	texts := make([]string, inputs)
	for i := range texts {
		texts[i] = fmt.Sprintf("product description number %d", i)
	}
	_, err := manager.Embed(context.Background(), &EmbeddingRequest{Model: "text-embedding-3-small", Inputs: texts})
	return len(body), err
}

// The largest batch the capability accepts must fit the default response limit at the largest
// vector size in common use. Otherwise the provider bills for a batch that is then thrown away.
func TestScaleLargestEmbeddingBatchFitsTheResponseLimit(t *testing.T) {
	for _, dimensions := range []int{1536, 3072} {
		size, err := embedBatch(t, MaxEmbeddingInputs, dimensions)
		if err != nil {
			t.Fatalf("%d inputs x %d dims (%d KiB): %v", MaxEmbeddingInputs, dimensions, size/1024, err)
		}
		t.Logf("%d inputs x %d dims -> response %d KiB of %d KiB allowed", MaxEmbeddingInputs, dimensions, size/1024, DefaultMaxResponseBytes/1024)
		if perValue := size / (MaxEmbeddingInputs * dimensions); perValue >= embeddingBytesPerValue {
			t.Fatalf("a value takes %d bytes; embeddingBytesPerValue (%d) underestimates the response", perValue, embeddingBytesPerValue)
		}
	}
}

func TestScaleEmbeddingBatchThatCannotFitIsRefusedBeforeBilling(t *testing.T) {
	manager := embeddingManager(t, func(http.ResponseWriter, *http.Request) {
		t.Error("the provider was called for a batch whose response cannot fit")
	})
	texts := make([]string, MaxEmbeddingInputs)
	for i := range texts {
		texts[i] = "text"
	}
	_, err := manager.Embed(context.Background(), &EmbeddingRequest{Model: "m", Inputs: texts, Dimensions: 8192})
	if !errors.Is(err, ErrTooManyInputs) {
		t.Fatalf("err = %v, want ErrTooManyInputs", err)
	}
}

// Runs a long tool conversation with realistic sizes and reports when the state outgrows the input
// limit, and how many bytes the caller has sent in total by then.
func TestScaleToolConversationGrowth(t *testing.T) {
	for _, resultBytes := range []int{4_000, 32_000} {
		turn := 0
		manager := toolManager(t, func(w http.ResponseWriter, _ *http.Request) {
			turn++
			writeToolResponse(t, w, fmt.Sprintf(`[
				{"type":"reasoning","id":"rs_%d","summary":[]},
				{"type":"function_call","id":"fc_%d","call_id":"call_%d","name":"get_weather","arguments":"{\"city\":\"Paris\"}","status":"completed"}]`, turn, turn, turn))
		})
		result := strings.Repeat("x", resultBytes)

		resp, err := manager.GenerateWithTools(context.Background(), &ToolRequest{Input: "Plan my trip.", Tools: []Tool{weatherTool}})
		turns, sent := 1, 0
		for err == nil && turns < 5_000 {
			sent += len(resp.State) + resultBytes
			resp, err = manager.GenerateWithTools(context.Background(), &ToolRequest{
				Tools: []Tool{weatherTool}, State: resp.State,
				Results: []ToolResult{{CallID: resp.Calls[0].ID, Output: result}},
			})
			turns++
		}
		if !errors.Is(err, ErrInputTooLarge) {
			t.Fatalf("result size %d: conversation ended with %v after %d turns, want ErrInputTooLarge", resultBytes, err, turns)
		}
		t.Logf("tool results of %5d bytes: stopped at turn %4d, %d MiB sent to the provider in total", resultBytes, turns, sent>>20)
	}
}

func BenchmarkToolTurnWith200KiBState(b *testing.B) {
	items := make([]json.RawMessage, 0, 400)
	for i := 0; len(items) < 400; i++ {
		items = append(items, json.RawMessage(fmt.Sprintf(`{"type":"function_call_output","call_id":"c%d","output":%q}`, i, strings.Repeat("x", 500))))
	}
	state, _ := json.Marshal(items)
	req := &ToolRequest{Model: "m", Tools: []Tool{weatherTool}, State: state, Input: "next"}
	b.SetBytes(int64(len(state)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		normalized, err := normalizeToolRequest(req, DefaultMaxInputBytes)
		if err != nil {
			b.Fatal(err)
		}
		sent, err := openAIConversationItems(normalized)
		if err != nil {
			b.Fatal(err)
		}
		if _, err = encodeOpenAIState(sent, nil); err != nil {
			b.Fatal(err)
		}
	}
}
