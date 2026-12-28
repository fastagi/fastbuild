// Package ai provides a provider-neutral AI capability surface.
//
// [Provider] is the minimum contract every provider must satisfy (one-shot text generation).
// [StreamingProvider], [EmbeddingProvider], and [ToolProvider] are optional extensions; callers
// ask the [Manager] and get an "unsupported" error when the selected provider lacks one.
// [GenerateStructured] and [Manager.RunTools] are built on those contracts and work with every
// provider.
//
// The built-in providers are OpenAI and Anthropic. Adding another provider requires
// an adapter, typed configuration and validation, and registration in
// [NewManager]; see api/docs/AI.md for the complete boundary.
package ai

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// ProviderOpenAI is the built-in OpenAI Responses-API provider.
	ProviderOpenAI = "openai"
	// ProviderAnthropic is the built-in Anthropic Messages-API provider.
	ProviderAnthropic = "anthropic"

	// DefaultRequestTimeout bounds both one-shot calls and complete streaming sessions.
	DefaultRequestTimeout = 120 * time.Second
	// DefaultMaxInputBytes bounds input plus instructions before provider serialization.
	DefaultMaxInputBytes = 1024 * 1024
	// DefaultMaxResponseBytes bounds a decompressed one-shot provider response.
	DefaultMaxResponseBytes int64 = 4 * 1024 * 1024
	// DefaultMaxStreamEventBytes bounds one SSE line from a streaming provider.
	DefaultMaxStreamEventBytes = 1024 * 1024

	// MaxOutputTokensLimit is the largest MaxOutputTokens a request may ask for.
	MaxOutputTokensLimit = 1_000_000

	minRequestLimitBytes     = 1024
	maxRequestTimeout        = 15 * time.Minute
	maxInputLimitBytes       = 16 * 1024 * 1024
	maxResponseLimitBytes    = 32 * 1024 * 1024
	maxStreamEventLimitBytes = 4 * 1024 * 1024
	maxProviderNameBytes     = 64
	maxModelNameBytes        = 256
	maxReasoningValueBytes   = 64
)

var (
	ErrDisabled                 = errors.New("ai: capability is disabled")
	ErrContextRequired          = errors.New("ai: context is required")
	ErrInputRequired            = errors.New("ai: input is required")
	ErrInvalidInput             = errors.New("ai: input and instructions must be valid UTF-8")
	ErrInputTooLarge            = errors.New("ai: input exceeds limit")
	ErrModelRequired            = errors.New("ai: model is required")
	ErrInvalidModel             = errors.New("ai: model is invalid")
	ErrProviderRequired         = errors.New("ai: provider is required")
	ErrInvalidProvider          = errors.New("ai: provider is invalid")
	ErrProviderNotConfigured    = errors.New("ai: provider is not configured")
	ErrInvalidReasoningEffort   = errors.New("ai: reasoning effort is invalid")
	ErrProviderRequestFailed    = errors.New("ai: provider request failed")
	ErrProviderResponseTooLarge = errors.New("ai: provider response exceeds limit")
	ErrInvalidProviderResponse  = errors.New("ai: provider returned an invalid response")
	ErrEmptyResponseText        = errors.New("ai: provider returned empty text")
	ErrStreamingUnsupported     = errors.New("ai: provider does not support streaming")
	// ErrInvalidMaxOutputTokens reports a negative or implausibly large MaxOutputTokens.
	ErrInvalidMaxOutputTokens = errors.New("ai: maximum output tokens is invalid")
	// ErrRefused reports that the model or the provider's safety system declined to answer.
	// Repeating the same request is unlikely to help.
	ErrRefused = errors.New("ai: provider refused the request")
	// ErrOutputTruncated reports an answer that ended before it was complete, usually because it
	// reached the output token limit.
	ErrOutputTruncated = errors.New("ai: provider output was truncated")
)

// ProviderError reports a provider failure without retaining or exposing its response body.
type ProviderError struct {
	Provider   string
	StatusCode int
	Retryable  bool
	// RetryAfter is how long the provider asked to wait before the next request, or zero.
	RetryAfter time.Duration
}

func (e *ProviderError) Error() string {
	provider := "configured"
	if e != nil && e.Provider != "" {
		provider = e.Provider
	}
	if e != nil && e.StatusCode > 0 {
		return fmt.Sprintf("ai: %s provider returned HTTP status %d", provider, e.StatusCode)
	}
	return fmt.Sprintf("ai: %s provider request failed", provider)
}

