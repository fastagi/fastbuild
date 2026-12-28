// Package aitest provides a scripted AI provider for tests. A test queues the responses, stream
// chunks, and errors the provider should produce, runs the code under test against a real
// ai.Manager, and then reads the requests the provider received.
//
// This package is test support: production code must not import it.
package aitest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"sync"
	"testing"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
)

const (
	// ProviderName is the default name of the fake provider.
	ProviderName = "fake"
	// Model is the default model of a manager built with NewManager.
	Model = "fake-model"
)

// ErrUnscripted is returned, and reported as a test failure, when the provider is called with
// nothing scripted for that operation.
var ErrUnscripted = errors.New("aitest: no scripted response")

// Provider is a scripted AI provider. Each operation consumes its scripted replies in the order
// they were queued; an Always reply answers once the queue is empty. It is safe for concurrent use.
type Provider struct {
	tb      testing.TB
	name    string
	noUsage bool

	mu         sync.Mutex
	responses  int
	text       script[textReply]
	streams    script[streamReply]
	embeddings script[embeddingReply]
	tools      script[toolReply]

	textRequests      []ai.TextRequest
	streamRequests    []ai.TextRequest
	embeddingRequests []ai.EmbeddingRequest
	toolRequests      []ai.ToolRequest
}

var (
	_ ai.Provider          = (*Provider)(nil)
	_ ai.StreamingProvider = (*Provider)(nil)
	_ ai.EmbeddingProvider = (*Provider)(nil)
	_ ai.ToolProvider      = (*Provider)(nil)
)

// script is a queue of replies plus an optional reply used once the queue is empty.
type script[T any] struct {
	queued []T
	always *T
}

func (s *script[T]) next() (T, bool) {
	if len(s.queued) > 0 {
		reply := s.queued[0]
		s.queued = s.queued[1:]
		return reply, true
	}
	if s.always != nil {
		return *s.always, true
	}
	var zero T
	return zero, false
}

type textReply struct {
	response ai.TextResponse
	err      error
	hang     bool
}

type streamReply struct {
	chunks []ai.StreamChunk
	live   *LiveStream
	err    error
	hang   bool
}

type embeddingReply struct {
	vectors    [][]float32
	dimensions int
	err        error
}

type toolReply struct {
	response ai.ToolResponse
	err      error
	hang     bool
}

// Option configures a Provider.
type Option func(*Provider)

// WithName registers the provider under another name, for tests with several providers.
func WithName(name string) Option {
	return func(p *Provider) { p.name = name }
}

// WithoutUsage makes the provider report no token counts for text and tool replies that do not
// script them, like a provider that omits usage.
func WithoutUsage() Option {
	return func(p *Provider) { p.noUsage = true }
}

// NewProvider returns a provider with nothing scripted. A call with nothing scripted fails tb.
func NewProvider(tb testing.TB, opts ...Option) *Provider {
	provider := &Provider{tb: tb, name: ProviderName}
	for _, opt := range opts {
		if opt != nil {
			opt(provider)
		}
	}
	return provider
}

// NewManager returns an enabled ai.Manager whose default provider is the given fake and whose
// default model is Model. Requests still pass the manager's real validation and limits.
func NewManager(tb testing.TB, provider *Provider, more ...*Provider) *ai.Manager {
	tb.Helper()
	manager := ai.NewManager(ai.Config{Enabled: true, DefaultProvider: provider.Name(), DefaultModel: Model})
	for _, registered := range append([]*Provider{provider}, more...) {
		if err := manager.RegisterProvider(registered); err != nil {
			tb.Fatalf("aitest: register provider %q: %v", registered.Name(), err)
		}
	}
	return manager
}

// Name implements ai.Provider.
func (p *Provider) Name() string { return p.name }

// ReplyText queues one text response per given text.
func (p *Provider) ReplyText(texts ...string) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, text := range texts {
		p.text.queued = append(p.text.queued, textReply{response: ai.TextResponse{Text: text}})
	}
	return p
}

