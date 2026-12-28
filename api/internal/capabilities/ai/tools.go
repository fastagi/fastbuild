package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// MaxTools bounds how many tools one request may offer the model.
	MaxTools = 64
	// MaxToolCalls bounds how many calls one model response may request.
	MaxToolCalls = 64
)

var toolNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

var (
	// ErrToolsUnsupported reports a provider that cannot offer tools to the model.
	ErrToolsUnsupported = errors.New("ai: provider does not support tools")
	// ErrToolsRequired reports a tool request that offers no tools.
	ErrToolsRequired = errors.New("ai: at least one tool is required")
	// ErrInvalidTool reports a tool whose name or parameter schema is unusable, a duplicate name,
	// or more than MaxTools tools.
	ErrInvalidTool = errors.New("ai: tool definition is invalid")
	// ErrInvalidToolState reports conversation state that this capability did not produce.
	ErrInvalidToolState = errors.New("ai: tool conversation state is invalid")
	// ErrToolResultsMismatch reports results that do not answer exactly the calls the model made.
	ErrToolResultsMismatch = errors.New("ai: tool results do not match the pending tool calls")
)

// Tool describes one function the model may ask the caller to run. Parameters is a JSON Schema
// object describing the arguments.
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// ToolCall is the model's request to run one tool. Arguments is a JSON object. The model wrote it:
// validate it against the tool's own rules and the caller's permissions before acting on it.
type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}

// ToolResult is the caller's answer to one ToolCall. Output is whatever text the model should
// read, usually JSON. Report a failed tool as a result too, so the model can react to it.
type ToolResult struct {
	CallID string
	Output string
	// IsError marks a call that failed or was not run. Output then says why, in words that are
	// safe for the model to read. A provider without such a flag receives only Output.
	IsError bool
}

// ToolRequest is one turn of a tool conversation.
//
// The first turn sets Input and leaves State empty. If the response carries Calls, the caller runs
// them and sends the next turn with the response's State and one Result per call; Input is then
// optional. Tools, Model, and Instructions are sent on every turn and should not change between
// turns of one conversation.
type ToolRequest struct {
	Provider        string
	Model           string
	Input           string
	Instructions    string
	ReasoningEffort string
	MaxOutputTokens int // zero keeps the provider's default, as in TextRequest
	Tools           []Tool
	State           []byte
	Results         []ToolResult
	// Fallbacks work as in TextRequest, but only on a turn without State. State belongs to the
	// provider that produced it, so every later turn goes to the target that answered the first; see
	// [ToolResponse.Target].
	Fallbacks []Target
	// Cache marks the tools, Instructions, Cache.Context, and the conversation so far as worth caching
	// at the provider, because the next turn sends them all again.
	Cache *PromptCache
}

// ToolResponse is the model's answer to one turn. Calls is non-empty when the model wants tools
// run before it can finish; Text is the answer once it has none left. State is opaque,
// provider-owned conversation state: pass it back unchanged, and treat it as sensitive because it
// contains the conversation so far.
type ToolResponse struct {
	ProviderResponseID string
	Provider           string
	Model              string
	Text               string
	Calls              []ToolCall
	State              []byte
	// Usage is nil when the provider did not report token counts. It covers the answering attempt only.
	Usage *TokenUsage
	// Attempts lists every target tried, the answering one last. It is nil without fallbacks.
	Attempts []Attempt
}

// Target is where the next turn of this conversation must go.
func (r *ToolResponse) Target() Target {
	if len(r.Attempts) > 0 {
		answered := r.Attempts[len(r.Attempts)-1]
		return Target{Provider: answered.Provider, Model: answered.Model}
	}
	return Target{Provider: r.Provider, Model: r.Model}
}

// ToolProvider is an optional extension implemented by providers that can offer tools to the
// model. Callers use [Manager.GenerateWithTools] rather than type-asserting providers directly.
type ToolProvider interface {
	Provider
	GenerateWithTools(ctx context.Context, req *ToolRequest) (*ToolResponse, error)
}

