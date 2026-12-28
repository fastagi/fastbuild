package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Defaults of [LoopLimits], used for each field left at zero.
const (
	DefaultLoopTurns       = 8
	DefaultLoopToolCalls   = 32
	DefaultLoopDuration    = 5 * time.Minute
	DefaultLoopToolTimeout = 30 * time.Second
	DefaultLoopTokens      = 200_000
	DefaultLoopResultBytes = 64 * 1024
	// DefaultLoopTurnOutputTokens caps one turn's answer when LoopRequest.MaxOutputTokens is zero.
	DefaultLoopTurnOutputTokens = 16_000
)

const (
	maxLoopTurns       = 64
	maxLoopToolCalls   = 256
	maxLoopDuration    = time.Hour
	maxLoopToolTimeout = 15 * time.Minute
	maxLoopTokens      = 10_000_000
	maxLoopResultBytes = 1024 * 1024
	// minLoopTurnTokens is the smallest token budget worth starting a turn with.
	minLoopTurnTokens = 1024
	// minStateKeyBytes is the shortest accepted LoopRequest.StateKey.
	minStateKeyBytes = 32

	truncatedResultMarker = "\n[truncated]"
)

// Names of the limits a [LoopLimitError] reports.
const (
	LoopLimitTurns     = "turns"
	LoopLimitToolCalls = "tool calls"
	LoopLimitDuration  = "duration"
	LoopLimitTokens    = "tokens"
)

var (
	// ErrInvalidLoopLimits reports a negative limit or one above its hard maximum.
	ErrInvalidLoopLimits = errors.New("ai: tool loop limits are invalid")
	// ErrStateKeyRequired reports a tool that needs approval in a request whose StateKey is missing or
	// shorter than 32 bytes. Without a key, whoever can write to the stored run could forge it.
	ErrStateKeyRequired = errors.New("ai: tools that need approval require a state key of at least 32 bytes")
	// ErrLoopLimit is the category of every [LoopLimitError].
	ErrLoopLimit = errors.New("ai: tool loop reached its limit")
	// ErrUsageUnavailable reports a provider that returned no token counts, so the token limit
	// cannot be enforced.
	ErrUsageUnavailable = errors.New("ai: provider reported no token usage for the tool loop")

	errToolTimeout = errors.New("ai: tool timed out")
	errToolPanic   = errors.New("ai: tool panicked")
)

// LoopLimitError reports which limit ended a tool loop.
type LoopLimitError struct {
	Limit string
}

func (e *LoopLimitError) Error() string { return "ai: tool loop reached its limit: " + e.Limit }

// Unwrap gives callers a stable category.
func (e *LoopLimitError) Unwrap() error { return ErrLoopLimit }

// ToolError is a tool failure whose message is meant for the model, for example "order not found".
// The loop reports any other error as a generic failure, because its text can expose internals.
type ToolError struct {
	Message string
}

func (e *ToolError) Error() string { return e.Message }

// LoopTool is a tool the loop can run.
//
// The parameter schema is enforced before Run is called, so it may only use the JSON Schema
// keywords this package checks; see api/docs/AI.md. Run receives arguments that passed it. It
// still has to authorize the action: the model wrote the arguments, possibly after reading
// untrusted text.
type LoopTool struct {
	Tool
	// RequiresApproval stops the loop before a call to this tool runs. See [PendingRun].
	RequiresApproval bool
	// Timeout bounds one call; zero uses LoopLimits.ToolTimeout.
	Timeout time.Duration
	// Run executes one call and returns what the model should read. It must stop when ctx ends:
	// the loop stops waiting then, but cannot stop the function itself.
	Run func(ctx context.Context, call ToolCall) (string, error)
}

