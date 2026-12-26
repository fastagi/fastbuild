package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
	"github.com/fastagi/fastbuild/api/internal/capabilities/ai/aitest"
)

const refundSchema = `{"type":"object","properties":{"order":{"type":"string"},"cents":{"type":"integer","minimum":1}},"required":["order","cents"],"additionalProperties":false}`

// ledger holds the tools of these tests and records what really ran.
type ledger struct {
	mu       sync.Mutex // a tool that ignores its timeout is still running when the test reads
	calls    []string
	failures []error
}

func (l *ledger) tool(name string, approval bool, run func(context.Context, ai.ToolCall) (string, error)) ai.LoopTool {
	return ai.LoopTool{
		Tool:             ai.Tool{Name: name, Description: name, Parameters: json.RawMessage(refundSchema)},
		RequiresApproval: approval,
		Run: func(ctx context.Context, call ai.ToolCall) (string, error) {
			l.mu.Lock()
			l.calls = append(l.calls, call.ID+" "+string(call.Arguments))
			l.mu.Unlock()
			if run == nil {
				return "done " + call.ID, nil
			}
			return run(ctx, call)
		},
	}
}

func (l *ledger) ran() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.calls...)
}

func (l *ledger) request(tools ...ai.LoopTool) *ai.LoopRequest {
	return &ai.LoopRequest{
		Input: "Refund o1", Instructions: "Be careful.", Tools: tools, StateKey: []byte("state-key-0123456789-0123456789-01"),
		OnToolError: func(_ context.Context, _ ai.ToolCall, err error) { l.failures = append(l.failures, err) },
	}
}

func refund(id string) ai.ToolCall {
	return aitest.ToolCall(id, "refund", `{"order":"o1","cents":500}`)
}

func usage(input, output int64) *ai.TokenUsage {
	return &ai.TokenUsage{InputTokens: input, OutputTokens: output, TotalTokens: input + output}
}

func requireLimit(t *testing.T, err error, limit string) {
	t.Helper()
	var reached *ai.LoopLimitError
	require.ErrorAs(t, err, &reached)
	require.ErrorIs(t, err, ai.ErrLoopLimit)
	assert.Equal(t, limit, reached.Limit)
}

func TestRunToolsLoopsUntilTheModelAnswers(t *testing.T) {
	provider := aitest.NewProvider(t).
		ReplyTools(ai.ToolResponse{Calls: []ai.ToolCall{refund("c1"), refund("c2")}, Usage: usage(10, 5)}).
		ReplyTools(ai.ToolResponse{Calls: []ai.ToolCall{refund("c3")}, Usage: usage(20, 5)}).
		ReplyTools(ai.ToolResponse{Text: "Refunded.", Usage: usage(30, 5)})
	var log ledger

	result, err := aitest.NewManager(t, provider).RunTools(context.Background(), log.request(log.tool("refund", false, nil)))

	require.NoError(t, err)
	assert.Equal(t, "Refunded.", result.Text)
	assert.Nil(t, result.Pending)
	assert.Equal(t, 3, result.Turns)
	assert.Equal(t, 3, result.ToolCalls)
	assert.Equal(t, *usage(60, 15), result.Usage)
	assert.Equal(t, aitest.Model, result.Model)
	assert.Len(t, log.ran(), 3)
	assert.Equal(t, `c1 {"cents":500,"order":"o1"}`, log.ran()[0])
	turns := provider.ToolRequests()
	require.Len(t, turns, 3)
	assert.Equal(t, "Refund o1", turns[0].Input)
	assert.Empty(t, turns[1].Input)
	assert.Equal(t, "Be careful.", turns[2].Instructions)
	assert.Equal(t, []ai.ToolResult{{CallID: "c1", Output: "done c1"}, {CallID: "c2", Output: "done c2"}}, turns[1].Results)
	provider.AssertScriptConsumed()
}