// Unwrap gives callers a stable category while ProviderError retains safe status metadata.
func (e *ProviderError) Unwrap() error {
	return ErrProviderRequestFailed
}

// ProviderConfig configures a concrete provider.
type ProviderConfig struct {
	APIKey  string
	BaseURL string
}

// RequestLimits are provider-neutral memory and protocol boundaries.
type RequestLimits struct {
	MaxInputBytes       int
	MaxResponseBytes    int64
	MaxStreamEventBytes int
}

// Config defines the provider-neutral AI capability configuration.
//
// To add a new provider, extend this struct with a new ProviderConfig
// field and register the provider in NewManager.
type Config struct {
	Enabled         bool
	DefaultProvider string
	DefaultModel    string
	RequestTimeout  time.Duration
	// Fallbacks are tried in order when the default provider and model are temporarily unavailable.
	// They apply to requests for that default which set no Fallbacks of their own.
	Fallbacks []Target
	// FailoverTimeout bounds a whole call that has fallbacks. Zero is twice RequestTimeout.
	FailoverTimeout time.Duration
	Limits          RequestLimits
	OpenAI          ProviderConfig
	Anthropic       ProviderConfig
}

// TextRequest is a provider-neutral text generation request.
type TextRequest struct {
	Provider        string
	Model           string
	Input           string
	Instructions    string
	ReasoningEffort string
	// MaxOutputTokens caps the answer, including reasoning the provider bills as output. Zero
	// keeps the provider's own default; Anthropic has none, so its adapter sends
	// [DefaultAnthropicMaxOutputTokens].
	MaxOutputTokens int
	// OutputSchema asks for an answer that is one JSON value matching the schema. Prefer
	// [GenerateStructured], which also checks the answer.
	OutputSchema *OutputSchema
	// Fallbacks are tried in order when the requested target is temporarily unavailable. Nil uses the
	// configured ones if the request is for the default provider and model; an empty, non-nil slice
	// turns failover off. Every other field is sent to a fallback unchanged.
	Fallbacks []Target
	// Cache marks Instructions and Cache.Context as worth caching at the provider.
	Cache *PromptCache
}

// TextResponse is a provider-neutral text generation response.
type TextResponse struct {
	ProviderResponseID string
	Provider           string
	Model              string
	Text               string
	// FinishReason is FinishReasonCompleted, or why the provider ended the answer early; Text is
	// then incomplete. A provider that does not report one leaves it empty.
	FinishReason string
	// Usage is nil when the provider did not report token counts. It covers the answering attempt only.
	Usage *TokenUsage
	// Attempts lists every target tried, the answering one last. It is nil without fallbacks.
	Attempts []Attempt
}

// StreamEventKind says what one [StreamChunk] carries. The zero value is a text delta, so a
// consumer that only reads Delta and Err keeps working.
type StreamEventKind int

const (
	// StreamEventDelta carries incremental text in Delta.
	StreamEventDelta StreamEventKind = iota
	// StreamEventCompleted is the last chunk of a successful stream. It carries Completion.
	StreamEventCompleted
	// StreamEventError is the last chunk of a failed stream. It carries Err.
	StreamEventError
)

// Finish reasons the capability assigns itself. A provider may report others, for example the
// reason a response was cut short; treat an unknown value as "ended early".
const (
	// FinishReasonCompleted means the provider finished the response normally.
	FinishReasonCompleted = "completed"
	// FinishReasonIncomplete means the provider cut the response short without saying why.
	FinishReasonIncomplete = "incomplete"
	// FinishReasonMaxOutputTokens means the answer reached the output token limit.
	FinishReasonMaxOutputTokens = "max_output_tokens"
	// FinishReasonRefusal means the model or the provider's safety system declined. Discard any
	// text received before it.
	FinishReasonRefusal = "refusal"
)

// TokenUsage is the provider's own token count for one response. Attribution, budgets, and
// billing stay with the calling module.
//
// InputTokens is all input, whether or not the provider's prompt cache served it, and the two cache
// counts are parts of it. Providers charge the parts at different rates, so price them apart.
type TokenUsage struct {
	InputTokens  int64
	OutputTokens int64
	TotalTokens  int64
	// CachedInputTokens is the input read from the provider's prompt cache.
	CachedInputTokens int64
	// CacheWriteTokens is the input written to it. It is zero for a provider that does not report it.
	CacheWriteTokens int64
}