// ReplyTextResponse queues one text response. Empty Provider, Model, and ProviderResponseID are
// filled from the request and a deterministic counter, an empty FinishReason becomes "completed",
// and a nil Usage becomes one token per byte. Script a truncated answer with FinishReason
// ai.FinishReasonMaxOutputTokens, and a refusal with FailText(ai.ErrRefused).
func (p *Provider) ReplyTextResponse(response ai.TextResponse) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text.queued = append(p.text.queued, textReply{response: response})
	return p
}

// AlwaysReplyText answers every text request that finds the queue empty.
func (p *Provider) AlwaysReplyText(text string) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text.always = &textReply{response: ai.TextResponse{Text: text}}
	return p
}

// FailText queues an error for one text request.
func (p *Provider) FailText(err error) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text.queued = append(p.text.queued, textReply{err: err})
	return p
}

// HangText queues a text request that answers only when its context ends, like HangTools.
func (p *Provider) HangText() *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text.queued = append(p.text.queued, textReply{hang: true})
	return p
}

// AlwaysFailText fails every text request that finds the queue empty, as during an outage.
func (p *Provider) AlwaysFailText(err error) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text.always = &textReply{err: err}
	return p
}

// ReplyStream queues one stream that delivers the given chunks and closes. Chunks after the
// first terminal chunk are dropped, because a real stream closes after it. A script without a
// terminal chunk closes without one, which is how an abandoned stream looks to its consumer.
// Build chunks with Delta, Completed, and StreamError, or use TextStream for a well-formed one.
func (p *Provider) ReplyStream(chunks ...ai.StreamChunk) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.streams.queued = append(p.streams.queued, streamReply{chunks: untilTerminal(chunks)})
	return p
}

// AlwaysReplyStream answers every stream request that finds the queue empty.
func (p *Provider) AlwaysReplyStream(chunks ...ai.StreamChunk) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.streams.always = &streamReply{chunks: untilTerminal(chunks)}
	return p
}

// ReplyLiveStream queues one stream that the test feeds chunk by chunk while the code under test
// is reading it, so a test can interleave provider events with assertions or cancellation.
func (p *Provider) ReplyLiveStream() *LiveStream {
	live := &LiveStream{chunks: make(chan ai.StreamChunk), ended: make(chan struct{}), stopped: make(chan struct{})}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.streams.queued = append(p.streams.queued, streamReply{live: live})
	p.tb.Cleanup(live.End)
	return live
}

// FailStream queues an error returned by one stream request before any chunk is produced, as a
// provider does when it rejects the request.
func (p *Provider) FailStream(err error) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.streams.queued = append(p.streams.queued, streamReply{err: err})
	return p
}

// HangStream queues a stream request that the provider accepts only when its context ends. Use
// ReplyLiveStream for a stream that opens and then stalls.
func (p *Provider) HangStream() *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.streams.queued = append(p.streams.queued, streamReply{hang: true})
	return p
}

// ReplyEmbedding queues the vectors for one embedding request, in input order.
func (p *Provider) ReplyEmbedding(vectors ...[]float32) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.embeddings.queued = append(p.embeddings.queued, embeddingReply{vectors: vectors})
	return p
}

// AlwaysEmbed answers every embedding request that finds the queue empty with one vector per
// input, derived from the input text: equal inputs get equal vectors. A request that sets
// Dimensions gets that size; otherwise vectors have the given number of dimensions.
func (p *Provider) AlwaysEmbed(dimensions int) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.embeddings.always = &embeddingReply{dimensions: max(dimensions, 1)}
	return p
}

// FailEmbedding queues an error for one embedding request.
func (p *Provider) FailEmbedding(err error) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.embeddings.queued = append(p.embeddings.queued, embeddingReply{err: err})
	return p
}

// ReplyTools queues the answer to one turn of a tool conversation. Empty Provider, Model, and
// ProviderResponseID are filled from the request and a deterministic counter, a nil Usage becomes
// one token per byte, and a reply with calls but no State gets a state of its own. The next turn
// must then answer exactly those calls, as with a real provider.
func (p *Provider) ReplyTools(response ai.ToolResponse) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tools.queued = append(p.tools.queued, toolReply{response: response})
	return p
}

