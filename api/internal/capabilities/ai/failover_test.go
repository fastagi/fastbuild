package ai_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
	"github.com/fastagi/fastbuild/api/internal/capabilities/ai/aitest"
	"github.com/fastagi/fastbuild/api/pkg/clocktest"
)

var (
	toBackup           = []ai.Target{{Provider: "backup", Model: "backup-model"}}
	errProviderTimeout = fmt.Errorf("%w: %w", ai.ErrProviderRequestFailed, context.DeadlineExceeded)
)

func pair(t *testing.T) (primary, backup *aitest.Provider, manager *ai.Manager) {
	t.Helper()
	primary, backup = aitest.NewProvider(t), aitest.NewProvider(t, aitest.WithName("backup"))
	return primary, backup, aitest.NewManager(t, primary, backup)
}

func ask(input string) *ai.TextRequest {
	return &ai.TextRequest{Input: input, Fallbacks: toBackup}
}

func TestTemporaryFailuresFailOver(t *testing.T) {
	for name, tt := range map[string]struct {
		err     error
		outcome string
	}{
		"408":         {aitest.Status(http.StatusRequestTimeout), "timeout"},
		"429":         {aitest.Status(http.StatusTooManyRequests), "rate_limited"},
		"500":         {aitest.Status(http.StatusInternalServerError), "unavailable"},
		"503":         {aitest.Status(http.StatusServiceUnavailable), "unavailable"},
		"529":         {aitest.Status(529), "unavailable"},
		"error event": {&ai.ProviderError{Provider: "fake", Retryable: true}, "unavailable"},
		"connection":  {aitest.Unreachable(), "unreachable"},
		"timeout":     {errProviderTimeout, "timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			primary, backup, manager := pair(t)
			primary.FailText(tt.err)
			backup.ReplyText("answer")

			resp, err := manager.GenerateText(context.Background(), ask("question"))

			require.NoError(t, err)
			assert.Equal(t, "answer", resp.Text)
			assert.Equal(t, "backup", resp.Provider)
			assert.Equal(t, "backup-model", resp.Model)
			aitest.AssertAttempts(t, resp.Attempts, "fake/fake-model "+tt.outcome, "backup/backup-model answered")
			assert.Equal(t, "question", backup.TextRequests()[0].Input)
			assert.Empty(t, backup.TextRequests()[0].Fallbacks)
		})
	}
}

func TestPermanentFailuresDoNotFailOver(t *testing.T) {
	for name, failure := range map[string]error{
		"400":              aitest.Status(http.StatusBadRequest),
		"401":              aitest.Status(http.StatusUnauthorized),
		"403":              aitest.Status(http.StatusForbidden),
		"404":              aitest.Status(http.StatusNotFound),
		"409":              aitest.Status(http.StatusConflict),
		"413":              aitest.Status(http.StatusRequestEntityTooLarge),
		"422":              aitest.Status(http.StatusUnprocessableEntity),
		"failed response":  &ai.ProviderError{Provider: "fake"},
		"refusal":          ai.ErrRefused,
		"schema":           ai.ErrOutputMismatch,
		"invalid response": ai.ErrInvalidProviderResponse,
		"too large":        ai.ErrProviderResponseTooLarge,
		"canceled":         fmt.Errorf("%w: %w", ai.ErrProviderRequestFailed, context.Canceled),
	} {
		t.Run(name, func(t *testing.T) {
			primary, backup, manager := pair(t)
			primary.FailText(failure)
			_, err := manager.GenerateText(context.Background(), ask("question"))
			assert.Equal(t, failure, err, "a single attempt returns the provider's error as it is")
			backup.AssertNoRequests()
		})
	}
}