// GenerateWithTools runs one turn of a tool conversation on the selected provider. It never runs a
// tool and never loops: the caller owns execution, authorization, the turn limit, and
// persistence. [Manager.RunTools] is the bounded loop built on it. It returns
// [ErrToolsUnsupported] if the provider does not implement [ToolProvider].
//
// Only the first turn of a conversation can fail over.
func (m *Manager) GenerateWithTools(ctx context.Context, req *ToolRequest) (*ToolResponse, error) {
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
	toolProvider, err := asToolProvider(provider)
	if err != nil {
		return nil, err
	}

	withDefaults := *req
	withDefaults.Provider = providerName
	if strings.TrimSpace(withDefaults.Model) == "" {
		withDefaults.Model = m.defaultModel
	}
	normalized, err := normalizeToolRequest(&withDefaults, m.limits.MaxInputBytes)
	if err != nil {
		return nil, err
	}
	if len(normalized.State) > 0 {
		return toolProvider.GenerateWithTools(ctx, normalized)
	}
	failover, cancel, err := m.newFailover(ctx, "tools", Target{normalized.Provider, normalized.Model}, req.Fallbacks,
		func(fallback Provider) error {
			_, unsupported := asToolProvider(fallback)
			return unsupported
		})
	if err != nil {
		return nil, err
	}
	if failover == nil {
		return toolProvider.GenerateWithTools(ctx, normalized)
	}
	defer cancel()
	resp, err := runFailover(failover, func(ctx context.Context, target Target) (*ToolResponse, error) {
		toolProvider, unsupported := asToolProvider(m.providers[target.Provider])
		if unsupported != nil {
			return nil, unsupported
		}
		turn := *normalized
		turn.Provider, turn.Model = target.Provider, target.Model
		return toolProvider.GenerateWithTools(ctx, &turn)
	})
	if resp != nil {
		resp.Attempts = failover.attempts
	}
	return resp, err
}

func asToolProvider(provider Provider) (ToolProvider, error) {
	toolProvider, ok := provider.(ToolProvider)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrToolsUnsupported, provider.Name())
	}
	return toolProvider, nil
}

// normalizeToolRequest validates req and returns a trimmed copy. Everything the request sends to
// the provider (input, instructions, tool definitions, state, and results) counts against
// maxInputBytes, because the state grows with every turn.
func normalizeToolRequest(req *ToolRequest, maxInputBytes int) (*ToolRequest, error) {
	if req == nil {
		return nil, ErrInputRequired
	}
	if maxInputBytes <= 0 {
		maxInputBytes = DefaultMaxInputBytes
	}
	out := &ToolRequest{
		Provider:        req.Provider,
		Model:           strings.TrimSpace(req.Model),
		Input:           strings.TrimSpace(req.Input),
		Instructions:    strings.TrimSpace(req.Instructions),
		ReasoningEffort: strings.TrimSpace(req.ReasoningEffort),
		MaxOutputTokens: req.MaxOutputTokens,
		State:           req.State,
		Cache:           req.Cache.normalize(),
	}
	if out.Cache != nil && len(out.State) > 0 {
		out.Cache.Context = "" // the state holds it since the first turn
	}

	budget := maxInputBytes
	spend := func(n int) bool {
		if n > budget {
			return false
		}
		budget -= n
		return true
	}
	if !spend(len(out.Input)) || !spend(len(out.Instructions)) || !spend(len(out.State)) || !spend(len(out.Cache.context())) {
		return nil, ErrInputTooLarge
	}
	if !utf8.ValidString(out.Input) || !utf8.ValidString(out.Instructions) {
		return nil, ErrInvalidInput
	}
	if err := out.Cache.validate(); err != nil {
		return nil, err
	}

	if len(req.Tools) == 0 {
		return nil, ErrToolsRequired
	}
	if len(req.Tools) > MaxTools {
		return nil, fmt.Errorf("%w: more than %d tools", ErrInvalidTool, MaxTools)
	}
	seen := make(map[string]struct{}, len(req.Tools))
	out.Tools = make([]Tool, 0, len(req.Tools))
	for _, tool := range req.Tools {
		if !toolNamePattern.MatchString(tool.Name) {
			return nil, fmt.Errorf("%w: name must match %s", ErrInvalidTool, toolNamePattern)
		}
		if _, duplicate := seen[tool.Name]; duplicate {
			return nil, fmt.Errorf("%w: duplicate name %q", ErrInvalidTool, tool.Name)
		}
		seen[tool.Name] = struct{}{}
		description := strings.TrimSpace(tool.Description)
		if !utf8.ValidString(description) {
			return nil, fmt.Errorf("%w: %q description is not valid UTF-8", ErrInvalidTool, tool.Name)
		}
		if !isJSONObject(tool.Parameters) {
			return nil, fmt.Errorf("%w: %q parameters must be a JSON Schema object", ErrInvalidTool, tool.Name)
		}
		if !spend(len(tool.Name)) || !spend(len(description)) || !spend(len(tool.Parameters)) {
			return nil, ErrInputTooLarge
		}
		out.Tools = append(out.Tools, Tool{Name: tool.Name, Description: description, Parameters: tool.Parameters})
	}

	if len(req.Results) > MaxToolCalls {
		return nil, ErrToolResultsMismatch
	}
	out.Results = make([]ToolResult, 0, len(req.Results))
	for _, result := range req.Results {
		if strings.TrimSpace(result.CallID) == "" || !utf8.ValidString(result.Output) {
			return nil, ErrToolResultsMismatch
		}
		if !spend(len(result.CallID)) || !spend(len(result.Output)) {
			return nil, ErrInputTooLarge
		}
		out.Results = append(out.Results, result)
	}

	switch {
	case len(out.State) == 0 && len(out.Results) > 0:
		// Results answer calls recorded in the state; without it there is nothing to answer.
		return nil, ErrToolResultsMismatch
	case len(out.State) == 0 && out.Input == "":
		return nil, ErrInputRequired
	}

	if out.Model == "" {
		return nil, ErrModelRequired
	}
	if !validOpaqueName(out.Model, maxModelNameBytes) {
		return nil, ErrInvalidModel
	}
	if out.ReasoningEffort != "" && !validOpaqueName(out.ReasoningEffort, maxReasoningValueBytes) {
		return nil, ErrInvalidReasoningEffort
	}
	if out.MaxOutputTokens < 0 || out.MaxOutputTokens > MaxOutputTokensLimit {
		return nil, ErrInvalidMaxOutputTokens
	}
	return out, nil
}