// ReplyToolCalls queues a turn in which the model asks for the given calls. Build them with
// ToolCall. Give every call in a conversation its own ID, as real providers do.
func (p *Provider) ReplyToolCalls(calls ...ai.ToolCall) *Provider {
	return p.ReplyTools(ai.ToolResponse{Calls: calls})
}

// ToolCall builds a call for ReplyToolCalls. arguments is the JSON the model wrote.
func ToolCall(id, name, arguments string) ai.ToolCall {
	return ai.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(arguments)}
}

// HangTools queues a turn that answers only when the request context ends, with the error a real
// provider returns then. It scripts a stuck provider for deadline and cancellation tests.
func (p *Provider) HangTools() *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tools.queued = append(p.tools.queued, toolReply{hang: true})
	return p
}

// FailTools queues an error for one turn of a tool conversation.
func (p *Provider) FailTools(err error) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tools.queued = append(p.tools.queued, toolReply{err: err})
	return p
}

// GenerateText implements ai.Provider.
func (p *Provider) GenerateText(ctx context.Context, req *ai.TextRequest) (*ai.TextResponse, error) {
	if err := requestError(ctx, req == nil); err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.textRequests = append(p.textRequests, *req)
	reply, ok := p.text.next()
	id := p.nextResponseIDLocked()
	p.mu.Unlock()
	if !ok {
		return nil, p.unscripted("GenerateText")
	}
	if reply.hang {
		<-ctx.Done()
		return nil, requestError(ctx, false)
	}
	if reply.err != nil {
		return nil, reply.err
	}
	response := reply.response
	fillIdentity(&response.Provider, &response.Model, &response.ProviderResponseID, p.name, req.Model, id)
	if response.FinishReason == "" {
		response.FinishReason = ai.FinishReasonCompleted
	}
	response.Usage = p.usage(response.Usage, len(req.Input)+len(req.Instructions)+cachedBytes(req.Cache), len(response.Text))
	return &response, nil
}

// GenerateTextStream implements ai.StreamingProvider.
func (p *Provider) GenerateTextStream(ctx context.Context, req *ai.TextRequest) (<-chan ai.StreamChunk, error) {
	if err := requestError(ctx, req == nil); err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.streamRequests = append(p.streamRequests, *req)
	reply, ok := p.streams.next()
	id := p.nextResponseIDLocked()
	p.mu.Unlock()
	if !ok {
		return nil, p.unscripted("GenerateTextStream")
	}
	if reply.hang {
		<-ctx.Done()
		return nil, requestError(ctx, false)
	}
	if reply.err != nil {
		return nil, reply.err
	}
	complete := func(chunk ai.StreamChunk) ai.StreamChunk {
		if chunk.Kind != ai.StreamEventCompleted {
			return chunk
		}
		completion := ai.StreamCompletion{}
		if chunk.Completion != nil {
			completion = *chunk.Completion
		}
		fillIdentity(&completion.Provider, &completion.Model, &completion.ProviderResponseID, p.name, req.Model, id)
		if completion.FinishReason == "" {
			completion.FinishReason = ai.FinishReasonCompleted
		}
		chunk.Completion = &completion
		return chunk
	}
	if reply.live != nil {
		return reply.live.start(ctx, complete), nil
	}
	// A scripted stream is fully buffered: it needs no goroutine and cannot leak one.
	out := make(chan ai.StreamChunk, len(reply.chunks))
	for _, chunk := range reply.chunks {
		out <- complete(chunk)
	}
	close(out)
	return out, nil
}

