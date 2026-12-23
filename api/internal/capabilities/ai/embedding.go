package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"
)

// MaxEmbeddingInputs bounds how many texts one embedding request may carry.
const MaxEmbeddingInputs = 2048

// maxEmbeddingDimensions bounds the requested vector size; no shipping model exceeds it.
const maxEmbeddingDimensions = 16_384

var (
	// ErrEmbeddingUnsupported reports a provider that cannot create embeddings.
	ErrEmbeddingUnsupported = errors.New("ai: provider does not support embeddings")
	// ErrTooManyInputs reports an embedding request with more than MaxEmbeddingInputs texts.
	ErrTooManyInputs = errors.New("ai: too many embedding inputs")
	// ErrInvalidDimensions reports a negative or implausibly large requested vector size.
	ErrInvalidDimensions = errors.New("ai: embedding dimensions are invalid")
)

// EmbeddingRequest asks for one vector per input text.
//
// Model is required: an embedding model is a different model from the text model in
// AI_DEFAULT_MODEL, so the capability never guesses one. Dimensions is optional; zero keeps the
// model's native size. Vectors from different models or sizes are not comparable, so a caller that
// stores vectors must store the model and size with them.
type EmbeddingRequest struct {
	Provider   string
	Model      string
	Inputs     []string
	Dimensions int
}

// EmbeddingResponse carries the vectors in the order of the request inputs.
type EmbeddingResponse struct {
	Provider    string
	Model       string
	Vectors     [][]float32
	InputTokens int
}

// EmbeddingProvider is an optional extension implemented by providers that create embeddings.
// Callers use [Manager.Embed] rather than type-asserting providers directly.
type EmbeddingProvider interface {
	Provider
	Embed(ctx context.Context, req *EmbeddingRequest) (*EmbeddingResponse, error)
}

// Embed routes an embedding request to the selected provider. It returns
// [ErrEmbeddingUnsupported] if that provider does not implement [EmbeddingProvider].
func (m *Manager) Embed(ctx context.Context, req *EmbeddingRequest) (*EmbeddingResponse, error) {
	if ctx == nil {
		return nil, ErrContextRequired
	}
	if !m.enabled {
		return nil, ErrDisabled
	}
	if req == nil {
		return nil, ErrInputRequired
	}
	if strings.TrimSpace(req.Provider) != "" && !validOpaqueName(strings.TrimSpace(req.Provider), maxProviderNameBytes) {
		return nil, ErrInvalidProvider
	}
	providerName := normalizeProvider(req.Provider)
	if providerName == "" {
		providerName = m.defaultProvider
	}
	if providerName == "" {
		return nil, ErrProviderRequired
	}
	provider, ok := m.providers[providerName]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrProviderNotConfigured, providerName)
	}
	embedder, ok := provider.(EmbeddingProvider)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrEmbeddingUnsupported, provider.Name())
	}

	normalized, err := normalizeEmbeddingRequest(req, m.limits.MaxInputBytes)
	if err != nil {
		return nil, err
	}
	normalized.Provider = providerName
	return embedder.Embed(ctx, normalized)
}

// normalizeEmbeddingRequest validates req and returns a copy that does not alias the caller's
// slice. Inputs are sent as given: surrounding whitespace can be meaningful to an embedding.
func normalizeEmbeddingRequest(req *EmbeddingRequest, maxInputBytes int) (*EmbeddingRequest, error) {
	if req == nil || len(req.Inputs) == 0 {
		return nil, ErrInputRequired
	}
	if len(req.Inputs) > MaxEmbeddingInputs {
		return nil, ErrTooManyInputs
	}
	if maxInputBytes <= 0 {
		maxInputBytes = DefaultMaxInputBytes
	}
	total := 0
	for _, input := range req.Inputs {
		if strings.TrimSpace(input) == "" {
			return nil, ErrInputRequired
		}
		if len(input) > maxInputBytes-total {
			return nil, ErrInputTooLarge
		}
		total += len(input)
		if !utf8.ValidString(input) {
			return nil, ErrInvalidInput
		}
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return nil, ErrModelRequired
	}
	if !validOpaqueName(model, maxModelNameBytes) {
		return nil, ErrInvalidModel
	}
	if req.Dimensions < 0 || req.Dimensions > maxEmbeddingDimensions {
		return nil, ErrInvalidDimensions
	}
	return &EmbeddingRequest{
		Provider:   req.Provider,
		Model:      model,
		Inputs:     append([]string(nil), req.Inputs...),
		Dimensions: req.Dimensions,
	}, nil
}