func TestFailoverStopsWithTheCaller(t *testing.T) {
	t.Run("deadline", func(t *testing.T) {
		primary, backup, manager := pair(t)
		primary.HangText()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := manager.GenerateText(ctx, ask("question"))
		require.ErrorIs(t, err, context.DeadlineExceeded)
		backup.AssertNoRequests()
	})
	t.Run("cancellation", func(t *testing.T) {
		primary, backup, manager := pair(t)
		primary.HangText()
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(20*time.Millisecond, cancel)
		_, err := manager.GenerateText(ctx, ask("question"))
		require.ErrorIs(t, err, context.Canceled)
		backup.AssertNoRequests()
	})
	t.Run("already ended", func(t *testing.T) {
		primary, backup, manager := pair(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := manager.GenerateText(ctx, ask("question"))
		require.ErrorIs(t, err, context.Canceled)
		primary.AssertNoRequests()
		backup.AssertNoRequests()
	})
}

func TestFailoverTimeoutBoundsTheWholeCall(t *testing.T) {
	primary, backup := aitest.NewProvider(t).HangText(), aitest.NewProvider(t, aitest.WithName("backup"))
	manager := ai.NewManager(ai.Config{Enabled: true, DefaultProvider: "fake", DefaultModel: "m", FailoverTimeout: 20 * time.Millisecond})
	require.NoError(t, manager.RegisterProvider(primary))
	require.NoError(t, manager.RegisterProvider(backup))

	_, err := manager.GenerateText(context.Background(), ask("question"))

	require.ErrorIs(t, err, context.DeadlineExceeded)
	backup.AssertNoRequests()
}

func TestExhaustedFailoverReportsEveryAttempt(t *testing.T) {
	primary, backup, manager := pair(t)
	primary.FailText(aitest.Status(503))
	backup.FailText(aitest.Status(401))

	_, err := manager.GenerateText(context.Background(), ask("question"))

	var failover *ai.FailoverError
	require.ErrorAs(t, err, &failover)
	aitest.AssertAttempts(t, failover.Attempts, "fake/fake-model unavailable", "backup/backup-model failed")
	assert.Equal(t, 503, failover.Attempts[0].StatusCode)
	var last *ai.ProviderError
	require.ErrorAs(t, err, &last)
	assert.Equal(t, 401, last.StatusCode)
	assert.ErrorIs(t, err, ai.ErrProviderRequestFailed)
}

func TestFallbackSelection(t *testing.T) {
	setup := func(t *testing.T) (primary, backup *aitest.Provider, manager *ai.Manager) {
		primary, backup = aitest.NewProvider(t), aitest.NewProvider(t, aitest.WithName("backup"))
		primary.AlwaysFailText(aitest.Status(503))
		backup.AlwaysReplyText("answer")
		manager = ai.NewManager(ai.Config{Enabled: true, DefaultProvider: "fake", DefaultModel: "m", Fallbacks: toBackup})
		require.NoError(t, manager.RegisterProvider(primary))
		require.NoError(t, manager.RegisterProvider(backup))
		return primary, backup, manager
	}
	for name, tt := range map[string]struct {
		req      ai.TextRequest
		failover bool
	}{
		"default target":           {ai.TextRequest{Input: "q"}, true},
		"default target by name":   {ai.TextRequest{Input: "q", Provider: "Fake", Model: "m"}, true},
		"another model":            {ai.TextRequest{Input: "q", Model: "other"}, false},
		"another model, own list":  {ai.TextRequest{Input: "q", Model: "other", Fallbacks: toBackup}, true},
		"turned off by empty list": {ai.TextRequest{Input: "q", Fallbacks: []ai.Target{}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			_, backup, manager := setup(t)
			resp, err := manager.GenerateText(context.Background(), &tt.req)
			if tt.failover {
				require.NoError(t, err)
				assert.Len(t, resp.Attempts, 2)
				return
			}
			require.Error(t, err)
			backup.AssertNoRequests()
		})
	}

	t.Run("off unless configured", func(t *testing.T) {
		primary, backup, manager := pair(t)
		primary.FailText(aitest.Status(503)).ReplyText("ok")
		_, err := manager.GenerateText(context.Background(), &ai.TextRequest{Input: "q"})
		require.Error(t, err)
		resp, err := manager.GenerateText(context.Background(), &ai.TextRequest{Input: "q"})
		require.NoError(t, err)
		assert.Nil(t, resp.Attempts)
		backup.AssertNoRequests()
	})
}

func TestInvalidFallbacksAreReportedBeforeAnyCall(t *testing.T) {
	for name, fallbacks := range map[string][]ai.Target{
		"no model":       {{Provider: "backup"}},
		"no provider":    {{Model: "m"}},
		"not registered": {{Provider: "missing", Model: "m"}},
		"the primary":    {{Provider: "fake", Model: aitest.Model}},
		"repeated":       {toBackup[0], toBackup[0]},
		"too many":       {{"backup", "1"}, {"backup", "2"}, {"backup", "3"}, {"backup", "4"}},
	} {
		t.Run(name, func(t *testing.T) {
			primary, backup, manager := pair(t)
			_, err := manager.GenerateText(context.Background(), &ai.TextRequest{Input: "q", Fallbacks: fallbacks})
			require.ErrorIs(t, err, ai.ErrInvalidFallback)
			_, err = manager.GenerateTextStream(context.Background(), &ai.TextRequest{Input: "q", Fallbacks: fallbacks})
			require.ErrorIs(t, err, ai.ErrInvalidFallback)
			primary.AssertNoRequests()
			backup.AssertNoRequests()
		})
	}
}

func TestRetryAfterIsHonoredOnceWithinTheCallersDeadline(t *testing.T) {
	const wait = 30 * time.Millisecond
	fail := func(primary, backup *aitest.Provider, retryAfter time.Duration) {
		primary.FailText(aitest.RateLimited(retryAfter))
		backup.FailText(aitest.Status(503))
	}
	within := func(t *testing.T, d time.Duration) context.Context {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		t.Cleanup(cancel)
		return ctx
	}
	t.Run("fits", func(t *testing.T) {
		primary, backup, manager := pair(t)
		fail(primary, backup, wait)
		primary.ReplyText("later")
		started := time.Now()
		resp, err := manager.GenerateText(within(t, 5*time.Second), ask("q"))
		require.NoError(t, err)
		assert.GreaterOrEqual(t, time.Since(started), wait)
		aitest.AssertAttempts(t, resp.Attempts, "fake/fake-model rate_limited", "backup/backup-model unavailable", "fake/fake-model answered")
	})
	t.Run("only once", func(t *testing.T) {
		primary, backup, manager := pair(t)
		fail(primary, backup, wait)
		primary.FailText(aitest.RateLimited(wait))
		_, err := manager.GenerateText(within(t, 5*time.Second), ask("q"))
		var failover *ai.FailoverError
		require.ErrorAs(t, err, &failover)
		assert.Len(t, failover.Attempts, 3)
	})
	t.Run("canceled while waiting", func(t *testing.T) {
		primary, backup, manager := pair(t)
		fail(primary, backup, 5*time.Second)
		ctx, cancel := context.WithCancel(within(t, time.Minute))
		time.AfterFunc(20*time.Millisecond, cancel)
		_, err := manager.GenerateText(ctx, ask("q"))
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, primary.RequestCount())
	})
	for name, tt := range map[string]struct {
		ctx        func(*testing.T) context.Context
		retryAfter time.Duration
	}{
		"no caller deadline":  {func(*testing.T) context.Context { return context.Background() }, wait},
		"past the deadline":   {func(t *testing.T) context.Context { return within(t, time.Second) }, 2 * time.Second},
		"longer than the cap": {func(t *testing.T) context.Context { return within(t, time.Hour) }, time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			primary, backup, manager := pair(t)
			fail(primary, backup, tt.retryAfter)
			started := time.Now()
			_, err := manager.GenerateText(tt.ctx(t), ask("q"))
			require.Error(t, err)
			assert.Less(t, time.Since(started), time.Second)
			assert.Equal(t, 1, primary.RequestCount())
		})
	}
}

