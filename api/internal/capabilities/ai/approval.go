package ai

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	pendingRunVersion     = 1
	maxDenialReasonBytes  = 1024
	pendingRunDigestLabel = "fastbuild-ai-pending-run"
	callDigestLabel       = "fastbuild-ai-pending-call"
)

var (
	// ErrApprovalRequired reports a resume that leaves a call needing approval undecided. Nothing
	// ran; the same pending state can be resumed again with every decision.
	ErrApprovalRequired = errors.New("ai: a pending tool call has no decision")
	// ErrApprovalMismatch reports a decision that does not name a pending call and its exact
	// arguments, or two decisions for one call. Nothing ran.
	ErrApprovalMismatch = errors.New("ai: approval decision does not match a pending tool call")
)

// PendingRun is a run that stopped for approval: the conversation so far and the calls waiting for
// a decision. It marshals to JSON, and survives a store that reorders object keys. The capability
// does not store it: the caller persists it, limits who can read it (it holds the conversation),
// and decides when it expires.
//
// Do not edit it. It is authenticated with LoopRequest.StateKey, so any change makes
// [Manager.ResumeTools] fail with [ErrInvalidToolState].
type PendingRun struct {
	Version      int           `json:"version"`
	Provider     string        `json:"provider"`
	Model        string        `json:"model"`
	ConfigDigest string        `json:"config_digest"`
	State        []byte        `json:"state"`
	Calls        []PendingCall `json:"calls"`
	CallIDs      []string      `json:"call_ids"`
	Turns        int           `json:"turns"`
	ToolCalls    int           `json:"tool_calls"`
	InputTokens  int64         `json:"input_tokens"`
	OutputTokens int64         `json:"output_tokens"`
	TotalTokens  int64         `json:"total_tokens"`
	LastInput    int64         `json:"last_input_tokens"`
	CachedInput  int64         `json:"cached_input_tokens,omitempty"`
	CacheWrite   int64         `json:"cache_write_tokens,omitempty"`
	ElapsedMS    int64         `json:"elapsed_ms"`
	// RequestedProvider and RequestedModel are set when the run failed over: Provider and Model
	// answered instead of them, and answer the rest of the run.
	RequestedProvider string `json:"requested_provider,omitempty"`
	RequestedModel    string `json:"requested_model,omitempty"`
	Digest            string `json:"digest"`
}

// PendingCall is one call of the paused turn. None of the turn's calls has run, including those
// that need no approval.
type PendingCall struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Arguments is the JSON object the tool would receive, as text.
	Arguments string `json:"arguments"`
	// NeedsApproval says whether a decision is required. The others run, or are rejected for
	// invalid arguments, when the run resumes.
	NeedsApproval bool `json:"needs_approval"`
	// Fingerprint identifies this call with exactly these arguments in this conversation. Show the
	// person the arguments, and send the fingerprint back with their decision.
	Fingerprint string `json:"fingerprint"`
}

// ApprovalDecision is an explicit answer about one pending call. CallID and Fingerprint are copied
// from the call the person was shown, so a decision never carries over to other arguments.
type ApprovalDecision struct {
	CallID      string
	Fingerprint string
	Approve     bool
	// Reason is optional text the model reads when the call is denied, at most 1 KiB.
	Reason string
}

// ResumeTools continues a run that stopped for approval. req carries the same tools, instructions,
// and StateKey as the original request; an empty Provider or Model takes the run's own. decisions
// answers every call with NeedsApproval, no more and no less. The run stays on the target that
// answered its first turn, and does not fail over.
//
// Everything is checked before any tool runs. Approved calls then run once each, denied ones are
// reported to the model, and the loop continues under the limits that remain. It may stop for
// approval again.
//
// Resuming the same state twice runs its approved calls twice. The caller must claim the stored
// state atomically, for example by deleting its row, before calling this.
func (m *Manager) ResumeTools(ctx context.Context, req *LoopRequest, pending *PendingRun, decisions []ApprovalDecision) (*LoopResult, error) {
	run, err := m.newLoopRun(ctx, req)
	if err != nil {
		return nil, err
	}
	calls, err := run.restore(pending)
	if err != nil {
		return nil, err
	}
	decided, err := matchDecisions(pending.Calls, decisions)
	if err != nil {
		return nil, err
	}
	if run.elapsed >= run.limits.MaxDuration {
		return run.result(), &LoopLimitError{Limit: LoopLimitDuration}
	}
	if err = run.turnLimit(); err != nil {
		return run.result(), err
	}

	loopCtx, cancel := run.start(ctx)
	defer cancel()
	results, err := run.runCalls(ctx, loopCtx, calls, decided)
	if err != nil {
		return run.result(), err
	}
	return run.continueWith(ctx, loopCtx, &ToolRequest{State: run.state, Results: results})
}