func TestRunToolsChecksArgumentsBeforeRunning(t *testing.T) {
	for name, arguments := range map[string]string{
		"wrong type":          `{"order":"o1","cents":"500"}`,
		"missing":             `{"order":"o1"}`,
		"below minimum":       `{"order":"o1","cents":0}`,
		"undeclared property": `{"order":"o1","cents":5,"admin":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			provider := aitest.NewProvider(t).
				ReplyToolCalls(aitest.ToolCall("c1", "refund", arguments)).
				ReplyTools(ai.ToolResponse{Text: "Sorry."})
			var log ledger

			// The tool needs approval, but a call that can never run asks for none.
			result, err := aitest.NewManager(t, provider).RunTools(context.Background(), log.request(log.tool("refund", true, nil)))

			require.NoError(t, err)
			assert.Nil(t, result.Pending)
			assert.Empty(t, log.ran())
			assert.Len(t, log.failures, 1)
			sent := provider.ToolRequests()[1].Results[0]
			assert.True(t, sent.IsError)
			assert.Contains(t, sent.Output, "The call was not run: arguments")
		})
	}
}

func TestRunToolsGivesTheToolTheValueThatWasChecked(t *testing.T) {
	provider := aitest.NewProvider(t).
		ReplyToolCalls(aitest.ToolCall("c1", "refund", `{"cents":1,"order":"o1","cents":500}`)).
		ReplyTools(ai.ToolResponse{Text: "ok"})
	var log ledger
	_, err := aitest.NewManager(t, provider).RunTools(context.Background(), log.request(log.tool("refund", false, nil)))
	require.NoError(t, err)
	assert.Equal(t, []string{`c1 {"cents":500,"order":"o1"}`}, log.ran())
}

func TestRunToolsReportsFailuresWithoutInternals(t *testing.T) {
	private := errors.New("pq: password authentication failed for user app")
	stuck := make(chan struct{})
	defer close(stuck)
	tests := []struct {
		name string
		run  func(context.Context, ai.ToolCall) (string, error)
		want string
	}{
		{"private error", func(context.Context, ai.ToolCall) (string, error) { return "partial", private }, "The tool failed."},
		{"public error", func(context.Context, ai.ToolCall) (string, error) {
			return "", fmt.Errorf("lookup: %w", &ai.ToolError{Message: "Order not found."})
		}, "Order not found."},
		{"panic", func(context.Context, ai.ToolCall) (string, error) { panic(private) }, "The tool failed."},
		{"goroutine exit", func(context.Context, ai.ToolCall) (string, error) { runtime.Goexit(); return "", nil }, "The tool failed."},
		{"timeout honored", func(ctx context.Context, _ ai.ToolCall) (string, error) {
			<-ctx.Done()
			return "", fmt.Errorf("%w: %w", private, ctx.Err())
		}, "The tool did not finish in time. It may still have taken effect."},
		{"timeout ignored", func(context.Context, ai.ToolCall) (string, error) { <-stuck; return "", nil }, "The tool did not finish in time. It may still have taken effect."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := aitest.NewProvider(t).ReplyToolCalls(refund("c1")).ReplyTools(ai.ToolResponse{Text: "Sorry."})
			var log ledger
			tool := log.tool("refund", false, tt.run)
			tool.Timeout = 50 * time.Millisecond

			result, err := aitest.NewManager(t, provider).RunTools(context.Background(), log.request(tool))

			require.NoError(t, err)
			assert.Equal(t, "Sorry.", result.Text)
			assert.Equal(t, []ai.ToolResult{{CallID: "c1", Output: tt.want, IsError: true}}, provider.ToolRequests()[1].Results)
			assert.Len(t, log.failures, 1)
		})
	}
}

func TestRunToolsCutsLongResults(t *testing.T) {
	provider := aitest.NewProvider(t).ReplyToolCalls(refund("c1")).ReplyTools(ai.ToolResponse{Text: "ok"})
	var log ledger
	req := log.request(log.tool("refund", false, func(context.Context, ai.ToolCall) (string, error) {
		return "\xff" + strings.Repeat("é", 100), nil
	}))
	req.Limits.MaxResultBytes = 50
	_, err := aitest.NewManager(t, provider).RunTools(context.Background(), req)
	require.NoError(t, err)
	output := provider.ToolRequests()[1].Results[0].Output
	assert.LessOrEqual(t, len(output), 50)
	assert.Equal(t, strings.ToValidUTF8(output, "?"), output)
	assert.True(t, strings.HasSuffix(output, "\n[truncated]"))
}

func TestRunToolsStopsAtItsLimitsBeforeToolsRun(t *testing.T) {
	tests := []struct {
		name   string
		limits ai.LoopLimits
		reply  ai.ToolResponse
		limit  string
	}{
		{"turns", ai.LoopLimits{MaxTurns: 1}, ai.ToolResponse{Calls: []ai.ToolCall{refund("c1")}}, ai.LoopLimitTurns},
		{"tool calls", ai.LoopLimits{MaxToolCalls: 1}, ai.ToolResponse{Calls: []ai.ToolCall{refund("c1"), refund("c2")}}, ai.LoopLimitToolCalls},
		{"tokens", ai.LoopLimits{MaxTokens: 5000}, ai.ToolResponse{Calls: []ai.ToolCall{refund("c1")}, Usage: usage(2000, 500)}, ai.LoopLimitTokens},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := aitest.NewProvider(t).ReplyTools(tt.reply)
			var log ledger
			// Approval must not be asked for a call the limits already rule out.
			req := log.request(log.tool("refund", true, nil))
			req.Limits = tt.limits

			result, err := aitest.NewManager(t, provider).RunTools(context.Background(), req)

			requireLimit(t, err, tt.limit)
			assert.Empty(t, log.ran())
			require.NotNil(t, result)
			assert.Nil(t, result.Pending)
			assert.Equal(t, 1, result.Turns)
			assert.Positive(t, result.Usage.TotalTokens)
		})
	}
}

func TestRunToolsCapsEachTurnToTheTokenBudget(t *testing.T) {
	provider := aitest.NewProvider(t).
		ReplyTools(ai.ToolResponse{Calls: []ai.ToolCall{refund("c1")}, Usage: usage(1000, 500)}).
		ReplyTools(ai.ToolResponse{Text: "ok", Usage: usage(1200, 100)})
	var log ledger
	req := log.request(log.tool("refund", false, nil))
	req.MaxOutputTokens = 4000
	req.Limits.MaxTokens = 5000
	_, err := aitest.NewManager(t, provider).RunTools(context.Background(), req)
	require.NoError(t, err)
	turns := provider.ToolRequests()
	assert.Equal(t, 4000, turns[0].MaxOutputTokens)
	// 5000 less the 1500 used and the 1000 input tokens that are sent again.
	assert.Equal(t, 2500, turns[1].MaxOutputTokens)
}

func TestRunToolsNeedsUsageToEnforceTheTokenLimit(t *testing.T) {
	provider := aitest.NewProvider(t, aitest.WithoutUsage()).ReplyToolCalls(refund("c1"))
	var log ledger
	_, err := aitest.NewManager(t, provider).RunTools(context.Background(), log.request(log.tool("refund", false, nil)))
	require.ErrorIs(t, err, ai.ErrUsageUnavailable)
	assert.Empty(t, log.ran())
}

func TestRunToolsBoundsTotalTime(t *testing.T) {
	t.Run("stuck provider", func(t *testing.T) {
		provider := aitest.NewProvider(t).HangTools()
		var log ledger
		req := log.request(log.tool("refund", false, nil))
		req.Limits.MaxDuration = 50 * time.Millisecond
		result, err := aitest.NewManager(t, provider).RunTools(context.Background(), req)
		requireLimit(t, err, ai.LoopLimitDuration)
		assert.Equal(t, 1, result.Turns)
	})
	t.Run("slow tool", func(t *testing.T) {
		provider := aitest.NewProvider(t).ReplyToolCalls(refund("c1"), refund("c2"))
		var log ledger
		req := log.request(log.tool("refund", false, func(ctx context.Context, _ ai.ToolCall) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}))
		req.Limits.MaxDuration = 50 * time.Millisecond
		_, err := aitest.NewManager(t, provider).RunTools(context.Background(), req)
		requireLimit(t, err, ai.LoopLimitDuration)
		assert.Len(t, log.ran(), 1, "the second call must not start after the deadline")
	})
}

func TestRunToolsStopsWhenTheCallerCancels(t *testing.T) {
	provider := aitest.NewProvider(t).ReplyToolCalls(refund("c1"), refund("c2"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var log ledger
	_, err := aitest.NewManager(t, provider).RunTools(ctx, log.request(log.tool("refund", false, func(context.Context, ai.ToolCall) (string, error) {
		cancel()
		return "done", nil
	})))
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, ai.ErrLoopLimit)
	assert.Len(t, log.ran(), 1)
}

func TestRunToolsRefusesUnsafeProviderOutput(t *testing.T) {
	var log ledger
	reused := aitest.NewProvider(t).ReplyToolCalls(refund("c1")).ReplyToolCalls(refund("c1"))
	_, err := aitest.NewManager(t, reused).RunTools(context.Background(), log.request(log.tool("refund", false, nil)))
	require.ErrorIs(t, err, ai.ErrInvalidProviderResponse)
	assert.Len(t, log.ran(), 1, "a reused call ID must not run again")

	unknown := aitest.NewProvider(t).ReplyToolCalls(aitest.ToolCall("c1", "drop_tables", `{}`))
	_, err = aitest.NewManager(t, unknown).RunTools(context.Background(), log.request(log.tool("refund", false, nil)))
	require.ErrorIs(t, err, ai.ErrInvalidProviderResponse)

	failing := aitest.NewProvider(t).FailTools(ai.ErrRefused)
	_, err = aitest.NewManager(t, failing).RunTools(context.Background(), log.request(log.tool("refund", false, nil)))
	require.ErrorIs(t, err, ai.ErrRefused)
}

func TestRunToolsValidatesTheRequestBeforeCallingTheProvider(t *testing.T) {
	var log ledger
	valid := func() *ai.LoopRequest { return log.request(log.tool("refund", false, nil)) }
	tests := []struct {
		name   string
		change func(*ai.LoopRequest)
		want   error
	}{
		{"no input", func(r *ai.LoopRequest) { r.Input = " " }, ai.ErrInputRequired},
		{"no tools", func(r *ai.LoopRequest) { r.Tools = nil }, ai.ErrToolsRequired},
		{"no function", func(r *ai.LoopRequest) { r.Tools[0].Run = nil }, ai.ErrInvalidTool},
		{"repeated tool", func(r *ai.LoopRequest) { r.Tools = append(r.Tools, r.Tools[0]) }, ai.ErrInvalidTool},
		{"negative timeout", func(r *ai.LoopRequest) { r.Tools[0].Timeout = -1 }, ai.ErrInvalidTool},
		{"unsupported schema", func(r *ai.LoopRequest) { r.Tools[0].Parameters = json.RawMessage(`{"not":{}}`) }, ai.ErrInvalidTool},
		{"turns", func(r *ai.LoopRequest) { r.Limits.MaxTurns = 65 }, ai.ErrInvalidLoopLimits},
		{"tool calls", func(r *ai.LoopRequest) { r.Limits.MaxToolCalls = -1 }, ai.ErrInvalidLoopLimits},
		{"duration", func(r *ai.LoopRequest) { r.Limits.MaxDuration = 2 * time.Hour }, ai.ErrInvalidLoopLimits},
		{"tool timeout", func(r *ai.LoopRequest) { r.Limits.ToolTimeout = time.Hour }, ai.ErrInvalidLoopLimits},
		{"tokens", func(r *ai.LoopRequest) { r.Limits.MaxTokens = 10 }, ai.ErrInvalidLoopLimits},
		{"result bytes", func(r *ai.LoopRequest) { r.Limits.MaxResultBytes = 1 }, ai.ErrInvalidLoopLimits},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := aitest.NewProvider(t)
			req := valid()
			tt.change(req)
			_, err := aitest.NewManager(t, provider).RunTools(context.Background(), req)
			require.ErrorIs(t, err, tt.want)
			provider.AssertNoRequests()
		})
	}
	_, err := ai.NewManager(ai.Config{}).RunTools(context.Background(), valid())
	require.ErrorIs(t, err, ai.ErrDisabled)
}