func TestCircuitSkipsAProviderThatIsDown(t *testing.T) {
	primary, backup, manager := pair(t)
	clock := clocktest.New()
	manager.SetClock(clock.Now)
	backup.AlwaysReplyText("answer")
	outcome := func() string {
		t.Helper()
		resp, err := manager.GenerateText(context.Background(), ask("q"))
		require.NoError(t, err)
		return string(resp.Attempts[0].Outcome)
	}

	for range 5 {
		primary.FailText(aitest.Status(503))
		assert.Equal(t, "unavailable", outcome())
	}
	assert.Equal(t, "circuit_open", outcome())
	assert.Equal(t, 5, primary.RequestCount())

	// Without another target to prefer, the open circuit changes nothing.
	primary.ReplyText("direct")
	_, err := manager.GenerateText(context.Background(), &ai.TextRequest{Input: "q"})
	require.NoError(t, err)
	assert.Equal(t, "circuit_open", outcome())

	clock.Advance(30 * time.Second)
	primary.FailText(aitest.Status(503))
	assert.Equal(t, "unavailable", outcome(), "one call probes after the cooldown")
	assert.Equal(t, "circuit_open", outcome())

	clock.Advance(30 * time.Second)
	primary.ReplyText("back").FailText(aitest.Status(503))
	assert.Equal(t, "answered", outcome())
	assert.Equal(t, "unavailable", outcome(), "an answer closes the circuit and resets the count")
}