// LoopLimits bounds one run, including everything after it is resumed. Zero selects the default.
type LoopLimits struct {
	// MaxTurns bounds requests to the model.
	MaxTurns int
	// MaxToolCalls bounds calls the model may request, counting rejected and denied ones.
	MaxToolCalls int
	// MaxDuration bounds the time spent running; waiting for approval does not count.
	MaxDuration time.Duration
	// ToolTimeout bounds one tool call.
	ToolTimeout time.Duration
	// MaxTokens bounds input plus output tokens over all turns, as the provider counts them. A
	// turn starts only if the budget covers the previous turn's input, which is sent again, and
	// its output is capped to the rest. Only input added since then can pass the limit. Input served
	// from a prompt cache counts in full: this bounds work, not cost.
	MaxTokens int64
	// MaxResultBytes cuts a longer tool result before the model reads it.
	MaxResultBytes int
}

// LoopRequest describes a run. Tools, Instructions, and ReasoningEffort must be the same when a
// paused run is resumed.
type LoopRequest struct {
	Provider        string
	Model           string
	Input           string // the user's message; ignored by [Manager.ResumeTools]
	Instructions    string
	ReasoningEffort string
	MaxOutputTokens int // per turn; zero is DefaultLoopTurnOutputTokens, and the token budget lowers it
	Tools           []LoopTool
	Limits          LoopLimits
	// Fallbacks work as in TextRequest for the first turn. The run then stays on the target that
	// answered it, also after an approval: a later outage ends the run instead of moving it.
	Fallbacks []Target
	// Cache works as in ToolRequest, on every turn.
	Cache *PromptCache
	// StateKey authenticates a [PendingRun] with HMAC-SHA-256. It is required, with at least 32
	// random bytes, when any tool has RequiresApproval, and must be the same when the run resumes.
	StateKey []byte
	// OnToolError observes every call that failed: a rejected argument, a timeout, a panic, or an
	// error from Run. The error can hold internals; log it, do not show it.
	OnToolError func(ctx context.Context, call ToolCall, err error)
}

// LoopResult is the outcome of a run. It is returned next to an error as well once a run started,
// so a caller can account for the usage of a failed run. A turn that itself failed is not counted
// in Usage, because the provider's counts did not arrive.
type LoopResult struct {
	ProviderResponseID string
	Provider           string
	Model              string
	// Text is the final answer, or the text the model wrote beside the pending calls.
	Text      string
	Turns     int
	ToolCalls int
	Usage     TokenUsage
	// Attempts lists the targets the run's first turn tried. It is nil without fallbacks, and in the
	// result of a resumed run.
	Attempts []Attempt
	// Pending is set when the run stopped for approval. The run is not finished then.
	Pending *PendingRun
}

// loopRun is the state of one running loop.
type loopRun struct {
	manager  *Manager
	req      *LoopRequest
	limits   LoopLimits
	tools    map[string]*loopTool
	offered  []Tool
	provider string // of every turn once the first has answered
	model    string
	// requested is the target the caller asked for. It differs after a failover.
	requested Target
	attempts  []Attempt
	digest    string // of the instructions and tools
	fixed     int    // bytes of instructions and tool definitions sent with every turn

	started   time.Time
	elapsed   time.Duration // before this start
	turns     int
	toolCalls int
	usage     TokenUsage
	lastInput int64 // input tokens of the previous turn
	callIDs   []string
	state     []byte
	last      *ToolResponse
}

type loopTool struct {
	LoopTool
	schema *valueSchema
}

// loopCall is one requested call with what the loop decided about it.
type loopCall struct {
	ToolCall
	tool *loopTool
	// invalid explains to the model why the arguments were rejected.
	invalid error
}

// RunTools runs a bounded tool conversation: it asks the model, runs the tools it calls, returns
// the results, and repeats until the model answers without calling a tool. Calls in one turn run
// one after another in the model's order.
//
// When a turn calls a tool that needs approval, nothing in that turn runs and the result carries
// Pending; continue with [Manager.ResumeTools]. A limit ends the run with a [LoopLimitError]. The
// limits are checked before a turn's tools run, so no tool acts for a result the model could never
// read. The loop stores nothing and retries nothing.
func (m *Manager) RunTools(ctx context.Context, req *LoopRequest) (*LoopResult, error) {
	run, err := m.newLoopRun(ctx, req)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Input) == "" {
		return nil, ErrInputRequired
	}
	loopCtx, cancel := run.start(ctx)
	defer cancel()
	return run.continueWith(ctx, loopCtx, &ToolRequest{Input: req.Input})
}