// StreamCompletion describes a finished stream.
type StreamCompletion struct {
	// ProviderResponseID is provider-owned; it is not a domain identity.
	ProviderResponseID string
	Provider           string
	Model              string
	// FinishReason is FinishReasonCompleted, or why the provider ended the response early.
	FinishReason string
	// Usage is nil when the provider did not report token counts. It covers the answering attempt only.
	Usage *TokenUsage
	// Attempts lists every target tried, the answering one last. It is nil without fallbacks.
	Attempts []Attempt
}

// StreamChunk is one event emitted by a streaming provider.
//
// A stream is zero or more [StreamEventDelta] chunks followed by exactly one terminal chunk:
// [StreamEventCompleted] with Completion, or [StreamEventError] with Err. The channel is closed
// after the terminal chunk. A channel that closes without one was abandoned because its context
// ended; check the context.
type StreamChunk struct {
	Kind       StreamEventKind
	Delta      string
	Completion *StreamCompletion
	Err        error
}

// Provider is the minimum contract for an AI provider.
type Provider interface {
	Name() string
	GenerateText(ctx context.Context, req *TextRequest) (*TextResponse, error)
}

// StreamingProvider is an optional extension implemented by providers
// that can stream tokens. Callers use [Manager.GenerateTextStream]
// rather than type-asserting providers directly.
type StreamingProvider interface {
	Provider
	GenerateTextStream(ctx context.Context, req *TextRequest) (<-chan StreamChunk, error)
}

// Manager routes requests to configured providers.
type Manager struct {
	enabled         bool
	defaultProvider string
	defaultModel    string
	fallbacks       []Target
	failoverTimeout time.Duration
	limits          RequestLimits
	providers       map[string]Provider
	circuits        *circuits
}

// NewManager creates a provider manager from AI capability config.
//
// Providers without an API key are skipped — `len(m.ProviderNames())`
// reports what's actually live.
func NewManager(cfg Config) *Manager {
	limits := normalizeRequestLimits(cfg.Limits)
	defaultProvider := normalizeProvider(cfg.DefaultProvider)
	if defaultProvider != "" && !validOpaqueName(defaultProvider, maxProviderNameBytes) {
		defaultProvider = ""
	}
	timeout := normalizeRequestTimeout(cfg.RequestTimeout)
	failoverTimeout := cfg.FailoverTimeout
	if failoverTimeout <= 0 || failoverTimeout > maxFailoverTimeout {
		failoverTimeout = 2 * timeout
	}
	manager := &Manager{
		enabled:         cfg.Enabled,
		defaultProvider: defaultProvider,
		defaultModel:    strings.TrimSpace(cfg.DefaultModel),
		fallbacks:       append([]Target(nil), cfg.Fallbacks...),
		failoverTimeout: failoverTimeout,
		limits:          limits,
		providers:       make(map[string]Provider),
		circuits:        newCircuits(),
	}

	if strings.TrimSpace(cfg.OpenAI.APIKey) != "" {
		manager.providers[ProviderOpenAI] = NewOpenAIProvider(cfg.OpenAI, timeout, limits)
	}
	if strings.TrimSpace(cfg.Anthropic.APIKey) != "" {
		manager.providers[ProviderAnthropic] = NewAnthropicProvider(cfg.Anthropic, timeout, limits)
	}

	return manager
}

// RegisterProvider adds a provider under its normalized name, replacing one already registered
// under it. Register providers while assembling the manager, before it serves requests: the
// provider set is not guarded against concurrent registration. It is how a project adds its own
// provider and how tests install the aitest fake.
func (m *Manager) RegisterProvider(provider Provider) error {
	if provider == nil {
		return ErrProviderRequired
	}
	name := normalizeProvider(provider.Name())
	if !validOpaqueName(name, maxProviderNameBytes) {
		return ErrInvalidProvider
	}
	m.providers[name] = provider
	return nil
}