// Embed implements ai.EmbeddingProvider.
func (p *Provider) Embed(ctx context.Context, req *ai.EmbeddingRequest) (*ai.EmbeddingResponse, error) {
	if err := requestError(ctx, req == nil); err != nil {
		return nil, err
	}
	recorded := *req
	recorded.Inputs = append([]string(nil), req.Inputs...)
	p.mu.Lock()
	p.embeddingRequests = append(p.embeddingRequests, recorded)
	reply, ok := p.embeddings.next()
	p.mu.Unlock()
	if !ok {
		return nil, p.unscripted("Embed")
	}
	if reply.err != nil {
		return nil, reply.err
	}
	vectors := reply.vectors
	if reply.dimensions > 0 {
		dimensions := reply.dimensions
		if req.Dimensions > 0 {
			dimensions = req.Dimensions
		}
		vectors = make([][]float32, 0, len(req.Inputs))
		for _, input := range req.Inputs {
			vectors = append(vectors, deterministicVector(input, dimensions))
		}
	}
	if len(vectors) != len(req.Inputs) {
		p.tb.Errorf("aitest: scripted %d embedding vector(s) for %d input(s)", len(vectors), len(req.Inputs))
		return nil, ai.ErrInvalidProviderResponse
	}
	inputTokens := 0
	for _, input := range req.Inputs {
		inputTokens += len(input)
	}
	return &ai.EmbeddingResponse{Provider: p.name, Model: req.Model, Vectors: vectors, InputTokens: inputTokens}, nil
}

// GenerateWithTools implements ai.ToolProvider.
func (p *Provider) GenerateWithTools(ctx context.Context, req *ai.ToolRequest) (*ai.ToolResponse, error) {
	if err := requestError(ctx, req == nil); err != nil {
		return nil, err
	}
	recorded := *req
	recorded.Tools = append([]ai.Tool(nil), req.Tools...)
	recorded.Results = append([]ai.ToolResult(nil), req.Results...)
	recorded.State = bytes.Clone(req.State)
	p.mu.Lock()
	p.toolRequests = append(p.toolRequests, recorded)
	reply, ok := p.tools.next()
	id := p.nextResponseIDLocked()
	p.mu.Unlock()
	if !ok {
		return nil, p.unscripted("GenerateWithTools")
	}
	if reply.hang {
		<-ctx.Done()
		return nil, requestError(ctx, false)
	}
	if reply.err != nil {
		return nil, reply.err
	}
	if err := matchResults(req); err != nil {
		return nil, err
	}
	response := reply.response
	response.Calls = append([]ai.ToolCall(nil), response.Calls...)
	response.State = bytes.Clone(response.State)
	if len(response.State) == 0 && len(response.Calls) > 0 {
		state := toolState{Turn: id}
		for _, call := range response.Calls {
			state.Pending = append(state.Pending, call.ID)
		}
		encoded, err := json.Marshal(state)
		if err != nil {
			return nil, fmt.Errorf("aitest: encode state: %w", err)
		}
		response.State = encoded
	}
	sent, received := len(req.Input)+len(req.Instructions)+len(req.State)+cachedBytes(req.Cache), len(response.Text)
	for _, result := range req.Results {
		sent += len(result.Output)
	}
	for _, call := range response.Calls {
		received += len(call.Name) + len(call.Arguments)
	}
	response.Usage = p.usage(response.Usage, sent, received)
	fillIdentity(&response.Provider, &response.Model, &response.ProviderResponseID, p.name, req.Model, id)
	return &response, nil
}

// TextRequests returns the text requests received so far, as the manager normalized them.
func (p *Provider) TextRequests() []ai.TextRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]ai.TextRequest(nil), p.textRequests...)
}

// StreamRequests returns the stream requests received so far.
func (p *Provider) StreamRequests() []ai.TextRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]ai.TextRequest(nil), p.streamRequests...)
}

// EmbeddingRequests returns the embedding requests received so far.
func (p *Provider) EmbeddingRequests() []ai.EmbeddingRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]ai.EmbeddingRequest(nil), p.embeddingRequests...)
}

// ToolRequests returns the tool-conversation turns received so far.
func (p *Provider) ToolRequests() []ai.ToolRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]ai.ToolRequest(nil), p.toolRequests...)
}

// RequestCount returns how many requests of every kind the provider received.
func (p *Provider) RequestCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.textRequests) + len(p.streamRequests) + len(p.embeddingRequests) + len(p.toolRequests)
}

