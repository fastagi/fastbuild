package ai_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
	"github.com/fastagi/fastbuild/api/internal/capabilities/ai/aitest"
)

// store sends a pending run through JSON the way a jsonb column would: keys reordered.
func store(t *testing.T, pending *ai.PendingRun) *ai.PendingRun {
	t.Helper()
	encoded, err := json.Marshal(pending)
	require.NoError(t, err)
	var anyOrder map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(encoded)))
	decoder.UseNumber()
	require.NoError(t, decoder.Decode(&anyOrder))
	encoded, err = json.Marshal(anyOrder)
	require.NoError(t, err)
	loaded := &ai.PendingRun{}
	require.NoError(t, json.Unmarshal(encoded, loaded))
	return loaded
}

func decide(call ai.PendingCall, approve bool, reason string) ai.ApprovalDecision {
	return ai.ApprovalDecision{CallID: call.ID, Fingerprint: call.Fingerprint, Approve: approve, Reason: reason}
}

// paused runs a turn that asks to look up c1 and refund c2 and c3; the refunds need approval.
func paused(t *testing.T, log *ledger) (*aitest.Provider, *ai.Manager, *ai.LoopRequest, *ai.PendingRun) {
	t.Helper()
	lookup := aitest.ToolCall("c1", "lookup", `{"order":"o1","cents":1}`)
	provider := aitest.NewProvider(t).ReplyTools(ai.ToolResponse{
		Text: "I will refund it.", Calls: []ai.ToolCall{lookup, refund("c2"), refund("c3")}, Usage: usage(100, 10),
	})
	manager := aitest.NewManager(t, provider)
	req := log.request(log.tool("lookup", false, nil), log.tool("refund", true, nil))
	result, err := manager.RunTools(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, result.Pending)
	assert.Equal(t, "I will refund it.", result.Text)
	assert.Empty(t, log.ran(), "nothing in the turn may run before the decision")
	return provider, manager, req, store(t, result.Pending)
}

func TestApprovalRunsApprovedCallsOnceAndNeverDeniedOnes(t *testing.T) {
	var log ledger
	provider, manager, req, pending := paused(t, &log)
	require.Len(t, pending.Calls, 3)
	assert.Equal(t, []bool{false, true, true}, []bool{pending.Calls[0].NeedsApproval, pending.Calls[1].NeedsApproval, pending.Calls[2].NeedsApproval})
	assert.JSONEq(t, `{"order":"o1","cents":500}`, pending.Calls[1].Arguments)
	provider.ReplyTools(ai.ToolResponse{Text: "One refund done.", Usage: usage(150, 10)})

	result, err := manager.ResumeTools(context.Background(), req, pending, []ai.ApprovalDecision{
		decide(pending.Calls[2], false, "Duplicate."), decide(pending.Calls[1], true, ""),
	})

	require.NoError(t, err)
	assert.Equal(t, "One refund done.", result.Text)
	assert.Equal(t, 2, result.Turns)
	assert.Equal(t, 3, result.ToolCalls)
	assert.Equal(t, *usage(250, 20), result.Usage)
	assert.Equal(t, []string{`c1 {"cents":1,"order":"o1"}`, `c2 {"cents":500,"order":"o1"}`}, log.ran())
	assert.Equal(t, []ai.ToolResult{
		{CallID: "c1", Output: "done c1"},
		{CallID: "c2", Output: "done c2"},
		{CallID: "c3", Output: "The call was not run: it was denied. Reason: Duplicate.", IsError: true},
	}, provider.ToolRequests()[1].Results)
}

func TestApprovalCanPauseAgainAndACallCannotRunTwice(t *testing.T) {
	var log ledger
	provider, manager, req, pending := paused(t, &log)
	provider.ReplyToolCalls(refund("c4"))
	all := []ai.ApprovalDecision{decide(pending.Calls[1], true, ""), decide(pending.Calls[2], true, "")}
	result, err := manager.ResumeTools(context.Background(), req, pending, all)
	require.NoError(t, err)
	require.NotNil(t, result.Pending)
	assert.Len(t, log.ran(), 3)

	// A decision for the earlier turn says nothing about the new call.
	_, err = manager.ResumeTools(context.Background(), req, store(t, result.Pending), all[:1])
	require.ErrorIs(t, err, ai.ErrApprovalMismatch)

	// After approval the model repeats an ID that already ran.
	provider.ReplyToolCalls(refund("c2"))
	again := store(t, result.Pending)
	_, err = manager.ResumeTools(context.Background(), req, again, []ai.ApprovalDecision{decide(again.Calls[0], true, "")})
	require.ErrorIs(t, err, ai.ErrInvalidProviderResponse)
	assert.Len(t, log.ran(), 4)
}