func TestCircuitIgnoresRateLimitsAndTriesOneProviderWhenAllAreDown(t *testing.T) {
	primary, backup, manager := pair(t)
	clock := clocktest.New()
	manager.SetClock(clock.Now)
	backup.AlwaysReplyText("answer")
	for range 10 {
		primary.FailText(aitest.Status(429))
		resp, err := manager.GenerateText(context.Background(), ask("q"))
		require.NoError(t, err)
		require.Equal(t, ai.AttemptRateLimited, resp.Attempts[0].Outcome)
	}

	backup.AlwaysFailText(aitest.Status(503))
	for range 5 {
		clock.Advance(time.Second)
		primary.FailText(aitest.Status(503))
		_, err := manager.GenerateText(context.Background(), ask("q"))
		require.Error(t, err)
	}
	primary.ReplyText("back")
	resp, err := manager.GenerateText(context.Background(), ask("q"))
	require.NoError(t, err)
	aitest.AssertAttempts(t, resp.Attempts, "fake/fake-model circuit_open", "backup/backup-model circuit_open", "fake/fake-model answered")
}

func collectStream(t *testing.T, manager *ai.Manager, ctx context.Context) (string, ai.StreamChunk) {
	t.Helper()
	chunks, err := manager.GenerateTextStream(ctx, ask("q"))
	require.NoError(t, err)
	var text string
	var last ai.StreamChunk
	for chunk := range chunks {
		text += chunk.Delta
		last = chunk
	}
	return text, last
}

