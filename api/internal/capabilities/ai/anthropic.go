package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	defaultAnthropicBaseURL = "https://api.anthropic.com"
	anthropicVersion        = "2026-10-21"

	// DefaultAnthropicMaxOutputTokens is sent when a request sets no MaxOutputTokens, because the
	// Messages API requires a limit. Reasoning counts against it.
	DefaultAnthropicMaxOutputTokens = 16_000
)

// AnthropicProvider implements text generation and tool calling with the Anthropic Messages API.
//
// Implements [Provider] (one-shot), [StreamingProvider] (SSE), and [ToolProvider]. Anthropic has no
// embeddings endpoint, so [Manager.Embed] reports [ErrEmbeddingUnsupported] for it.
type AnthropicProvider struct {
	providerClient
	apiKey   string
	endpoint string
}

// NewAnthropicProvider creates an Anthropic-backed provider. The base URL is the API origin
// without a version segment, as in Anthropic's own SDKs.
func NewAnthropicProvider(cfg ProviderConfig, timeout time.Duration, limits RequestLimits) *AnthropicProvider {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = defaultAnthropicBaseURL
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	return &AnthropicProvider{
		providerClient: newProviderClient(ProviderAnthropic, timeout, limits, func(header http.Header) {
			header.Set("X-Api-Key", apiKey)
			header.Set("Anthropic-Version", anthropicVersion)
		}),
		apiKey:   apiKey,
		endpoint: providerEndpoint(baseURL, "/v1/messages"),
	}
}

// Name returns the provider name.
func (p *AnthropicProvider) Name() string {
	return ProviderAnthropic
}

// GenerateText calls the Messages API and aggregates text blocks.
func (p *AnthropicProvider) GenerateText(ctx context.Context, req *TextRequest) (*TextResponse, error) {
	payload, normalized, err := p.textPayload(ctx, req, false)
	if err != nil {
		return nil, err
	}
	decoded, usage, err := p.send(ctx, payload)
	if err != nil {
		return nil, err
	}
	finishReason, err := anthropicFinishReason(decoded.StopReason)
	if err != nil {
		return nil, err
	}
	texts := make([]string, 0, len(decoded.Content))
	for _, raw := range decoded.Content {
		var block anthropicBlock
		if err = json.Unmarshal(raw, &block); err != nil {
			return nil, fmt.Errorf("%w: decode content block: %v", ErrInvalidProviderResponse, err)
		}
		if block.Type == "text" {
			texts = append(texts, block.Text)
		}
	}
	return finishTextResponse(&TextResponse{
		ProviderResponseID: decoded.ID,
		Provider:           ProviderAnthropic,
		Model:              decoded.Model,
		FinishReason:       finishReason,
		Usage:              usage,
	}, texts, normalized.OutputSchema != nil)
}

// GenerateTextStream calls the Messages API with stream=true.
//
// `message_start` carries the ID, model, and input usage; `content_block_delta` events with a
// `text_delta` are forwarded; `message_delta` carries the stop reason and cumulative usage; and
// `message_stop` ends the stream with the completion chunk. An `error` event, or a body that ends
// before `message_stop`, ends it with an error chunk. Other events are ignored, because the API
// may add new ones.
func (p *AnthropicProvider) GenerateTextStream(ctx context.Context, req *TextRequest) (<-chan StreamChunk, error) {
	payload, _, err := p.textPayload(ctx, req, true)
	if err != nil {
		return nil, err
	}
	return p.openStream(ctx, p.endpoint, payload, newAnthropicStreamDecoder())
}