func TestApprovalDecisionsMustMatchExactly(t *testing.T) {
	var log ledger
	provider, manager, req, pending := paused(t, &log)
	c1, c2, c3 := pending.Calls[0], pending.Calls[1], pending.Calls[2]
	swapped := decide(c2, true, "")
	swapped.Fingerprint = c3.Fingerprint
	tests := map[string]struct {
		decisions []ai.ApprovalDecision
		want      error
	}{
		"none":               {nil, ai.ErrApprovalRequired},
		"one undecided":      {[]ai.ApprovalDecision{decide(c2, true, "")}, ai.ErrApprovalRequired},
		"repeated":           {[]ai.ApprovalDecision{decide(c2, true, ""), decide(c2, true, "")}, ai.ErrApprovalMismatch},
		"contradictory":      {[]ai.ApprovalDecision{decide(c2, false, ""), decide(c2, true, ""), decide(c3, true, "")}, ai.ErrApprovalMismatch},
		"unknown call":       {[]ai.ApprovalDecision{decide(c2, true, ""), {CallID: "c9", Fingerprint: c3.Fingerprint, Approve: true}}, ai.ErrApprovalMismatch},
		"needs no approval":  {[]ai.ApprovalDecision{decide(c1, true, ""), decide(c2, true, ""), decide(c3, true, "")}, ai.ErrApprovalMismatch},
		"other fingerprint":  {[]ai.ApprovalDecision{swapped, decide(c3, true, "")}, ai.ErrApprovalMismatch},
		"no fingerprint":     {[]ai.ApprovalDecision{{CallID: "c2", Approve: true}, decide(c3, true, "")}, ai.ErrApprovalMismatch},
		"reason is too long": {[]ai.ApprovalDecision{decide(c2, false, strings.Repeat("x", 1025)), decide(c3, true, "")}, ai.ErrApprovalMismatch},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := manager.ResumeTools(context.Background(), req, pending, tt.decisions)
			require.ErrorIs(t, err, tt.want)
		})
	}
	assert.Empty(t, log.ran())
	assert.Equal(t, 1, provider.RequestCount())
}

func TestResumeRejectsATamperedState(t *testing.T) {
	var log ledger
	provider, manager, req, pending := paused(t, &log)
	decisions := []ai.ApprovalDecision{decide(pending.Calls[1], true, ""), decide(pending.Calls[2], true, "")}
	tests := map[string]func(*ai.PendingRun){
		"arguments":       func(p *ai.PendingRun) { p.Calls[1].Arguments = `{"cents":50000,"order":"o1"}` },
		"tool name":       func(p *ai.PendingRun) { p.Calls[0].Name = "refund" },
		"approval flag":   func(p *ai.PendingRun) { p.Calls[1].NeedsApproval = false },
		"call removed":    func(p *ai.PendingRun) { p.Calls = p.Calls[:2] },
		"conversation":    func(p *ai.PendingRun) { p.State = append(p.State, ' ') },
		"turns":           func(p *ai.PendingRun) { p.Turns = 0 },
		"tokens":          func(p *ai.PendingRun) { p.TotalTokens = 0 },
		"elapsed":         func(p *ai.PendingRun) { p.ElapsedMS = -1000 },
		"used call IDs":   func(p *ai.PendingRun) { p.CallIDs = nil },
		"model":           func(p *ai.PendingRun) { p.Model = "other" },
		"digest":          func(p *ai.PendingRun) { p.Digest = "" },
		"unknown version": func(p *ai.PendingRun) { p.Version = 2 },
	}
	for name, tamper := range tests {
		t.Run(name, func(t *testing.T) {
			changed := store(t, pending)
			tamper(changed)
			_, err := manager.ResumeTools(context.Background(), req, changed, decisions)
			require.ErrorIs(t, err, ai.ErrInvalidToolState)
		})
	}
	_, err := manager.ResumeTools(context.Background(), req, nil, decisions)
	require.ErrorIs(t, err, ai.ErrInvalidToolState)
	assert.Empty(t, log.ran())
	assert.Equal(t, 1, provider.RequestCount())
}