func TestStreamFailsOverBeforeItsFirstOutput(t *testing.T) {
	for name, script := range map[string]func(*aitest.Provider){
		"rejected request":  func(p *aitest.Provider) { p.FailStream(aitest.Status(503)) },
		"error event first": func(p *aitest.Provider) { p.ReplyStream(aitest.StreamError(aitest.Status(503))) },
		"empty delta first": func(p *aitest.Provider) {
			p.ReplyStream(aitest.Delta(""), aitest.StreamError(aitest.Status(503)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			primary, backup, manager := pair(t)
			script(primary)
			backup.ReplyStream(aitest.TextStream("Hel", "lo")...)
			text, last := collectStream(t, manager, context.Background())
			assert.Equal(t, "Hello", text)
			require.Equal(t, ai.StreamEventCompleted, last.Kind)
			assert.Equal(t, "backup", last.Completion.Provider)
			assert.Equal(t, "backup-model", last.Completion.Model)
			aitest.AssertAttempts(t, last.Completion.Attempts, "fake/fake-model unavailable", "backup/backup-model answered")
		})
	}
}

func TestStreamDoesNotFailOver(t *testing.T) {
	t.Run("after its first output", func(t *testing.T) {
		primary, backup, manager := pair(t)
		primary.ReplyStream(aitest.Delta("par"), aitest.StreamError(aitest.Status(503)))
		text, last := collectStream(t, manager, context.Background())
		assert.Equal(t, "par", text)
		assert.Equal(t, aitest.Status(503), last.Err)
		backup.AssertNoRequests()
	})
	t.Run("on a permanent error event", func(t *testing.T) {
		primary, backup, manager := pair(t)
		primary.ReplyStream(aitest.StreamError(ai.ErrInvalidProviderResponse))
		_, last := collectStream(t, manager, context.Background())
		require.ErrorIs(t, last.Err, ai.ErrInvalidProviderResponse)
		backup.AssertNoRequests()
	})
	t.Run("on a refusal", func(t *testing.T) {
		primary, backup, manager := pair(t)
		primary.ReplyStream(aitest.Incomplete(ai.FinishReasonRefusal))
		_, last := collectStream(t, manager, context.Background())
		assert.Equal(t, ai.FinishReasonRefusal, last.Completion.FinishReason)
		aitest.AssertAttempts(t, last.Completion.Attempts, "fake/fake-model answered")
		backup.AssertNoRequests()
	})
	t.Run("on a rejected request", func(t *testing.T) {
		primary, backup, manager := pair(t)
		primary.FailStream(aitest.Status(400))
		_, err := manager.GenerateTextStream(context.Background(), ask("q"))
		assert.Equal(t, aitest.Status(400), err)
		backup.AssertNoRequests()
	})
	t.Run("when the caller cancels", func(t *testing.T) {
		primary, backup, manager := pair(t)
		live := primary.ReplyLiveStream()
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(20*time.Millisecond, cancel)
		_, last := collectStream(t, manager, ctx)
		require.ErrorIs(t, last.Err, context.Canceled)
		<-live.Stopped()
		backup.AssertNoRequests()
	})
	t.Run("when the caller's deadline passes", func(t *testing.T) {
		primary, backup, manager := pair(t)
		primary.HangStream()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := manager.GenerateTextStream(ctx, ask("q"))
		require.ErrorIs(t, err, context.DeadlineExceeded)
		backup.AssertNoRequests()
	})
}

func TestStreamReportsExhaustedFailover(t *testing.T) {
	primary, backup, manager := pair(t)
	primary.ReplyStream(aitest.StreamError(aitest.Status(503)))
	backup.FailStream(aitest.Unreachable())
	_, last := collectStream(t, manager, context.Background())
	var failover *ai.FailoverError
	require.ErrorAs(t, last.Err, &failover)
	assert.Equal(t, ai.StreamEventError, last.Kind)
	aitest.AssertAttempts(t, failover.Attempts, "fake/fake-model unavailable", "backup/backup-model unreachable")
}

func TestAbandonedFailoverStreamEndsWithItsContext(t *testing.T) {
	primary, _, manager := pair(t)
	live := primary.ReplyLiveStream()
	ctx, cancel := context.WithCancel(context.Background())
	chunks, err := manager.GenerateTextStream(ctx, ask("q"))
	require.NoError(t, err)
	go func() {
		for live.Send(aitest.Delta("x")) { // more than any buffer holds, and nobody reads
		}
	}()
	time.Sleep(10 * time.Millisecond)
	cancel()
	<-live.Stopped()
	require.Eventually(t, func() bool {
		for {
			select {
			case _, open := <-chunks:
				if !open {
					return true
				}
			default:
				return false
			}
		}
	}, time.Second, time.Millisecond)
}

func TestToolLoopFailsOverOnItsFirstTurnOnly(t *testing.T) {
	primary, backup, manager := pair(t)
	primary.FailTools(aitest.Status(529))
	backup.ReplyToolCalls(refund("c1")).ReplyToolCalls(refund("c2")).FailTools(aitest.Status(503))
	var log ledger
	req := log.request(log.tool("refund", false, nil))
	req.Fallbacks = toBackup

	result, err := manager.RunTools(context.Background(), req)

	assert.Equal(t, aitest.Status(503), err, "a later outage ends the run")
	assert.Len(t, log.ran(), 2)
	assert.Equal(t, "backup", result.Provider)
	assert.Equal(t, 3, result.Turns)
	aitest.AssertAttempts(t, result.Attempts, "fake/fake-model unavailable", "backup/backup-model answered")
	assert.Equal(t, 1, primary.RequestCount())
	for _, turn := range backup.ToolRequests() {
		assert.Equal(t, "backup-model", turn.Model)
	}
}

func TestResumedRunStaysOnTheProviderThatAnswered(t *testing.T) {
	primary, backup, manager := pair(t)
	primary.FailTools(aitest.Status(503))
	backup.ReplyToolCalls(refund("c1")).ReplyToolCalls(refund("c2")).ReplyTools(ai.ToolResponse{Text: "Refunded."})
	var log ledger
	req := log.request(log.tool("refund", true, nil))
	req.Provider, req.Model, req.Fallbacks = "fake", aitest.Model, toBackup
	approve := func(pending *ai.PendingRun) []ai.ApprovalDecision {
		return []ai.ApprovalDecision{{CallID: pending.Calls[0].ID, Fingerprint: pending.Calls[0].Fingerprint, Approve: true}}
	}

	result, err := manager.RunTools(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, result.Pending)
	first := *result.Pending
	assert.Equal(t, "backup", first.Provider)

	other := *req
	other.Model = "neither"
	_, err = manager.ResumeTools(context.Background(), &other, &first, approve(&first))
	require.ErrorIs(t, err, ai.ErrInvalidToolState)

	// The original request, without fallbacks, still resumes on the backup, twice.
	req.Fallbacks = nil
	result, err = manager.ResumeTools(context.Background(), req, &first, approve(&first))
	require.NoError(t, err)
	require.NotNil(t, result.Pending)
	// Naming the target that answered works as well.
	req.Provider, req.Model = "backup", "backup-model"
	result, err = manager.ResumeTools(context.Background(), req, result.Pending, approve(result.Pending))
	require.NoError(t, err)
	assert.Equal(t, "Refunded.", result.Text)
	assert.Equal(t, 1, primary.RequestCount())

	first.RequestedProvider = "backup"
	_, err = manager.ResumeTools(context.Background(), req, &first, approve(&first))
	require.ErrorIs(t, err, ai.ErrInvalidToolState, "the requested target is authenticated")
}

func TestOutageDuringResumeDoesNotMoveTheRun(t *testing.T) {
	primary, backup, manager := pair(t)
	primary.ReplyToolCalls(refund("c1")).FailTools(aitest.Status(503))
	var log ledger
	req := log.request(log.tool("refund", true, nil))
	req.Fallbacks = toBackup
	result, err := manager.RunTools(context.Background(), req)
	require.NoError(t, err)
	call := result.Pending.Calls[0]
	_, err = manager.ResumeTools(context.Background(), req, result.Pending,
		[]ai.ApprovalDecision{{CallID: call.ID, Fingerprint: call.Fingerprint, Approve: true}})
	assert.Equal(t, aitest.Status(503), err)
	backup.AssertNoRequests()
}

func TestSingleToolTurnNamesTheTargetOfTheNext(t *testing.T) {
	primary, backup, manager := pair(t)
	primary.FailTools(aitest.Status(503)).FailTools(aitest.Status(503))
	backup.ReplyTools(ai.ToolResponse{Model: "backup-model-2026", Calls: []ai.ToolCall{refund("c1")}})
	tools := []ai.Tool{{Name: "refund", Parameters: []byte(refundSchema)}}

	resp, err := manager.GenerateWithTools(context.Background(), &ai.ToolRequest{Input: "q", Tools: tools, Fallbacks: toBackup})
	require.NoError(t, err)
	assert.Equal(t, toBackup[0], resp.Target())

	_, err = manager.GenerateWithTools(context.Background(), &ai.ToolRequest{
		Tools: tools, Fallbacks: toBackup, State: resp.State, Results: []ai.ToolResult{{CallID: "c1"}},
	})
	assert.Equal(t, aitest.Status(503), err, "a turn with state never fails over")
	assert.Len(t, backup.ToolRequests(), 1)
}

func TestEmbeddingsNeverFailOver(t *testing.T) {
	primary, backup := aitest.NewProvider(t), aitest.NewProvider(t, aitest.WithName("backup"))
	manager := ai.NewManager(ai.Config{Enabled: true, DefaultProvider: "fake", DefaultModel: "m", Fallbacks: toBackup})
	require.NoError(t, manager.RegisterProvider(primary))
	require.NoError(t, manager.RegisterProvider(backup))
	primary.FailEmbedding(aitest.Status(503))
	_, err := manager.Embed(context.Background(), &ai.EmbeddingRequest{Model: "m", Inputs: []string{"x"}})
	assert.Equal(t, aitest.Status(503), err)
	backup.AssertNoRequests()
}

func TestFailoverIsLoggedAndTracedWithoutContent(t *testing.T) {
	var logs bytes.Buffer
	previousLogger, previousTracer := slog.Default(), otel.GetTracerProvider()
	recorder := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger); otel.SetTracerProvider(previousTracer) })

	primary, backup, manager := pair(t)
	primary.FailText(errors.Join(aitest.Status(503), errors.New("secret detail")))
	backup.ReplyText("secret answer")
	ctx, span := tracer.Tracer("test").Start(context.Background(), "call")
	_, err := manager.GenerateText(ctx, &ai.TextRequest{Input: "secret question", Instructions: "secret rules", Fallbacks: toBackup})
	span.End()
	require.NoError(t, err)

	assert.Contains(t, logs.String(), `"msg":"ai.failover"`)
	assert.Contains(t, logs.String(), `"reason":"unavailable","status_code":503`)
	assert.Contains(t, logs.String(), `"to_model":"backup-model"`)
	assert.NotContains(t, logs.String(), "secret")
	events := recorder.Ended()[0].Events()
	require.Len(t, events, 1)
	for _, attribute := range events[0].Attributes {
		assert.NotContains(t, attribute.Value.String(), "secret")
		assert.NotContains(t, attribute.Value.String(), "backup-model", "a model name is not bounded")
	}
}