// GenerateWithTools runs one tool-conversation turn on the Messages API. The conversation state is
// the message list, with the model's content blocks kept exactly as returned: reasoning blocks are
// signed and must be replayed unchanged.
func (p *AnthropicProvider) GenerateWithTools(ctx context.Context, req *ToolRequest) (*ToolResponse, error) {
	if err := p.ready(ctx); err != nil {
		return nil, err
	}
	normalized, err := normalizeToolRequest(req, p.limits.MaxInputBytes)
	if err != nil {
		return nil, err
	}
	messages, err := anthropicConversation(normalized)
	if err != nil {
		return nil, err
	}
	body := newAnthropicRequest(normalized.Model, normalized.Instructions, normalized.ReasoningEffort, normalized.MaxOutputTokens)
	body.Messages = messages
	declared := make(map[string]struct{}, len(normalized.Tools))
	for _, tool := range normalized.Tools {
		declared[tool.Name] = struct{}{}
		body.Tools = append(body.Tools, anthropicTool{Name: tool.Name, Description: tool.Description, InputSchema: tool.Parameters})
	}
	if normalized.Cache != nil {
		body.markStablePrefix()
		// The API moves this marker to the end of the conversation, which the next turn sends again.
		body.CacheControl = ephemeralCache
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("%w: encode request: %v", ErrProviderRequestFailed, err)
	}
	decoded, usage, err := p.send(ctx, payload)
	if err != nil {
		return nil, err
	}

	text, calls, err := decoded.toolTurn(declared)
	if err != nil {
		return nil, err
	}
	content, err := json.Marshal(decoded.Content)
	if err != nil {
		return nil, fmt.Errorf("%w: encode state: %v", ErrInvalidProviderResponse, err)
	}
	state, err := json.Marshal(append(messages, anthropicMessage{Role: "assistant", Content: content}))
	if err != nil {
		return nil, fmt.Errorf("%w: encode state: %v", ErrInvalidProviderResponse, err)
	}
	return &ToolResponse{
		ProviderResponseID: decoded.ID,
		Provider:           ProviderAnthropic,
		Model:              decoded.Model,
		Text:               text,
		Calls:              calls,
		State:              state,
		Usage:              usage,
	}, nil
}

func (p *AnthropicProvider) ready(ctx context.Context) error {
	if ctx == nil {
		return ErrContextRequired
	}
	if p == nil || p.apiKey == "" || p.endpoint == "" || p.client == nil {
		return ErrProviderNotConfigured
	}
	return nil
}

func (p *AnthropicProvider) textPayload(ctx context.Context, req *TextRequest, stream bool) ([]byte, *TextRequest, error) {
	if err := p.ready(ctx); err != nil {
		return nil, nil, err
	}
	normalized, err := prepareTextRequest(req, p.limits.MaxInputBytes)
	if err != nil {
		return nil, nil, err
	}
	var content any = normalized.Input
	if stable := normalized.Cache.context(); stable != "" {
		content = []anthropicTextBlock{{Type: "text", Text: stable, CacheControl: ephemeralCache}, {Type: "text", Text: normalized.Input}}
	}
	input, err := json.Marshal(content)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: encode input: %v", ErrProviderRequestFailed, err)
	}
	body := newAnthropicRequest(normalized.Model, normalized.Instructions, normalized.ReasoningEffort, normalized.MaxOutputTokens)
	body.Messages = []anthropicMessage{{Role: "user", Content: input}}
	body.Stream = stream
	if normalized.Cache != nil {
		body.markStablePrefix()
	}
	if schema := normalized.OutputSchema; schema != nil {
		if body.OutputConfig == nil {
			body.OutputConfig = &anthropicOutputConfig{}
		}
		body.OutputConfig.Format = &anthropicOutputFormat{Type: "json_schema", Schema: schema.Schema}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: encode request: %v", ErrProviderRequestFailed, err)
	}
	return payload, normalized, nil
}

func (p *AnthropicProvider) send(ctx context.Context, payload []byte) (*anthropicResponse, *TokenUsage, error) {
	respBody, err := p.postJSON(ctx, p.endpoint, payload)
	if err != nil {
		return nil, nil, err
	}
	var decoded anthropicResponse
	if err = json.Unmarshal(respBody, &decoded); err != nil {
		return nil, nil, fmt.Errorf("%w: decode JSON: %v", ErrInvalidProviderResponse, err)
	}
	usage, ok := decoded.Usage.neutral()
	if !ok {
		return nil, nil, fmt.Errorf("%w: negative token count", ErrInvalidProviderResponse)
	}
	return &decoded, usage, nil
}