func TestApprovalRequiresAStateKey(t *testing.T) {
	var log ledger
	provider, manager, req, pending := paused(t, &log)
	asked := provider.RequestCount()
	for name, key := range map[string][]byte{"missing": nil, "short": make([]byte, 31)} {
		t.Run(name, func(t *testing.T) {
			unkeyed := *req
			unkeyed.StateKey = key
			_, err := manager.RunTools(context.Background(), &unkeyed)
			require.ErrorIs(t, err, ai.ErrStateKeyRequired)
			_, err = manager.ResumeTools(context.Background(), &unkeyed, pending, nil)
			require.ErrorIs(t, err, ai.ErrStateKeyRequired)
		})
	}
	assert.Equal(t, asked, provider.RequestCount())
	assert.Empty(t, log.ran())
}

func TestResumeRejectsAnotherConfiguration(t *testing.T) {
	var log ledger
	_, manager, req, pending := paused(t, &log)
	decisions := []ai.ApprovalDecision{decide(pending.Calls[1], true, ""), decide(pending.Calls[2], true, "")}
	tests := map[string]func(*ai.LoopRequest){
		"key":               func(r *ai.LoopRequest) { r.StateKey = []byte("other-key-0123456789-0123456789-01") },
		"instructions":      func(r *ai.LoopRequest) { r.Instructions = "Be bold." },
		"effort":            func(r *ai.LoopRequest) { r.ReasoningEffort = "low" },
		"model":             func(r *ai.LoopRequest) { r.Model = "other" },
		"provider":          func(r *ai.LoopRequest) { r.Provider = "other" },
		"approval dropped":  func(r *ai.LoopRequest) { r.Tools[1].RequiresApproval = false },
		"tool removed":      func(r *ai.LoopRequest) { r.Tools = r.Tools[1:] },
		"parameters change": func(r *ai.LoopRequest) { r.Tools[1].Parameters = json.RawMessage(`{"type":"object"}`) },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			other := *req
			other.Tools = append([]ai.LoopTool(nil), req.Tools...)
			change(&other)
			_, err := manager.ResumeTools(context.Background(), &other, pending, decisions)
			require.ErrorIs(t, err, ai.ErrInvalidToolState)
		})
	}
	assert.Empty(t, log.ran())
}

func TestResumeKeepsTheLimitsOfTheWholeRun(t *testing.T) {
	var log ledger
	_, manager, req, pending := paused(t, &log)
	decisions := []ai.ApprovalDecision{decide(pending.Calls[1], true, ""), decide(pending.Calls[2], true, "")}

	turns := *req
	turns.Limits.MaxTurns = 1
	_, err := manager.ResumeTools(context.Background(), &turns, pending, decisions)
	requireLimit(t, err, ai.LoopLimitTurns)
	tokens := *req
	tokens.Limits.MaxTokens = 1100
	_, err = manager.ResumeTools(context.Background(), &tokens, pending, decisions)
	requireLimit(t, err, ai.LoopLimitTokens)
	assert.Empty(t, log.ran(), "no approved call may run when its result could not be read")
}

func TestResumeCountsTheTimeSpentBeforeThePause(t *testing.T) {
	var log ledger
	provider := aitest.NewProvider(t).ReplyToolCalls(aitest.ToolCall("c1", "lookup", `{"order":"o1","cents":1}`)).ReplyToolCalls(refund("c2"))
	manager := aitest.NewManager(t, provider)
	req := log.request(log.tool("lookup", false, func(context.Context, ai.ToolCall) (string, error) {
		time.Sleep(30 * time.Millisecond)
		return "found", nil
	}), log.tool("refund", true, nil))
	result, err := manager.RunTools(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, result.Pending)
	assert.GreaterOrEqual(t, result.Pending.ElapsedMS, int64(30))

	req.Limits.MaxDuration = 20 * time.Millisecond
	_, err = manager.ResumeTools(context.Background(), req, result.Pending, []ai.ApprovalDecision{decide(result.Pending.Calls[0], true, "")})
	requireLimit(t, err, ai.LoopLimitDuration)
	assert.Len(t, log.ran(), 1)
}