func TestToolLoopCountsCachedInputAgainstItsBudget(t *testing.T) {
	provider := aitest.NewProvider(t).
		ReplyTools(ai.ToolResponse{Calls: []ai.ToolCall{refund("c1")}, Usage: &ai.TokenUsage{
			InputTokens: 4000, OutputTokens: 100, TotalTokens: 4100, CacheWriteTokens: 3900,
		}}).
		ReplyTools(ai.ToolResponse{Calls: []ai.ToolCall{refund("c2")}, Usage: &ai.TokenUsage{
			InputTokens: 4200, OutputTokens: 100, TotalTokens: 4300, CachedInputTokens: 3900, CacheWriteTokens: 250,
		}})
	var log ledger
	req := log.request(log.tool("refund", true, nil))
	req.Cache = &ai.PromptCache{Context: "The order book.", Key: "tenant-1"}
	req.Limits.MaxTokens = 12_000
	manager := aitest.NewManager(t, provider)

	result, err := manager.RunTools(context.Background(), req)
	require.NoError(t, err)
	call := result.Pending.Calls[0]
	uncached := *req
	uncached.Cache = nil
	decision := []ai.ApprovalDecision{{CallID: call.ID, Fingerprint: call.Fingerprint, Approve: true}}
	_, err = manager.ResumeTools(context.Background(), &uncached, result.Pending, decision)
	require.ErrorIs(t, err, ai.ErrInvalidToolState)
	result, err = manager.ResumeTools(context.Background(), req, result.Pending, decision)

	requireLimit(t, err, ai.LoopLimitTokens) // 8,400 used, and the next turn sends 4,200 again
	assert.Equal(t, ai.TokenUsage{InputTokens: 8200, OutputTokens: 200, TotalTokens: 8400, CachedInputTokens: 3900, CacheWriteTokens: 4150}, result.Usage)
	provider.AssertCacheMarked()
	turns := provider.ToolRequests()
	assert.Equal(t, "The order book.", turns[0].Cache.Context)
	assert.Empty(t, turns[1].Cache.Context, "the state already holds it")
	assert.Equal(t, "tenant-1", turns[1].Cache.Key)
}