// ProviderNames returns configured provider names in stable lexical order.
func (m *Manager) ProviderNames() []string {
	names := make([]string, 0, len(m.providers))
	for name := range m.providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// GenerateText routes a request to the selected provider. If the request has fallbacks and the
// provider is temporarily unavailable, it asks them in order; the response says which one answered.
func (m *Manager) GenerateText(ctx context.Context, req *TextRequest) (*TextResponse, error) {
	if ctx == nil {
		return nil, ErrContextRequired
	}
	provider, normalized, err := m.resolve(req)
	if err != nil {
		return nil, err
	}
	failover, cancel, err := m.newFailover(ctx, "text", Target{normalized.Provider, normalized.Model}, req.Fallbacks,
		func(Provider) error { return nil })
	if err != nil {
		return nil, err
	}
	if failover == nil {
		return provider.GenerateText(ctx, normalized)
	}
	defer cancel()
	resp, err := runFailover(failover, func(ctx context.Context, target Target) (*TextResponse, error) {
		return m.providers[target.Provider].GenerateText(ctx, normalized.withTarget(target))
	})
	if resp != nil {
		resp.Attempts = failover.attempts
	}
	return resp, err
}

// GenerateTextStream routes a streaming request to the selected provider.
//
// Returns [ErrStreamingUnsupported] if the resolved provider does not
// implement [StreamingProvider]. The returned channel is closed when the
// stream ends or fails — see [StreamChunk] for the per-message contract. Canceling ctx stops
// the provider request and closes the channel.
//
// With fallbacks, another target may answer until the first text delta is delivered; a failure after
// that ends the stream.
func (m *Manager) GenerateTextStream(ctx context.Context, req *TextRequest) (<-chan StreamChunk, error) {
	if ctx == nil {
		return nil, ErrContextRequired
	}
	provider, normalized, err := m.resolve(req)
	if err != nil {
		return nil, err
	}
	streamer, err := asStreaming(provider)
	if err != nil {
		return nil, err
	}
	failover, cancel, err := m.newFailover(ctx, "stream", Target{normalized.Provider, normalized.Model}, req.Fallbacks,
		func(fallback Provider) error {
			_, unsupported := asStreaming(fallback)
			return unsupported
		})
	if err != nil {
		return nil, err
	}
	if failover == nil {
		return streamer.GenerateTextStream(ctx, normalized)
	}
	stream := &streamFailover{failover: failover, start: func(ctx context.Context, target Target) (<-chan StreamChunk, error) {
		streamer, err := asStreaming(m.providers[target.Provider])
		if err != nil {
			return nil, err
		}
		return streamer.GenerateTextStream(ctx, normalized.withTarget(target))
	}}
	return stream.run(cancel)
}

func asStreaming(provider Provider) (StreamingProvider, error) {
	streamer, ok := provider.(StreamingProvider)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrStreamingUnsupported, provider.Name())
	}
	return streamer, nil
}

func (r *TextRequest) withTarget(target Target) *TextRequest {
	copied := *r
	copied.Provider, copied.Model = target.Provider, target.Model
	return &copied
}

// resolve validates the request, applies defaults, and returns the
// chosen provider. Shared by GenerateText and GenerateTextStream.
func (m *Manager) resolve(req *TextRequest) (Provider, *TextRequest, error) {
	if !m.enabled {
		return nil, nil, ErrDisabled
	}
	if req == nil {
		return nil, nil, ErrInputRequired
	}

	if strings.TrimSpace(req.Provider) != "" && !validOpaqueName(strings.TrimSpace(req.Provider), maxProviderNameBytes) {
		return nil, nil, ErrInvalidProvider
	}
	providerName := normalizeProvider(req.Provider)
	if providerName == "" {
		providerName = m.defaultProvider
	}
	if providerName == "" {
		return nil, nil, ErrProviderRequired
	}

	provider, ok := m.providers[providerName]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %s", ErrProviderNotConfigured, providerName)
	}

	normalized := *req
	normalized.Provider = providerName
	normalized.Fallbacks = nil // the manager's concern, not the provider's
	if inputExceedsLimit(&normalized, m.limits.MaxInputBytes) {
		return nil, nil, ErrInputTooLarge
	}
	normalizeTextRequest(&normalized)
	if normalized.Model == "" {
		normalized.Model = m.defaultModel
	}
	if err := validateTextRequest(&normalized, m.limits.MaxInputBytes); err != nil {
		return nil, nil, err
	}

	return provider, &normalized, nil
}

func normalizeRequestLimits(limits RequestLimits) RequestLimits {
	if limits.MaxInputBytes < minRequestLimitBytes || limits.MaxInputBytes > maxInputLimitBytes {
		limits.MaxInputBytes = DefaultMaxInputBytes
	}
	if limits.MaxResponseBytes < minRequestLimitBytes || limits.MaxResponseBytes > maxResponseLimitBytes {
		limits.MaxResponseBytes = DefaultMaxResponseBytes
	}
	if limits.MaxStreamEventBytes < minRequestLimitBytes ||
		limits.MaxStreamEventBytes > maxStreamEventLimitBytes ||
		int64(limits.MaxStreamEventBytes) > limits.MaxResponseBytes {
		limits.MaxStreamEventBytes = min(DefaultMaxStreamEventBytes, int(limits.MaxResponseBytes))
	}
	return limits
}

func normalizeRequestTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 || timeout > maxRequestTimeout {
		return DefaultRequestTimeout
	}
	return timeout
}

func normalizeTextRequest(req *TextRequest) {
	req.Model = strings.TrimSpace(req.Model)
	req.Input = strings.TrimSpace(req.Input)
	req.Instructions = strings.TrimSpace(req.Instructions)
	req.ReasoningEffort = strings.TrimSpace(req.ReasoningEffort)
	req.Cache = req.Cache.normalize()
}

func inputExceedsLimit(req *TextRequest, maxInputBytes int) bool {
	if req == nil {
		return false
	}
	if maxInputBytes <= 0 {
		maxInputBytes = DefaultMaxInputBytes
	}
	if len(req.Input) > maxInputBytes || len(req.Instructions) > maxInputBytes-len(req.Input) {
		return true
	}
	remaining := maxInputBytes - len(req.Input) - len(req.Instructions) - len(req.Cache.context())
	if remaining < 0 {
		return true
	}
	if req.OutputSchema == nil {
		return false
	}
	return len(req.OutputSchema.Schema) > remaining || len(req.OutputSchema.Description) > remaining-len(req.OutputSchema.Schema)
}

// prepareTextRequest is the validation a provider adapter repeats, so a direct adapter call
// cannot bypass the manager's limits. It returns a trimmed copy.
func prepareTextRequest(req *TextRequest, maxInputBytes int) (*TextRequest, error) {
	if req == nil {
		return nil, ErrInputRequired
	}
	normalized := *req
	if inputExceedsLimit(&normalized, maxInputBytes) {
		return nil, ErrInputTooLarge
	}
	normalizeTextRequest(&normalized)
	if err := validateTextRequest(&normalized, maxInputBytes); err != nil {
		return nil, err
	}
	return &normalized, nil
}

// finishTextResponse turns an adapter's text parts into the response, or into the error that
// explains why there is no usable text. A refusal is always an error, because text produced
// before it is not an answer. With an output schema the answer is the last part.
func finishTextResponse(resp *TextResponse, parts []string, structured bool) (*TextResponse, error) {
	if resp.FinishReason == FinishReasonRefusal {
		return nil, ErrRefused
	}
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			kept = append(kept, part)
		}
	}
	if structured && len(kept) > 1 {
		kept = kept[len(kept)-1:]
	}
	resp.Text = strings.Join(kept, "\n")
	if resp.Text == "" {
		if resp.FinishReason != FinishReasonCompleted {
			return nil, fmt.Errorf("%w: %w", ErrEmptyResponseText, ErrOutputTruncated)
		}
		return nil, ErrEmptyResponseText
	}
	return resp, nil
}

func validateTextRequest(req *TextRequest, maxInputBytes int) error {
	if req == nil {
		return ErrInputRequired
	}
	if maxInputBytes <= 0 {
		maxInputBytes = DefaultMaxInputBytes
	}
	if inputExceedsLimit(req, maxInputBytes) {
		return ErrInputTooLarge
	}
	if !utf8.ValidString(req.Input) || !utf8.ValidString(req.Instructions) {
		return ErrInvalidInput
	}
	if req.Input == "" {
		return ErrInputRequired
	}
	if req.Model == "" {
		return ErrModelRequired
	}
	if !validOpaqueName(req.Model, maxModelNameBytes) {
		return ErrInvalidModel
	}
	if req.ReasoningEffort != "" && !validOpaqueName(req.ReasoningEffort, maxReasoningValueBytes) {
		return ErrInvalidReasoningEffort
	}
	if req.MaxOutputTokens < 0 || req.MaxOutputTokens > MaxOutputTokensLimit {
		return ErrInvalidMaxOutputTokens
	}
	if err := req.Cache.validate(); err != nil {
		return err
	}
	return req.OutputSchema.validate()
}

func validOpaqueName(value string, maxBytes int) bool {
	if value == "" || len(value) > maxBytes || !utf8.ValidString(value) {
		return false
	}
	for _, char := range value {
		if unicode.IsSpace(char) || unicode.IsControl(char) {
			return false
		}
	}
	return true
}

func normalizeProvider(provider string) string {
	return strings.ToLower(strings.TrimSpace(provider))
}