// pause captures the run before any of the turn's calls ran.
func (r *loopRun) pause(calls []loopCall) (*PendingRun, error) {
	pending := &PendingRun{
		Version:      pendingRunVersion,
		Provider:     r.provider,
		Model:        r.model,
		ConfigDigest: r.digest,
		State:        r.state,
		CallIDs:      r.callIDs,
		Turns:        r.turns,
		ToolCalls:    r.toolCalls,
		InputTokens:  r.usage.InputTokens,
		OutputTokens: r.usage.OutputTokens,
		TotalTokens:  r.usage.TotalTokens,
		LastInput:    r.lastInput,
		CachedInput:  r.usage.CachedInputTokens,
		CacheWrite:   r.usage.CacheWriteTokens,
		ElapsedMS:    (r.elapsed + time.Since(r.started)).Milliseconds(),
	}
	if r.requested != (Target{Provider: r.provider, Model: r.model}) {
		pending.RequestedProvider, pending.RequestedModel = r.requested.Provider, r.requested.Model
	}
	for _, call := range calls {
		pending.Calls = append(pending.Calls, PendingCall{
			ID: call.ID, Name: call.Name, Arguments: string(call.Arguments),
			NeedsApproval: call.needsApproval(),
			Fingerprint:   callFingerprint(r.state, call.ToolCall),
		})
	}
	digest, err := pending.digest(r.req.StateKey)
	if err != nil {
		return nil, err
	}
	pending.Digest = digest
	return pending, nil
}

// restore verifies pending and loads it into the run. What a call needs is worked out again from
// the tools in this request rather than read from the stored state.
func (r *loopRun) restore(pending *PendingRun) ([]loopCall, error) {
	if pending == nil || pending.Version != pendingRunVersion {
		return nil, ErrInvalidToolState
	}
	digest, err := pending.digest(r.req.StateKey)
	if err != nil || !hmac.Equal([]byte(digest), []byte(pending.Digest)) {
		return nil, ErrInvalidToolState
	}
	if pending.ConfigDigest != r.digest {
		return nil, fmt.Errorf("%w: the tools or instructions changed since the run stopped", ErrInvalidToolState)
	}
	// After a failover the caller may repeat its original request or name the target that answered.
	answered := Target{Provider: pending.Provider, Model: pending.Model}
	requested := answered
	if pending.RequestedProvider != "" {
		requested = Target{Provider: pending.RequestedProvider, Model: pending.RequestedModel}
	}
	if !r.names(answered) && !r.names(requested) {
		return nil, fmt.Errorf("%w: the provider or model differs from the run's", ErrInvalidToolState)
	}
	// A caller that mishandles its key could be handed a forged state, so its shape is still checked.
	if len(pending.Calls) == 0 || len(pending.State) == 0 || len(pending.CallIDs) < len(pending.Calls) ||
		pending.Turns < 1 || pending.ToolCalls < len(pending.Calls) || pending.ElapsedMS < 0 ||
		pending.ElapsedMS > maxLoopDuration.Milliseconds()*2 ||
		pending.InputTokens < 0 || pending.OutputTokens < 0 || pending.TotalTokens < 0 || pending.LastInput < 0 ||
		pending.CachedInput < 0 || pending.CacheWrite < 0 {
		return nil, ErrInvalidToolState
	}

	stored := make([]ToolCall, 0, len(pending.Calls))
	for _, call := range pending.Calls {
		stored = append(stored, ToolCall{ID: call.ID, Name: call.Name, Arguments: json.RawMessage(call.Arguments)})
	}
	r.callIDs = append([]string(nil), pending.CallIDs[:len(pending.CallIDs)-len(pending.Calls)]...)
	calls, err := r.inspect(stored)
	if err != nil {
		return nil, ErrInvalidToolState
	}
	for index, call := range calls {
		waiting := pending.Calls[index]
		if call.needsApproval() != waiting.NeedsApproval ||
			!hmac.Equal([]byte(callFingerprint(pending.State, call.ToolCall)), []byte(waiting.Fingerprint)) {
			return nil, ErrInvalidToolState
		}
	}

	r.provider, r.model, r.requested = answered.Provider, answered.Model, requested
	r.state = pending.State
	r.turns, r.toolCalls = pending.Turns, pending.ToolCalls
	r.usage = TokenUsage{
		InputTokens: pending.InputTokens, OutputTokens: pending.OutputTokens, TotalTokens: pending.TotalTokens,
		CachedInputTokens: pending.CachedInput, CacheWriteTokens: pending.CacheWrite,
	}
	r.lastInput = pending.LastInput
	r.elapsed = time.Duration(pending.ElapsedMS) * time.Millisecond
	return calls, nil
}