func (m *Manager) newLoopRun(ctx context.Context, req *LoopRequest) (*loopRun, error) {
	if ctx == nil {
		return nil, ErrContextRequired
	}
	if !m.enabled {
		return nil, ErrDisabled
	}
	if req == nil {
		return nil, ErrInputRequired
	}
	limits, err := req.Limits.normalize()
	if err != nil {
		return nil, err
	}
	if len(req.Tools) == 0 {
		return nil, ErrToolsRequired
	}
	run := &loopRun{
		manager: m, req: req, limits: limits,
		tools:    make(map[string]*loopTool, len(req.Tools)),
		provider: normalizeProvider(req.Provider),
		model:    strings.TrimSpace(req.Model),
	}
	if run.provider == "" {
		run.provider = m.defaultProvider
	}
	if run.model == "" {
		run.model = m.defaultModel
	}
	run.requested = Target{Provider: run.provider, Model: run.model}
	for _, tool := range req.Tools {
		if tool.Run == nil {
			return nil, fmt.Errorf("%w: %q has no Run function", ErrInvalidTool, tool.Name)
		}
		if tool.Timeout < 0 || tool.Timeout > maxLoopToolTimeout {
			return nil, fmt.Errorf("%w: %q timeout is out of range", ErrInvalidTool, tool.Name)
		}
		if tool.RequiresApproval && len(req.StateKey) < minStateKeyBytes {
			return nil, ErrStateKeyRequired
		}
		schema, schemaErr := compileSchema(tool.Parameters)
		if schemaErr != nil {
			return nil, fmt.Errorf("%w: %q parameters: %w", ErrInvalidTool, tool.Name, schemaErr)
		}
		run.tools[tool.Name] = &loopTool{LoopTool: tool, schema: schema}
		run.offered = append(run.offered, tool.Tool)
		run.fixed += len(tool.Name) + len(tool.Description) + len(tool.Parameters)
	}
	run.fixed += len(req.Instructions)
	run.digest, err = loopConfigDigest(req)
	if err != nil {
		return nil, err
	}
	return run, nil
}

func (l LoopLimits) normalize() (LoopLimits, error) {
	if l.MaxTurns == 0 {
		l.MaxTurns = DefaultLoopTurns
	}
	if l.MaxToolCalls == 0 {
		l.MaxToolCalls = DefaultLoopToolCalls
	}
	if l.MaxDuration == 0 {
		l.MaxDuration = DefaultLoopDuration
	}
	if l.ToolTimeout == 0 {
		l.ToolTimeout = DefaultLoopToolTimeout
	}
	if l.MaxTokens == 0 {
		l.MaxTokens = DefaultLoopTokens
	}
	if l.MaxResultBytes == 0 {
		l.MaxResultBytes = DefaultLoopResultBytes
	}
	switch {
	case l.MaxTurns < 0 || l.MaxTurns > maxLoopTurns:
		return l, fmt.Errorf("%w: turns must be between 1 and %d", ErrInvalidLoopLimits, maxLoopTurns)
	case l.MaxToolCalls < 0 || l.MaxToolCalls > maxLoopToolCalls:
		return l, fmt.Errorf("%w: tool calls must be between 1 and %d", ErrInvalidLoopLimits, maxLoopToolCalls)
	case l.MaxDuration < 0 || l.MaxDuration > maxLoopDuration:
		return l, fmt.Errorf("%w: duration must be greater than 0 and no more than %s", ErrInvalidLoopLimits, maxLoopDuration)
	case l.ToolTimeout < 0 || l.ToolTimeout > maxLoopToolTimeout:
		return l, fmt.Errorf("%w: tool timeout must be greater than 0 and no more than %s", ErrInvalidLoopLimits, maxLoopToolTimeout)
	case l.MaxTokens < minLoopTurnTokens || l.MaxTokens > maxLoopTokens:
		return l, fmt.Errorf("%w: tokens must be between %d and %d", ErrInvalidLoopLimits, minLoopTurnTokens, maxLoopTokens)
	case l.MaxResultBytes < len(truncatedResultMarker) || l.MaxResultBytes > maxLoopResultBytes:
		return l, fmt.Errorf("%w: result bytes must be between %d and %d", ErrInvalidLoopLimits, len(truncatedResultMarker), maxLoopResultBytes)
	}
	return l, nil
}