// AssertNoRequests fails the test if the provider was called.
func (p *Provider) AssertNoRequests() {
	p.tb.Helper()
	if count := p.RequestCount(); count > 0 {
		p.tb.Errorf("aitest: expected no requests to provider %q, received %d", p.name, count)
	}
}

// AssertScriptConsumed fails the test if a queued reply was never requested.
func (p *Provider) AssertScriptConsumed() {
	p.tb.Helper()
	p.mu.Lock()
	left := len(p.text.queued) + len(p.streams.queued) + len(p.embeddings.queued) + len(p.tools.queued)
	p.mu.Unlock()
	if left > 0 {
		p.tb.Errorf("aitest: %d scripted reply(ies) of provider %q were never requested", left, p.name)
	}
}

// toolState is the conversation state of a scripted tool turn that did not bring its own.
type toolState struct {
	Turn    string   `json:"fake_turn"`
	Pending []string `json:"pending"`
}

// matchResults applies the rule real adapters enforce: results answer exactly the pending calls.
// A state the test scripted itself is not interpreted.
func matchResults(req *ai.ToolRequest) error {
	state, ok := scriptedState(req.State)
	if !ok {
		return nil
	}
	answered := make([]string, 0, len(req.Results))
	for _, result := range req.Results {
		answered = append(answered, result.CallID)
	}
	slices.Sort(answered)
	slices.Sort(state.Pending)
	if !slices.Equal(answered, state.Pending) {
		return ai.ErrToolResultsMismatch
	}
	return nil
}

func scriptedState(raw []byte) (toolState, bool) {
	var state toolState
	err := json.Unmarshal(raw, &state)
	return state, err == nil && state.Turn != ""
}

func (p *Provider) usage(scripted *ai.TokenUsage, sent, received int) *ai.TokenUsage {
	if scripted != nil {
		reported := *scripted
		return &reported
	}
	if p.noUsage {
		return nil
	}
	return &ai.TokenUsage{InputTokens: int64(sent), OutputTokens: int64(received), TotalTokens: int64(sent + received)}
}

func cachedBytes(cache *ai.PromptCache) int {
	if cache == nil {
		return 0
	}
	return len(cache.Context)
}

func (p *Provider) unscripted(operation string) error {
	p.tb.Helper()
	p.tb.Errorf("aitest: provider %q received %s with nothing scripted", p.name, operation)
	return fmt.Errorf("%w for %s", ErrUnscripted, operation)
}

func (p *Provider) nextResponseIDLocked() string {
	p.responses++
	return fmt.Sprintf("resp_fake_%d", p.responses)
}

// requestError mirrors what a real provider reports for a missing request or an ended context.
func requestError(ctx context.Context, missing bool) error {
	if ctx == nil {
		return ai.ErrContextRequired
	}
	if missing {
		return ai.ErrInputRequired
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ai.ErrProviderRequestFailed, err)
	}
	return nil
}

func fillIdentity(provider, model, responseID *string, name, requestModel, id string) {
	if *provider == "" {
		*provider = name
	}
	if *model == "" {
		*model = requestModel
	}
	if *responseID == "" {
		*responseID = id
	}
}

func untilTerminal(chunks []ai.StreamChunk) []ai.StreamChunk {
	for index, chunk := range chunks {
		if isTerminal(chunk) {
			return append([]ai.StreamChunk(nil), chunks[:index+1]...)
		}
	}
	return append([]ai.StreamChunk(nil), chunks...)
}

func isTerminal(chunk ai.StreamChunk) bool {
	return chunk.Kind == ai.StreamEventCompleted || chunk.Kind == ai.StreamEventError || chunk.Err != nil
}

// deterministicVector derives a stable vector from text, so equal inputs embed equally.
func deterministicVector(text string, dimensions int) []float32 {
	vector := make([]float32, dimensions)
	for index := range vector {
		hash := fnv.New32a()
		_, _ = fmt.Fprintf(hash, "%d:%s", index, text) //nolint:errcheck // a hash never fails to write
		vector[index] = float32(hash.Sum32()%2001)/1000 - 1
	}
	return vector
}