// anthropicFinishReason maps a stop reason to the capability's finish reasons. A reason this
// adapter does not know is passed through and so reads as an early end.
func anthropicFinishReason(stopReason string) (string, error) {
	switch stopReason {
	case "end_turn", "stop_sequence":
		return FinishReasonCompleted, nil
	case "max_tokens":
		return FinishReasonMaxOutputTokens, nil
	case "refusal":
		return FinishReasonRefusal, nil
	case "schema_enforcement_failed":
		// The provider could not produce output that fits the schema; what it returned is unusable.
		return "", ErrOutputMismatch
	}
	if !validOpaqueName(stopReason, maxReasoningValueBytes) {
		return "", fmt.Errorf("%w: missing stop reason", ErrInvalidProviderResponse)
	}
	return stopReason, nil
}

func newAnthropicStreamDecoder() streamDecoder {
	var completion StreamCompletion
	var usage *anthropicUsage
	stopReason := ""
	started := false
	return func(data []byte) (StreamChunk, bool) {
		var ev anthropicStreamEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			return streamFailure(ErrInvalidProviderResponse), true
		}
		switch ev.Type {
		case "message_start":
			if ev.Message == nil {
				return streamFailure(ErrInvalidProviderResponse), true
			}
			started = true
			completion.ProviderResponseID = ev.Message.ID
			completion.Provider = ProviderAnthropic
			completion.Model = ev.Message.Model
			usage = usage.merge(ev.Message.Usage)
		case "content_block_delta":
			if ev.Delta.Type == "text_delta" && ev.Delta.Text != "" {
				return StreamChunk{Delta: ev.Delta.Text}, true
			}
		case "message_delta":
			if ev.Delta.StopReason != "" {
				stopReason = ev.Delta.StopReason
			}
			usage = usage.merge(ev.Usage)
		case "message_stop":
			finishReason, err := anthropicFinishReason(stopReason)
			if err != nil {
				return streamFailure(err), true
			}
			counts, ok := usage.neutral()
			if !started || !ok {
				return streamFailure(ErrInvalidProviderResponse), true
			}
			completion.FinishReason = finishReason
			completion.Usage = counts
			return StreamChunk{Kind: StreamEventCompleted, Completion: &completion}, true
		case "error":
			return streamFailure(&ProviderError{Provider: ProviderAnthropic, Retryable: ev.retryable()}), true
		}
		return StreamChunk{}, false
	}
}

// anthropicConversation rebuilds the message list for this turn: the messages in State, then one
// user message holding every tool result followed by any new input. Results must answer exactly
// the calls in the last assistant message, so a caller cannot skip, repeat, or invent a call.
func anthropicConversation(req *ToolRequest) ([]anthropicMessage, error) {
	var messages []anthropicMessage
	pending := make(map[string]struct{})
	if len(req.State) > 0 {
		if err := json.Unmarshal(req.State, &messages); err != nil || len(messages) == 0 {
			return nil, ErrInvalidToolState
		}
		for _, message := range messages {
			if (message.Role != "user" && message.Role != "assistant") || len(message.Content) == 0 {
				return nil, ErrInvalidToolState
			}
		}
		last := messages[len(messages)-1]
		var blocks []anthropicBlock
		if last.Role != "assistant" || json.Unmarshal(last.Content, &blocks) != nil {
			return nil, ErrInvalidToolState
		}
		for _, block := range blocks {
			if block.Type == "tool_use" {
				pending[block.ID] = struct{}{}
			}
		}
	}
	if len(req.Results) != len(pending) {
		return nil, ErrToolResultsMismatch
	}

	content := make([]any, 0, len(req.Results)+2)
	for _, result := range req.Results {
		if _, ok := pending[result.CallID]; !ok {
			return nil, ErrToolResultsMismatch
		}
		delete(pending, result.CallID)
		content = append(content, anthropicToolResult{
			Type: "tool_result", ToolUseID: result.CallID, Content: result.Output, IsError: result.IsError,
		})
	}
	if stable := req.Cache.context(); stable != "" {
		content = append(content, anthropicTextBlock{Type: "text", Text: stable, CacheControl: ephemeralCache})
	}
	if req.Input != "" {
		content = append(content, anthropicTextBlock{Type: "text", Text: req.Input})
	}
	if len(content) == 0 {
		// The API rejects a conversation that ends with the model's own message.
		return nil, ErrInputRequired
	}
	encoded, err := json.Marshal(content)
	if err != nil {
		return nil, fmt.Errorf("%w: encode message: %v", ErrProviderRequestFailed, err)
	}
	return append(messages, anthropicMessage{Role: "user", Content: encoded}), nil
}