func (r *loopRun) start(ctx context.Context) (context.Context, context.CancelFunc) {
	r.started = time.Now()
	return context.WithTimeout(ctx, r.limits.MaxDuration-r.elapsed)
}

// continueWith asks the model and runs tools until the run ends. callerCtx is the caller's own
// context; loopCtx adds the run's duration limit to it.
func (r *loopRun) continueWith(callerCtx, loopCtx context.Context, next *ToolRequest) (*LoopResult, error) {
	for {
		if err := r.endedBy(callerCtx, loopCtx); err != nil {
			return r.result(), err
		}
		if err := r.turnLimit(); err != nil {
			return r.result(), err
		}
		calls, err := r.askModel(loopCtx, next)
		if err != nil {
			if ended := r.endedBy(callerCtx, loopCtx); ended != nil {
				err = ended
			}
			return r.result(), err
		}
		if len(calls) == 0 {
			return r.result(), nil
		}
		// The model must be able to read the results, or the tools would act for nothing.
		if err = r.turnLimit(); err != nil {
			return r.result(), err
		}
		if needsApproval(calls) {
			result := r.result()
			if result.Pending, err = r.pause(calls); err != nil {
				return result, err
			}
			return result, nil
		}
		results, err := r.runCalls(callerCtx, loopCtx, calls, nil)
		if err != nil {
			return r.result(), err
		}
		next = &ToolRequest{State: r.state, Results: results}
	}
}

// endedBy reports why the run's context ended, or nil while it is live. The caller's own
// cancellation wins over the duration limit.
func (r *loopRun) endedBy(callerCtx, loopCtx context.Context) error {
	if err := callerCtx.Err(); err != nil {
		return fmt.Errorf("ai: tool loop stopped: %w", err)
	}
	if loopCtx.Err() != nil {
		return &LoopLimitError{Limit: LoopLimitDuration}
	}
	return nil
}

// turnLimit reports whether another model turn is allowed.
func (r *loopRun) turnLimit() error {
	if r.turns >= r.limits.MaxTurns {
		return &LoopLimitError{Limit: LoopLimitTurns}
	}
	if r.outputBudget() < minLoopTurnTokens {
		return &LoopLimitError{Limit: LoopLimitTokens}
	}
	if len(r.state)+r.fixed > r.manager.limits.MaxInputBytes {
		return ErrInputTooLarge
	}
	return nil
}

// outputBudget is what the token limit leaves for the next turn's output.
func (r *loopRun) outputBudget() int64 {
	return r.limits.MaxTokens - r.usage.TotalTokens - r.lastInput
}

