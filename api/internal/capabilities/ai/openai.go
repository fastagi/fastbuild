package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const defaultOpenAIBaseURL = "https://api.openai.com/v1"

// OpenAIProvider implements text generation with the OpenAI Responses API.
//
// Implements [Provider] (one-shot), [StreamingProvider] (SSE), [EmbeddingProvider], and
// [ToolProvider].
type OpenAIProvider struct {
	providerClient
	apiKey             string
	endpoint           string
	embeddingsEndpoint string
}

// NewOpenAIProvider creates a new OpenAI-backed provider.
func NewOpenAIProvider(cfg ProviderConfig, timeout time.Duration, limits RequestLimits) *OpenAIProvider {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = defaultOpenAIBaseURL
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	return &OpenAIProvider{
		providerClient: newProviderClient(ProviderOpenAI, timeout, limits, func(header http.Header) {
			header.Set("Authorization", "Bearer "+apiKey)
		}),
		apiKey:             apiKey,
		endpoint:           providerEndpoint(baseURL, "/responses"),
		embeddingsEndpoint: providerEndpoint(baseURL, "/embeddings"),
	}
}

// Name returns the provider name.
func (p *OpenAIProvider) Name() string {
	return ProviderOpenAI
}

// GenerateText calls the OpenAI Responses API and aggregates output_text items.
func (p *OpenAIProvider) GenerateText(ctx context.Context, req *TextRequest) (*TextResponse, error) {
	normalized, err := p.prepareRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(p.requestBody(normalized, false))
	if err != nil {
		return nil, fmt.Errorf("%w: encode request: %v", ErrProviderRequestFailed, err)
	}
	respBody, err := p.postJSON(ctx, p.endpoint, payload)
	if err != nil {
		return nil, err
	}

	var decoded openAIResponse
	if len(respBody) > 0 {
		if err = json.Unmarshal(respBody, &decoded); err != nil {
			return nil, fmt.Errorf("%w: decode JSON: %v", ErrInvalidProviderResponse, err)
		}
	}
	usage, ok := decoded.Usage.neutral()
	if !ok {
		return nil, fmt.Errorf("%w: negative token count", ErrInvalidProviderResponse)
	}
	texts, refused := decoded.output()
	finishReason := FinishReasonCompleted
	switch decoded.Status {
	case "", "completed":
	case "incomplete":
		finishReason = decoded.IncompleteDetails.finishReason()
	case "failed", "cancelled": //nolint:misspell // the provider's spelling
		return nil, &ProviderError{Provider: ProviderOpenAI, Retryable: decoded.Error.temporary()}
	default:
		return nil, fmt.Errorf("%w: response is not finished", ErrInvalidProviderResponse)
	}
	if refused {
		finishReason = FinishReasonRefusal
	}
	return finishTextResponse(&TextResponse{
		ProviderResponseID: decoded.ID,
		Provider:           ProviderOpenAI,
		Model:              decoded.Model,
		FinishReason:       finishReason,
		Usage:              usage,
	}, texts, normalized.OutputSchema != nil)
}

// GenerateTextStream calls the OpenAI Responses API with stream=true and
// returns a channel of [StreamChunk]. The channel is closed when the
// stream ends or fails.
//
// SSE wire format: each event is a `data: {...}` line. `response.output_text.delta` events are
// forwarded as delta chunks. `response.completed` and `response.incomplete` end the stream with a
// completion chunk carrying the response ID, finish reason, and token usage. `response.failed`,
// `error`, and a stream that stops before any of those end it with an error chunk. A refusal ends
// it with FinishReasonRefusal; the refusal text itself is not forwarded as an answer.
func (p *OpenAIProvider) GenerateTextStream(ctx context.Context, req *TextRequest) (<-chan StreamChunk, error) {
	normalized, err := p.prepareRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(p.requestBody(normalized, true))
	if err != nil {
		return nil, fmt.Errorf("%w: encode stream request: %v", ErrProviderRequestFailed, err)
	}
	return p.openStream(ctx, p.endpoint, payload, newOpenAIStreamDecoder())
}