func isJSONObject(raw json.RawMessage) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(raw, &object) == nil && object != nil
}

// --- OpenAI Responses adapter ---

type openAIToolRequest struct {
	Model           string            `json:"model"`
	Input           []json.RawMessage `json:"input"`
	Instructions    string            `json:"instructions,omitempty"`
	MaxOutputTokens int               `json:"max_output_tokens,omitempty"`
	Reasoning       *openAIReasoning  `json:"reasoning,omitempty"`
	Tools           []openAIFunction  `json:"tools"`
	PromptCacheKey  string            `json:"prompt_cache_key,omitempty"`
}

type openAIFunction struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

type openAIToolResponse struct {
	ID                string                   `json:"id"`
	Model             string                   `json:"model"`
	Status            string                   `json:"status"`
	IncompleteDetails *openAIIncompleteDetails `json:"incomplete_details"`
	Usage             *openAIUsage             `json:"usage"`
	Error             *openAIError             `json:"error"`
	Output            []json.RawMessage        `json:"output"`
}

// openAIOutputItem reads the fields of one output item this adapter interprets. The item itself
// is kept as raw JSON for the conversation state, so item kinds it does not interpret (reasoning,
// for one) still reach the next turn intact.
type openAIOutputItem struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

// GenerateWithTools runs one tool-conversation turn on the OpenAI Responses API. The conversation
// state is the list of input items sent so far plus every output item returned, replayed in full
// on each turn, so the adapter does not depend on the provider storing responses.
func (p *OpenAIProvider) GenerateWithTools(ctx context.Context, req *ToolRequest) (*ToolResponse, error) {
	if ctx == nil {
		return nil, ErrContextRequired
	}
	if p == nil || p.apiKey == "" || p.endpoint == "" || p.client == nil {
		return nil, ErrProviderNotConfigured
	}
	normalized, err := normalizeToolRequest(req, p.limits.MaxInputBytes)
	if err != nil {
		return nil, err
	}
	items, err := openAIConversationItems(normalized)
	if err != nil {
		return nil, err
	}

	body := openAIToolRequest{
		Model:           normalized.Model,
		Input:           items,
		Instructions:    normalized.Instructions,
		MaxOutputTokens: normalized.MaxOutputTokens,
		Tools:           make([]openAIFunction, 0, len(normalized.Tools)),
	}
	if normalized.Cache != nil {
		body.PromptCacheKey = normalized.Cache.Key
		if normalized.Instructions != "" {
			// As in openAICachedInput. The message is not part of the state: every turn adds it.
			instructions, encodeErr := json.Marshal(openAIMessage{Role: "developer", Content: normalized.Instructions})
			if encodeErr != nil {
				return nil, fmt.Errorf("%w: encode instructions: %v", ErrProviderRequestFailed, encodeErr)
			}
			body.Instructions = ""
			body.Input = append([]json.RawMessage{instructions}, items...)
		}
	}
	if normalized.ReasoningEffort != "" {
		body.Reasoning = &openAIReasoning{Effort: normalized.ReasoningEffort}
	}
	declared := make(map[string]struct{}, len(normalized.Tools))
	for _, tool := range normalized.Tools {
		declared[tool.Name] = struct{}{}
		body.Tools = append(body.Tools, openAIFunction{
			Type: "function", Name: tool.Name, Description: tool.Description, Parameters: tool.Parameters,
		})
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("%w: encode request: %v", ErrProviderRequestFailed, err)
	}

	respBody, err := p.postJSON(ctx, p.endpoint, payload)
	if err != nil {
		return nil, err
	}
	var decoded openAIToolResponse
	if err = json.Unmarshal(respBody, &decoded); err != nil {
		return nil, fmt.Errorf("%w: decode JSON: %v", ErrInvalidProviderResponse, err)
	}
	if decoded.Status == "failed" {
		return nil, &ProviderError{Provider: ProviderOpenAI, Retryable: decoded.Error.temporary()}
	}
	if decoded.Status != "" && decoded.Status != "completed" {
		// An incomplete turn can hold half-written calls; acting on them would be wrong.
		if decoded.Status == "incomplete" && decoded.IncompleteDetails.finishReason() == FinishReasonMaxOutputTokens {
			return nil, fmt.Errorf("%w: %w", ErrInvalidProviderResponse, ErrOutputTruncated)
		}
		return nil, fmt.Errorf("%w: response status %q", ErrInvalidProviderResponse, decoded.Status)
	}
	usage, ok := decoded.Usage.neutral()
	if !ok {
		return nil, fmt.Errorf("%w: negative token count", ErrInvalidProviderResponse)
	}

	text, calls, err := readOpenAIToolOutput(decoded.Output, declared)
	if err != nil {
		return nil, err
	}
	if text == "" && len(calls) == 0 {
		return nil, ErrEmptyResponseText
	}
	state, err := encodeOpenAIState(items, decoded.Output)
	if err != nil {
		return nil, err
	}
	return &ToolResponse{
		ProviderResponseID: decoded.ID,
		Provider:           ProviderOpenAI,
		Model:              decoded.Model,
		Text:               text,
		Calls:              calls,
		State:              state,
		Usage:              usage,
	}, nil
}