type anthropicRequest struct {
	Model        string                 `json:"model"`
	MaxTokens    int                    `json:"max_tokens"`
	System       any                    `json:"system,omitempty"` // text, or text blocks to carry a cache marker
	Messages     []anthropicMessage     `json:"messages"`
	Tools        []anthropicTool        `json:"tools,omitempty"`
	OutputConfig *anthropicOutputConfig `json:"output_config,omitempty"`
	Stream       bool                   `json:"stream,omitempty"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

// anthropicCacheControl marks the end of a prefix to cache. A request may hold four; this adapter
// uses at most three. Without a ttl the entry lives for five minutes, renewed by each read.
type anthropicCacheControl struct {
	Type string `json:"type"`
}

var ephemeralCache = &anthropicCacheControl{Type: "ephemeral"}

// markStablePrefix marks the end of the instructions, which the API renders after the tools, so one
// marker covers both. Without instructions the last tool carries it.
func (r *anthropicRequest) markStablePrefix() {
	if instructions, ok := r.System.(string); ok {
		r.System = []anthropicTextBlock{{Type: "text", Text: instructions, CacheControl: ephemeralCache}}
	} else if last := len(r.Tools) - 1; last >= 0 {
		r.Tools[last].CacheControl = ephemeralCache
	}
}

func newAnthropicRequest(model, instructions, effort string, maxOutputTokens int) anthropicRequest {
	body := anthropicRequest{Model: model, MaxTokens: maxOutputTokens}
	if instructions != "" {
		body.System = instructions
	}
	if body.MaxTokens == 0 {
		body.MaxTokens = DefaultAnthropicMaxOutputTokens
	}
	if effort != "" {
		body.OutputConfig = &anthropicOutputConfig{Effort: effort}
	}
	return body
}

type anthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicTool struct {
	Name         string                 `json:"name"`
	Description  string                 `json:"description,omitempty"`
	InputSchema  json.RawMessage        `json:"input_schema"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicOutputConfig struct {
	Effort string                 `json:"effort,omitempty"`
	Format *anthropicOutputFormat `json:"format,omitempty"`
}

type anthropicOutputFormat struct {
	Type   string          `json:"type"`
	Schema json.RawMessage `json:"schema"`
}

type anthropicTextBlock struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicToolResult struct {
	Type      string `json:"type"`
	ToolUseID string `json:"tool_use_id"`
	Content   string `json:"content,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
}

type anthropicResponse struct {
	ID         string            `json:"id"`
	Model      string            `json:"model"`
	StopReason string            `json:"stop_reason"`
	Usage      *anthropicUsage   `json:"usage"`
	Content    []json.RawMessage `json:"content"`
}

// anthropicBlock reads the fields of one content block this adapter interprets. The block itself is
// kept as raw JSON for the conversation state.
type anthropicBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// toolTurn collects the answer text and the requested calls. Calls count only when the provider
// says it stopped for them; any other ending can leave a call half written.
func (r *anthropicResponse) toolTurn(declared map[string]struct{}) (string, []ToolCall, error) {
	wantsTools := r.StopReason == "tool_use"
	if !wantsTools {
		reason, err := anthropicFinishReason(r.StopReason)
		switch {
		case err != nil:
			return "", nil, err
		case reason == FinishReasonRefusal:
			return "", nil, ErrRefused
		case reason == FinishReasonMaxOutputTokens:
			return "", nil, fmt.Errorf("%w: %w", ErrInvalidProviderResponse, ErrOutputTruncated)
		case reason != FinishReasonCompleted:
			return "", nil, fmt.Errorf("%w: stop reason %q", ErrInvalidProviderResponse, reason)
		}
	}

	var texts []string
	var calls []ToolCall
	seen := make(map[string]struct{})
	for _, raw := range r.Content {
		var block anthropicBlock
		if err := json.Unmarshal(raw, &block); err != nil {
			return "", nil, fmt.Errorf("%w: decode content block: %v", ErrInvalidProviderResponse, err)
		}
		switch block.Type {
		case "text":
			if text := strings.TrimSpace(block.Text); text != "" {
				texts = append(texts, text)
			}
		case "tool_use":
			if len(calls) == MaxToolCalls {
				return "", nil, fmt.Errorf("%w: more than %d tool calls", ErrInvalidProviderResponse, MaxToolCalls)
			}
			if _, ok := declared[block.Name]; !ok {
				return "", nil, fmt.Errorf("%w: call to a tool that was not offered", ErrInvalidProviderResponse)
			}
			if _, duplicate := seen[block.ID]; block.ID == "" || duplicate {
				return "", nil, fmt.Errorf("%w: tool call ID is missing or repeated", ErrInvalidProviderResponse)
			}
			seen[block.ID] = struct{}{}
			if !isJSONObject(block.Input) {
				return "", nil, fmt.Errorf("%w: tool call arguments are not a JSON object", ErrInvalidProviderResponse)
			}
			calls = append(calls, ToolCall{ID: block.ID, Name: block.Name, Arguments: block.Input})
		}
	}
	if wantsTools != (len(calls) > 0) {
		return "", nil, fmt.Errorf("%w: tool calls do not match the stop reason", ErrInvalidProviderResponse)
	}
	if len(texts) == 0 && len(calls) == 0 {
		return "", nil, ErrEmptyResponseText
	}
	return strings.Join(texts, "\n"), calls, nil
}

// anthropicUsage holds token counts. The API reports input read from or written to its prompt cache
// apart from input_tokens; the neutral input count is their sum.
type anthropicUsage struct {
	InputTokens         *int64 `json:"input_tokens"`
	CacheCreationTokens *int64 `json:"cache_creation_input_tokens"`
	CacheReadTokens     *int64 `json:"cache_read_input_tokens"`
	OutputTokens        *int64 `json:"output_tokens"`
}

// merge applies a later report over an earlier one. Stream counts are cumulative, so a reported
// field replaces the earlier value and an absent one keeps it.
func (u *anthropicUsage) merge(later *anthropicUsage) *anthropicUsage {
	if later == nil {
		return u
	}
	merged := anthropicUsage{}
	if u != nil {
		merged = *u
	}
	for _, field := range []struct{ into, from **int64 }{
		{&merged.InputTokens, &later.InputTokens},
		{&merged.CacheCreationTokens, &later.CacheCreationTokens},
		{&merged.CacheReadTokens, &later.CacheReadTokens},
		{&merged.OutputTokens, &later.OutputTokens},
	} {
		if *field.from != nil {
			*field.into = *field.from
		}
	}
	return &merged
}

func (u *anthropicUsage) neutral() (*TokenUsage, bool) {
	if u == nil {
		return nil, true
	}
	usage := &TokenUsage{}
	for _, count := range []*int64{u.InputTokens, u.CacheCreationTokens, u.CacheReadTokens} {
		if count == nil {
			continue
		}
		if *count < 0 {
			return nil, false
		}
		usage.InputTokens += *count
	}
	if u.CacheReadTokens != nil {
		usage.CachedInputTokens = *u.CacheReadTokens
	}
	if u.CacheCreationTokens != nil {
		usage.CacheWriteTokens = *u.CacheCreationTokens
	}
	if u.OutputTokens != nil {
		if *u.OutputTokens < 0 {
			return nil, false
		}
		usage.OutputTokens = *u.OutputTokens
	}
	usage.TotalTokens = usage.InputTokens + usage.OutputTokens
	return usage, true
}

type anthropicStreamEvent struct {
	Type    string             `json:"type"`
	Message *anthropicResponse `json:"message"`
	Delta   struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		StopReason string `json:"stop_reason"`
	} `json:"delta"`
	Usage *anthropicUsage `json:"usage"`
	Error struct {
		Type string `json:"type"`
	} `json:"error"`
}

// retryable classifies an error event by the provider's error type. The type and message
// themselves are not returned.
func (ev *anthropicStreamEvent) retryable() bool {
	switch ev.Error.Type {
	case "overloaded_error", "rate_limit_error", "api_error", "timeout_error":
		return true
	}
	return false
}