// names reports whether the resuming request agrees with target. An empty field agrees with any.
func (r *loopRun) names(target Target) bool {
	return (strings.TrimSpace(r.req.Provider) == "" || r.provider == target.Provider) &&
		(strings.TrimSpace(r.req.Model) == "" || r.model == target.Model)
}

// matchDecisions pairs every call that needs approval with exactly one decision about it.
func matchDecisions(calls []PendingCall, decisions []ApprovalDecision) (map[string]ApprovalDecision, error) {
	waiting := make(map[string]string, len(calls))
	for _, call := range calls {
		if call.NeedsApproval {
			waiting[call.ID] = call.Fingerprint
		}
	}
	decided := make(map[string]ApprovalDecision, len(decisions))
	for _, decision := range decisions {
		fingerprint, ok := waiting[decision.CallID]
		if !ok || !hmac.Equal([]byte(fingerprint), []byte(decision.Fingerprint)) {
			return nil, ErrApprovalMismatch
		}
		if _, repeated := decided[decision.CallID]; repeated {
			return nil, ErrApprovalMismatch
		}
		if len(decision.Reason) > maxDenialReasonBytes || !utf8.ValidString(decision.Reason) {
			return nil, fmt.Errorf("%w: reason must be valid UTF-8 of at most %d bytes", ErrApprovalMismatch, maxDenialReasonBytes)
		}
		decided[decision.CallID] = decision
	}
	if len(decided) != len(waiting) {
		return nil, ErrApprovalRequired
	}
	return decided, nil
}

// digest authenticates every field but Digest itself.
func (p *PendingRun) digest(key []byte) (string, error) {
	unsigned := *p
	unsigned.Digest = ""
	encoded, err := json.Marshal(unsigned)
	if err != nil {
		return "", fmt.Errorf("%w: encode pending run: %v", ErrInvalidToolState, err)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(pendingRunDigestLabel))
	mac.Write(encoded)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// callFingerprint binds a call to its arguments and to the conversation it was made in. Each part
// is hashed on its own first, so no two different calls can produce the same input.
func callFingerprint(state []byte, call ToolCall) string {
	digest := sha256.New()
	digest.Write([]byte(callDigestLabel))
	for _, part := range [][]byte{state, []byte(call.ID), []byte(call.Name), call.Arguments} {
		sum := sha256.Sum256(part)
		digest.Write(sum[:])
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// loopConfigDigest covers what the model was told: instructions, effort, and tools. Resuming with
// other tools could run something else than what was approved, and a provider may reject a
// conversation whose tools or instructions changed.
func loopConfigDigest(req *LoopRequest) (string, error) {
	type toolConfig struct {
		Name, Description string
		Parameters        json.RawMessage
		RequiresApproval  bool
	}
	config := struct {
		Instructions, ReasoningEffort string
		Tools                         []toolConfig
		// Marking for the cache moves the instructions to another place in some requests.
		Cached bool `json:",omitempty"`
	}{
		Instructions:    strings.TrimSpace(req.Instructions),
		ReasoningEffort: strings.TrimSpace(req.ReasoningEffort),
		Cached:          req.Cache != nil,
	}
	for _, tool := range req.Tools {
		config.Tools = append(config.Tools, toolConfig{
			Name: tool.Name, Description: strings.TrimSpace(tool.Description),
			Parameters: tool.Parameters, RequiresApproval: tool.RequiresApproval,
		})
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		return "", fmt.Errorf("%w: encode tools: %v", ErrInvalidTool, err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}