type openAIEmbeddingRequest struct {
	Model          string   `json:"model"`
	Input          []string `json:"input"`
	Dimensions     int      `json:"dimensions,omitempty"`
	EncodingFormat string   `json:"encoding_format"`
}

type openAIEmbeddingResponse struct {
	Model string `json:"model"`
	Data  []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Usage struct {
		PromptTokens int `json:"prompt_tokens"`
	} `json:"usage"`
}

// Embed calls the OpenAI embeddings endpoint and returns one vector per input, in input order.
func (p *OpenAIProvider) Embed(ctx context.Context, req *EmbeddingRequest) (*EmbeddingResponse, error) {
	if ctx == nil {
		return nil, ErrContextRequired
	}
	if p == nil || p.apiKey == "" || p.embeddingsEndpoint == "" || p.client == nil {
		return nil, fmt.Errorf("%w: %s", ErrProviderNotConfigured, ProviderOpenAI)
	}
	normalized, err := normalizeEmbeddingRequest(req, p.limits.MaxInputBytes)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(openAIEmbeddingRequest{
		Model:          normalized.Model,
		Input:          normalized.Inputs,
		Dimensions:     normalized.Dimensions,
		EncodingFormat: "float",
	})
	if err != nil {
		return nil, fmt.Errorf("%w: encode request: %v", ErrProviderRequestFailed, err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, p.embeddingsEndpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("%w: build request: %v", ErrProviderRequestFailed, err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	httpResp, err := p.client.Do(httpReq)
	if err != nil {
		if reqCtx.Err() != nil {
			return nil, providerRequestError(reqCtx.Err())
		}
		return nil, providerRequestError(err)
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode < http.StatusOK || httpResp.StatusCode >= http.StatusMultipleChoices {
		drainProviderErrorBody(httpResp.Body)
		return nil, newProviderStatusError(httpResp.StatusCode)
	}
	respBody, err := readProviderBody(httpResp.Body, p.limits.MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	var decoded openAIEmbeddingResponse
	if err = json.Unmarshal(respBody, &decoded); err != nil {
		return nil, fmt.Errorf("%w: decode JSON: %v", ErrInvalidProviderResponse, err)
	}
	vectors, err := orderEmbeddings(&decoded, len(normalized.Inputs), normalized.Dimensions)
	if err != nil {
		return nil, err
	}
	return &EmbeddingResponse{
		Provider:    ProviderOpenAI,
		Model:       decoded.Model,
		Vectors:     vectors,
		InputTokens: decoded.Usage.PromptTokens,
	}, nil
}

// orderEmbeddings places each returned vector at its input index and rejects a response that does
// not cover every input exactly once with non-empty vectors of one size. A caller indexes vectors
// by input position, so a short, duplicated, or ragged response must fail instead of misaligning.
func orderEmbeddings(resp *openAIEmbeddingResponse, inputs, dimensions int) ([][]float32, error) {
	if len(resp.Data) != inputs {
		return nil, fmt.Errorf("%w: got %d embeddings for %d inputs", ErrInvalidProviderResponse, len(resp.Data), inputs)
	}
	vectors := make([][]float32, inputs)
	size := dimensions
	for _, item := range resp.Data {
		if item.Index < 0 || item.Index >= inputs || vectors[item.Index] != nil {
			return nil, fmt.Errorf("%w: embedding index %d is out of range or repeated", ErrInvalidProviderResponse, item.Index)
		}
		if len(item.Embedding) == 0 {
			return nil, fmt.Errorf("%w: embedding %d is empty", ErrInvalidProviderResponse, item.Index)
		}
		if size == 0 {
			size = len(item.Embedding)
		}
		if len(item.Embedding) != size {
			return nil, fmt.Errorf("%w: embedding %d has %d dimensions, want %d", ErrInvalidProviderResponse, item.Index, len(item.Embedding), size)
		}
		vectors[item.Index] = item.Embedding
	}
	return vectors, nil
}