func newOpenAIStreamDecoder() streamDecoder {
	refused := false
	return func(data []byte) (StreamChunk, bool) {
		// The Responses API ends with a terminal event, so a bare [DONE] marker means the
		// completion was lost. It is not JSON and fails here like any malformed event.
		var ev openAIStreamEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			return streamFailure(ErrInvalidProviderResponse), true
		}
		switch ev.Type {
		case "response.output_text.delta":
			return StreamChunk{Delta: ev.Delta}, ev.Delta != ""
		case "response.refusal.delta", "response.refusal.done":
			refused = true
		case "response.completed", "response.incomplete":
			completion, ok := ev.completion()
			if !ok {
				return streamFailure(ErrInvalidProviderResponse), true
			}
			if refused {
				completion.FinishReason = FinishReasonRefusal
			}
			return StreamChunk{Kind: StreamEventCompleted, Completion: completion}, true
		case "response.failed", "response.error", "error":
			failure := &openAIError{Code: ev.Code}
			if ev.Response != nil && ev.Response.Error != nil {
				failure = ev.Response.Error
			}
			return streamFailure(&ProviderError{Provider: ProviderOpenAI, Retryable: failure.temporary()}), true
		}
		return StreamChunk{}, false
	}
}

// requestBody assembles the JSON body shared by streaming and non-streaming
// calls. `stream` toggles the SSE behavior on the Responses API.
func (p *OpenAIProvider) requestBody(req *TextRequest, stream bool) openAIRequest {
	body := openAIRequest{
		Model:           req.Model,
		Input:           req.Input,
		Instructions:    req.Instructions,
		MaxOutputTokens: req.MaxOutputTokens,
		Stream:          stream,
	}
	if req.Cache != nil {
		// Newer models render top-level instructions after the input and never cache them.
		body.Instructions = ""
		body.Input = openAICachedInput(req)
		body.PromptCacheKey = req.Cache.Key
	}
	if req.ReasoningEffort != "" {
		body.Reasoning = &openAIReasoning{Effort: req.ReasoningEffort}
	}
	if schema := req.OutputSchema; schema != nil {
		body.Text = &openAITextConfig{Format: openAITextFormat{
			Type: "json_schema", Name: schema.Name, Description: schema.Description, Schema: schema.Schema, Strict: true,
		}}
	}
	return body
}

func (p *OpenAIProvider) prepareRequest(ctx context.Context, req *TextRequest) (*TextRequest, error) {
	if ctx == nil {
		return nil, ErrContextRequired
	}
	if p == nil || p.apiKey == "" || p.endpoint == "" || p.client == nil {
		return nil, ErrProviderNotConfigured
	}
	return prepareTextRequest(req, p.limits.MaxInputBytes)
}

// openAIMessage is an input message with plain text content.
type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// openAICachedInput orders a request from its most to its least stable part, one message each. The
// API caches prefixes by itself and looks for them at the end of earlier messages, so the order is
// enough. Explicit breakpoints are not sent: they are documented only for GPT-5.6 and later, and
// this adapter does not interpret model names. The stable context stays a user message, because it
// must not gain the authority of instructions.
func openAICachedInput(req *TextRequest) []openAIMessage {
	var input []openAIMessage
	if req.Instructions != "" {
		input = append(input, openAIMessage{Role: "developer", Content: req.Instructions})
	}
	if stable := req.Cache.context(); stable != "" {
		input = append(input, openAIMessage{Role: "user", Content: stable})
	}
	return append(input, openAIMessage{Role: "user", Content: req.Input})
}

type openAIRequest struct {
	Model           string            `json:"model"`
	Input           any               `json:"input"` // text, or a list of messages
	Instructions    string            `json:"instructions,omitempty"`
	MaxOutputTokens int               `json:"max_output_tokens,omitempty"`
	Reasoning       *openAIReasoning  `json:"reasoning,omitempty"`
	Text            *openAITextConfig `json:"text,omitempty"`
	Stream          bool              `json:"stream,omitempty"`
	PromptCacheKey  string            `json:"prompt_cache_key,omitempty"`
}