func (r *loopRun) askModel(ctx context.Context, next *ToolRequest) ([]loopCall, error) {
	next.Provider, next.Model = r.provider, r.model
	next.Instructions, next.ReasoningEffort = r.req.Instructions, r.req.ReasoningEffort
	next.Tools, next.Cache = r.offered, r.req.Cache
	next.Fallbacks = r.req.Fallbacks // used by the turn without state only
	next.MaxOutputTokens = r.req.MaxOutputTokens
	if next.MaxOutputTokens == 0 {
		next.MaxOutputTokens = DefaultLoopTurnOutputTokens
	}
	if budget := r.outputBudget(); int64(next.MaxOutputTokens) > budget {
		next.MaxOutputTokens = int(budget)
	}

	r.turns++
	resp, err := r.manager.GenerateWithTools(ctx, next)
	if err != nil {
		return nil, err
	}
	r.last = resp
	if len(resp.Attempts) > 0 {
		answered := resp.Target()
		r.attempts, r.provider, r.model = resp.Attempts, answered.Provider, answered.Model
	}
	if resp.Usage == nil {
		return nil, ErrUsageUnavailable
	}
	r.usage.InputTokens += resp.Usage.InputTokens
	r.usage.OutputTokens += resp.Usage.OutputTokens
	r.usage.CachedInputTokens += resp.Usage.CachedInputTokens
	r.usage.CacheWriteTokens += resp.Usage.CacheWriteTokens
	r.usage.TotalTokens += max(resp.Usage.TotalTokens, resp.Usage.InputTokens+resp.Usage.OutputTokens)
	r.lastInput = resp.Usage.InputTokens
	r.state = resp.State
	if len(resp.Calls) == 0 {
		return nil, nil
	}
	if len(resp.State) == 0 {
		return nil, fmt.Errorf("%w: tool calls without conversation state", ErrInvalidProviderResponse)
	}

	if r.toolCalls+len(resp.Calls) > r.limits.MaxToolCalls {
		return nil, &LoopLimitError{Limit: LoopLimitToolCalls}
	}
	calls, err := r.inspect(resp.Calls)
	if err != nil {
		return nil, err
	}
	r.toolCalls += len(calls)
	return calls, nil
}

// inspect resolves each call's tool and checks its arguments. The arguments are rewritten from the
// checked value, so a repeated key cannot mean one thing here and another in the tool. A call ID
// used twice in a run is refused: decisions and results are matched by it.
func (r *loopRun) inspect(requested []ToolCall) ([]loopCall, error) {
	seen := make(map[string]struct{}, len(r.callIDs)+len(requested))
	for _, id := range r.callIDs {
		seen[id] = struct{}{}
	}
	calls := make([]loopCall, 0, len(requested))
	for _, call := range requested {
		tool, ok := r.tools[call.Name]
		if !ok {
			return nil, fmt.Errorf("%w: call to a tool that was not offered", ErrInvalidProviderResponse)
		}
		if _, repeated := seen[call.ID]; repeated || strings.TrimSpace(call.ID) == "" {
			return nil, fmt.Errorf("%w: tool call ID is missing or repeated", ErrInvalidProviderResponse)
		}
		seen[call.ID] = struct{}{}
		inspected := loopCall{ToolCall: call, tool: tool}
		inspected.Arguments, inspected.invalid = checkArguments(tool.schema, call.Arguments)
		calls = append(calls, inspected)
	}
	for _, call := range calls {
		r.callIDs = append(r.callIDs, call.ID)
	}
	return calls, nil
}

func checkArguments(schema *valueSchema, raw json.RawMessage) (json.RawMessage, error) {
	value, err := decodeJSONValue(raw)
	// Rejected arguments are only kept for display, and must survive a JSON round trip.
	raw = bytes.ToValidUTF8(raw, []byte("\uFFFD"))
	if err != nil {
		return raw, errors.New("arguments are not valid JSON")
	}
	if _, ok := value.(map[string]any); !ok {
		return raw, errors.New("arguments must be a JSON object")
	}
	if err = schema.check(value, "arguments"); err != nil {
		return raw, err
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return raw, errors.New("arguments are not valid JSON")
	}
	return canonical, nil
}

func needsApproval(calls []loopCall) bool {
	for _, call := range calls {
		if call.needsApproval() {
			return true
		}
	}
	return false
}

// needsApproval is false for a call with invalid arguments: it can never run, so there is nothing
// to approve.
func (c *loopCall) needsApproval() bool {
	return c.invalid == nil && c.tool.RequiresApproval
}