// openAIConversationItems rebuilds the input item list for this turn: the items in State, then one
// function_call_output per result, then the new user input if any. Results must answer exactly
// the calls in State that have no output yet, so a caller cannot skip, repeat, or invent a call.
func openAIConversationItems(req *ToolRequest) ([]json.RawMessage, error) {
	var items []json.RawMessage
	if len(req.State) > 0 {
		if err := json.Unmarshal(req.State, &items); err != nil || len(items) == 0 {
			return nil, ErrInvalidToolState
		}
	}

	pending := make(map[string]struct{})
	for _, raw := range items {
		// Only the item kind and call ID matter here; a user message's content is a string while
		// an output message's is a list, so the wider output-item shape cannot decode both.
		var item struct {
			Type   string `json:"type"`
			CallID string `json:"call_id"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, ErrInvalidToolState
		}
		switch item.Type {
		case "function_call":
			pending[item.CallID] = struct{}{}
		case "function_call_output":
			delete(pending, item.CallID)
		}
	}
	if len(req.Results) != len(pending) {
		return nil, ErrToolResultsMismatch
	}
	for _, result := range req.Results {
		if _, ok := pending[result.CallID]; !ok {
			return nil, ErrToolResultsMismatch
		}
		delete(pending, result.CallID)
		encoded, err := json.Marshal(map[string]string{
			"type": "function_call_output", "call_id": result.CallID, "output": result.Output,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: encode tool result: %v", ErrProviderRequestFailed, err)
		}
		items = append(items, encoded)
	}

	for _, text := range []string{req.Cache.context(), req.Input} {
		if text == "" {
			continue
		}
		encoded, err := json.Marshal(openAIMessage{Role: "user", Content: text})
		if err != nil {
			return nil, fmt.Errorf("%w: encode input: %v", ErrProviderRequestFailed, err)
		}
		items = append(items, encoded)
	}
	return items, nil
}

// readOpenAIToolOutput collects the answer text and the requested calls. A call that names a tool
// the request did not offer, repeats or omits its ID, or carries arguments that are not a JSON
// object fails the whole turn: the caller dispatches on these values.
func readOpenAIToolOutput(output []json.RawMessage, declared map[string]struct{}) (string, []ToolCall, error) {
	var texts []string
	var calls []ToolCall
	seen := make(map[string]struct{})
	for _, raw := range output {
		var item openAIOutputItem
		if err := json.Unmarshal(raw, &item); err != nil {
			return "", nil, fmt.Errorf("%w: decode output item: %v", ErrInvalidProviderResponse, err)
		}
		switch item.Type {
		case "message":
			for _, content := range item.Content {
				if content.Type == "refusal" {
					return "", nil, ErrRefused
				}
				if text := strings.TrimSpace(content.Text); content.Type == "output_text" && text != "" {
					texts = append(texts, text)
				}
			}
		case "function_call":
			if len(calls) == MaxToolCalls {
				return "", nil, fmt.Errorf("%w: more than %d tool calls", ErrInvalidProviderResponse, MaxToolCalls)
			}
			if _, ok := declared[item.Name]; !ok {
				return "", nil, fmt.Errorf("%w: call to a tool that was not offered", ErrInvalidProviderResponse)
			}
			if _, duplicate := seen[item.CallID]; item.CallID == "" || duplicate {
				return "", nil, fmt.Errorf("%w: tool call ID is missing or repeated", ErrInvalidProviderResponse)
			}
			seen[item.CallID] = struct{}{}
			arguments := json.RawMessage(item.Arguments)
			if strings.TrimSpace(item.Arguments) == "" {
				arguments = json.RawMessage(`{}`)
			}
			if !isJSONObject(arguments) {
				return "", nil, fmt.Errorf("%w: tool call arguments are not a JSON object", ErrInvalidProviderResponse)
			}
			calls = append(calls, ToolCall{ID: item.CallID, Name: item.Name, Arguments: arguments})
		}
	}
	return strings.Join(texts, "\n"), calls, nil
}

// encodeOpenAIState appends the response's output items to the items already sent. The provider
// rejects replayed items that carry null fields, so nulls are dropped on the way in.
func encodeOpenAIState(sent, output []json.RawMessage) ([]byte, error) {
	items := make([]json.RawMessage, 0, len(sent)+len(output))
	items = append(items, sent...)
	for _, raw := range output {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, fmt.Errorf("%w: decode output item: %v", ErrInvalidProviderResponse, err)
		}
		cleaned, err := json.Marshal(dropNulls(value))
		if err != nil {
			return nil, fmt.Errorf("%w: encode output item: %v", ErrInvalidProviderResponse, err)
		}
		items = append(items, cleaned)
	}
	state, err := json.Marshal(items)
	if err != nil {
		return nil, fmt.Errorf("%w: encode state: %v", ErrInvalidProviderResponse, err)
	}
	return state, nil
}

func dropNulls(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if child == nil {
				delete(typed, key)
				continue
			}
			typed[key] = dropNulls(child)
		}
		return typed
	case []any:
		for i, child := range typed {
			typed[i] = dropNulls(child)
		}
		return typed
	default:
		return value
	}
}