type openAIReasoning struct {
	Effort string `json:"effort"`
}

type openAITextConfig struct {
	Format openAITextFormat `json:"format"`
}

type openAITextFormat struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema"`
	Strict      bool            `json:"strict"`
}

type openAIUsage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
	// InputTokensDetails splits InputTokens; its counts are not additional input.
	InputTokensDetails struct {
		CachedTokens     int64 `json:"cached_tokens"`
		CacheWriteTokens int64 `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
}

// neutral converts the provider's counts. It reports false for negative counts, because a caller
// may attribute usage from them, and returns nil usage when the provider reported none.
func (u *openAIUsage) neutral() (*TokenUsage, bool) {
	if u == nil {
		return nil, true
	}
	cache := u.InputTokensDetails
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.TotalTokens < 0 || cache.CachedTokens < 0 || cache.CacheWriteTokens < 0 {
		return nil, false
	}
	return &TokenUsage{
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, TotalTokens: u.TotalTokens,
		CachedInputTokens: cache.CachedTokens, CacheWriteTokens: cache.CacheWriteTokens,
	}, true
}

// openAIError reads only the code of a failed response. The message is never decoded.
type openAIError struct {
	Code string `json:"code"`
}

func (e *openAIError) temporary() bool {
	if e == nil {
		return false
	}
	switch e.Code {
	case "server_error", "rate_limit_exceeded", "server_is_overloaded", "slow_down":
		return true
	}
	return false
}

type openAIIncompleteDetails struct {
	Reason string `json:"reason"`
}

// finishReason returns why the provider ended a response early. The reason is a provider-owned
// identifier; anything else is not passed through.
func (d *openAIIncompleteDetails) finishReason() string {
	if d != nil && validOpaqueName(d.Reason, maxReasoningValueBytes) {
		return d.Reason
	}
	return FinishReasonIncomplete
}

type openAIResponse struct {
	ID                string                   `json:"id"`
	Model             string                   `json:"model"`
	Status            string                   `json:"status"`
	IncompleteDetails *openAIIncompleteDetails `json:"incomplete_details"`
	Usage             *openAIUsage             `json:"usage"`
	Error             *openAIError             `json:"error"`
	Output            []struct {
		Type    string `json:"type"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
}

// output returns the text parts and whether the model refused.
func (r *openAIResponse) output() (texts []string, refused bool) {
	for _, item := range r.Output {
		for _, content := range item.Content {
			switch content.Type {
			case "output_text":
				texts = append(texts, content.Text)
			case "refusal":
				refused = true
			}
		}
	}
	return texts, refused
}

// openAIStreamEvent is the minimal SSE event shape we care about.
// The Responses API emits a richer schema; we ignore fields we don't use.
type openAIStreamEvent struct {
	Type     string                `json:"type"`
	Delta    string                `json:"delta"`
	Code     string                `json:"code"`
	Response *openAIStreamResponse `json:"response"`
}

// openAIStreamResponse is the part of the response object that terminal events carry.
type openAIStreamResponse struct {
	ID                string                   `json:"id"`
	Model             string                   `json:"model"`
	IncompleteDetails *openAIIncompleteDetails `json:"incomplete_details"`
	Usage             *openAIUsage             `json:"usage"`
	Error             *openAIError             `json:"error"`
}

// completion reads a terminal event. It reports false when the event has no response object or
// its token counts are negative.
func (ev *openAIStreamEvent) completion() (*StreamCompletion, bool) {
	if ev.Response == nil {
		return nil, false
	}
	usage, ok := ev.Response.Usage.neutral()
	if !ok {
		return nil, false
	}
	completion := &StreamCompletion{
		ProviderResponseID: ev.Response.ID,
		Provider:           ProviderOpenAI,
		Model:              ev.Response.Model,
		FinishReason:       FinishReasonCompleted,
		Usage:              usage,
	}
	if ev.Type == "response.incomplete" {
		completion.FinishReason = ev.Response.IncompleteDetails.finishReason()
	}
	return completion, true
}