// runCalls runs the calls of one turn in order and returns one result for each. decisions holds
// the caller's answer for calls that need one; a call without an approval never runs.
func (r *loopRun) runCalls(callerCtx, loopCtx context.Context, calls []loopCall, decisions map[string]ApprovalDecision) ([]ToolResult, error) {
	results := make([]ToolResult, 0, len(calls))
	for _, call := range calls {
		if err := r.endedBy(callerCtx, loopCtx); err != nil {
			return nil, err
		}
		result := ToolResult{CallID: call.ID, IsError: true}
		switch {
		case call.invalid != nil:
			r.observe(loopCtx, call.ToolCall, call.invalid)
			result.Output = "The call was not run: " + call.invalid.Error() + "."
		case call.needsApproval() && !decisions[call.ID].Approve:
			result.Output = "The call was not run: it was denied."
			if reason := strings.TrimSpace(decisions[call.ID].Reason); reason != "" {
				result.Output += " Reason: " + reason
			}
		default:
			output, err := r.runTool(loopCtx, call)
			// A run that ended meanwhile reports that instead of the failure it caused.
			if err != nil {
				r.observe(loopCtx, call.ToolCall, err)
				if ended := r.endedBy(callerCtx, loopCtx); ended != nil {
					return nil, ended
				}
				output = toolFailureText(err)
			}
			result.Output, result.IsError = output, err != nil
		}
		result.Output = boundResult(result.Output, r.limits.MaxResultBytes)
		results = append(results, result)
	}
	return results, nil
}

// runTool runs one call under its timeout. It returns when the timeout passes even if the tool
// ignores its context, so a stuck tool cannot hold the run past its limits.
func (r *loopRun) runTool(ctx context.Context, call loopCall) (string, error) {
	timeout := r.limits.ToolTimeout
	if call.tool.Timeout > 0 {
		timeout = call.tool.Timeout
	}
	toolCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type outcome struct {
		output string
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		// Kept if the tool ends its goroutine without returning.
		finished := outcome{err: errToolPanic}
		defer func() {
			if recovered := recover(); recovered != nil {
				finished = outcome{err: fmt.Errorf("%w: %v", errToolPanic, recovered)}
			}
			done <- finished
		}()
		finished.output, finished.err = call.tool.Run(toolCtx, call.ToolCall)
	}()

	var finished outcome
	select {
	case finished = <-done:
	case <-toolCtx.Done():
		// A tool that finished at the same moment did finish.
		select {
		case finished = <-done:
		default:
			return "", errToolTimeout
		}
	}
	if finished.err != nil && toolCtx.Err() != nil {
		return "", fmt.Errorf("%w: %w", errToolTimeout, finished.err)
	}
	return finished.output, finished.err
}

func (r *loopRun) observe(ctx context.Context, call ToolCall, err error) {
	if r.req.OnToolError != nil {
		r.req.OnToolError(ctx, call, err)
	}
}

// toolFailureText is what the model reads about a failed call. Only a ToolError speaks for itself.
func toolFailureText(err error) string {
	if errors.Is(err, errToolTimeout) {
		return "The tool did not finish in time. It may still have taken effect."
	}
	var public *ToolError
	if errors.As(err, &public) && strings.TrimSpace(public.Message) != "" {
		return public.Message
	}
	return "The tool failed."
}

// boundResult makes a tool's output valid UTF-8 and cuts it to maxBytes. The cut is marked, so the
// model does not take a partial result for a whole one.
func boundResult(output string, maxBytes int) string {
	output = strings.ToValidUTF8(output, "\uFFFD")
	if len(output) <= maxBytes {
		return output
	}
	cut := maxBytes - len(truncatedResultMarker)
	for cut > 0 && !utf8.RuneStart(output[cut]) {
		cut--
	}
	return output[:cut] + truncatedResultMarker
}

func (r *loopRun) result() *LoopResult {
	result := &LoopResult{
		Provider: r.provider, Model: r.model,
		Turns: r.turns, ToolCalls: r.toolCalls, Usage: r.usage, Attempts: r.attempts,
	}
	if r.last != nil {
		result.ProviderResponseID = r.last.ProviderResponseID
		result.Text = r.last.Text
		if r.last.Model != "" {
			result.Model = r.last.Model
		}
	}
	return result
}
