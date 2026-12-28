package aitest_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
	"github.com/fastagi/fastbuild/api/internal/capabilities/ai/aitest"
)

// recordingTB captures failures so the fake's own failure reporting can be tested.
type recordingTB struct {
	testing.TB
	failures []string
}

func (r *recordingTB) Helper() {}
func (r *recordingTB) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func collect(t *testing.T, stream <-chan ai.StreamChunk) []ai.StreamChunk {
	t.Helper()
	var chunks []ai.StreamChunk
	for chunk := range stream {
		chunks = append(chunks, chunk)
	}
	return chunks
}

func TestProviderRepliesInOrderAndRecordsNormalizedRequests(t *testing.T) {
	provider := aitest.NewProvider(t).ReplyText("first", "second").FailText(&ai.ProviderError{Provider: "fake", StatusCode: 429, Retryable: true})
	manager := aitest.NewManager(t, provider)
	ctx := context.Background()

	first, err := manager.GenerateText(ctx, &ai.TextRequest{Input: "  hello  ", Instructions: "be brief"})
	require.NoError(t, err)
	second, err := manager.GenerateText(ctx, &ai.TextRequest{Input: "again", Model: "other-model"})
	require.NoError(t, err)
	_, err = manager.GenerateText(ctx, &ai.TextRequest{Input: "once more"})

	var providerErr *ai.ProviderError
	require.ErrorAs(t, err, &providerErr)
	assert.Equal(t, 429, providerErr.StatusCode)
	assert.Equal(t, &ai.TextResponse{
		ProviderResponseID: "resp_fake_1", Provider: "fake", Model: aitest.Model, Text: "first", FinishReason: ai.FinishReasonCompleted,
		Usage: &ai.TokenUsage{InputTokens: 13, OutputTokens: 5, TotalTokens: 18},
	}, first)
	assert.Equal(t, "other-model", second.Model)
	assert.Equal(t, "resp_fake_2", second.ProviderResponseID)

	requests := provider.TextRequests()
	require.Len(t, requests, 3)
	assert.Equal(t, ai.TextRequest{Provider: "fake", Model: aitest.Model, Input: "hello", Instructions: "be brief"}, requests[0])
	assert.Equal(t, 3, provider.RequestCount())
	provider.AssertScriptConsumed()
}

func TestManagerValidationStillRunsInFrontOfTheFake(t *testing.T) {
	provider := aitest.NewProvider(t).AlwaysReplyText("ok")
	manager := aitest.NewManager(t, provider)

	_, err := manager.GenerateText(context.Background(), &ai.TextRequest{Input: "   "})

	assert.ErrorIs(t, err, ai.ErrInputRequired)
	provider.AssertNoRequests()
}

func TestProviderStreamsScriptedChunksAndTheCompletionEvent(t *testing.T) {
	usage := ai.TokenUsage{InputTokens: 3, OutputTokens: 2, TotalTokens: 5}
	provider := aitest.NewProvider(t).
		ReplyStream(aitest.Delta("Hel"), aitest.Delta("lo"), aitest.Completed(usage), aitest.Delta("dropped")).
		ReplyStream(aitest.TextStream("a", "b")...).
		ReplyStream(aitest.Delta("cut"), aitest.Incomplete("max_output_tokens"))
	manager := aitest.NewManager(t, provider)
	ctx := context.Background()

	stream, err := manager.GenerateTextStream(ctx, &ai.TextRequest{Input: "hi"})
	require.NoError(t, err)
	chunks := collect(t, stream)

	require.Len(t, chunks, 3, "a stream closes after its terminal chunk")
	assert.Equal(t, "Hel", chunks[0].Delta)
	assert.Equal(t, ai.StreamEventCompleted, chunks[2].Kind)
	assert.Equal(t, &ai.StreamCompletion{
		ProviderResponseID: "resp_fake_1",
		Provider:           aitest.ProviderName,
		Model:              aitest.Model,
		FinishReason:       ai.FinishReasonCompleted,
		Usage:              &usage,
	}, chunks[2].Completion)

	stream, err = manager.GenerateTextStream(ctx, &ai.TextRequest{Input: "hi"})
	require.NoError(t, err)
	chunks = collect(t, stream)
	require.Len(t, chunks, 3)
	assert.Nil(t, chunks[2].Completion.Usage)

	stream, err = manager.GenerateTextStream(ctx, &ai.TextRequest{Input: "hi"})
	require.NoError(t, err)
	chunks = collect(t, stream)
	assert.Equal(t, "max_output_tokens", chunks[1].Completion.FinishReason)

	assert.Len(t, provider.StreamRequests(), 3)
	assert.Empty(t, provider.TextRequests())
}

func TestProviderScriptsStreamFailures(t *testing.T) {
	midStream := fmt.Errorf("%w: connection reset", ai.ErrProviderRequestFailed)
	provider := aitest.NewProvider(t).
		ReplyStream(aitest.Delta("partial"), aitest.StreamError(midStream)).
		FailStream(&ai.ProviderError{Provider: "fake", StatusCode: 503}).
		ReplyStream(aitest.Delta("abandoned"))
	manager := aitest.NewManager(t, provider)
	ctx := context.Background()

	stream, err := manager.GenerateTextStream(ctx, &ai.TextRequest{Input: "hi"})
	require.NoError(t, err)
	chunks := collect(t, stream)
	require.Len(t, chunks, 2)
	assert.Equal(t, "partial", chunks[0].Delta)
	assert.Equal(t, ai.StreamEventError, chunks[1].Kind)
	assert.ErrorIs(t, chunks[1].Err, ai.ErrProviderRequestFailed)

	_, err = manager.GenerateTextStream(ctx, &ai.TextRequest{Input: "hi"})
	assert.ErrorIs(t, err, ai.ErrProviderRequestFailed, "a rejected request fails before any chunk")

	stream, err = manager.GenerateTextStream(ctx, &ai.TextRequest{Input: "hi"})
	require.NoError(t, err)
	chunks = collect(t, stream)
	require.Len(t, chunks, 1, "a script without a terminal chunk closes without one")
	assert.Equal(t, ai.StreamEventDelta, chunks[0].Kind)
}

func TestLiveStreamInterleavesWithTheConsumer(t *testing.T) {
	provider := aitest.NewProvider(t)
	live := provider.ReplyLiveStream()
	manager := aitest.NewManager(t, provider)

	stream, err := manager.GenerateTextStream(context.Background(), &ai.TextRequest{Input: "hi"})
	require.NoError(t, err)

	require.True(t, live.Send(aitest.Delta("one")))
	assert.Equal(t, "one", (<-stream).Delta)
	require.True(t, live.Send(aitest.StreamError(ai.ErrInvalidProviderResponse)))
	failure := <-stream
	assert.ErrorIs(t, failure.Err, ai.ErrInvalidProviderResponse)
	_, open := <-stream
	assert.False(t, open, "the channel closes after the terminal chunk")
	<-live.Stopped()
	assert.False(t, live.Send(aitest.Delta("late")))
}

func TestLiveStreamEndsWhenTheRequestContextEnds(t *testing.T) {
	provider := aitest.NewProvider(t)
	live := provider.ReplyLiveStream()
	manager := aitest.NewManager(t, provider)
	ctx, cancel := context.WithCancel(context.Background())

	stream, err := manager.GenerateTextStream(ctx, &ai.TextRequest{Input: "hi"})
	require.NoError(t, err)
	require.True(t, live.Send(aitest.Delta("one")))
	assert.Equal(t, "one", (<-stream).Delta)

	cancel()
	<-live.Stopped()
	chunks := collect(t, stream)
	require.Len(t, chunks, 1)
	assert.ErrorIs(t, chunks[0].Err, context.Canceled)
	assert.ErrorIs(t, chunks[0].Err, ai.ErrProviderRequestFailed)
	assert.False(t, live.Send(aitest.Delta("late")))

	abandoned := provider.ReplyLiveStream()
	stream, err = manager.GenerateTextStream(context.Background(), &ai.TextRequest{Input: "hi"})
	require.NoError(t, err)
	abandoned.End()
	assert.Empty(t, collect(t, stream), "End closes the stream without a terminal chunk")
}

func TestProviderRefusesAnEndedContext(t *testing.T) {
	provider := aitest.NewProvider(t).AlwaysReplyText("ok").AlwaysReplyStream(aitest.TextStream("ok")...)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := provider.GenerateText(ctx, &ai.TextRequest{Input: "hi", Model: "m"})
	assert.ErrorIs(t, err, context.Canceled)
	_, err = provider.GenerateTextStream(ctx, &ai.TextRequest{Input: "hi", Model: "m"})
	assert.ErrorIs(t, err, ai.ErrProviderRequestFailed)
	provider.AssertNoRequests()
}

func TestProviderEmbeds(t *testing.T) {
	provider := aitest.NewProvider(t).
		ReplyEmbedding([]float32{1, 0}, []float32{0, 1}).
		FailEmbedding(ai.ErrProviderRequestFailed).
		AlwaysEmbed(4)
	manager := aitest.NewManager(t, provider)
	ctx := context.Background()

	scripted, err := manager.Embed(ctx, &ai.EmbeddingRequest{Model: "embed-small", Inputs: []string{"a", "b"}})
	require.NoError(t, err)
	assert.Equal(t, [][]float32{{1, 0}, {0, 1}}, scripted.Vectors)
	assert.Equal(t, "embed-small", scripted.Model)

	_, err = manager.Embed(ctx, &ai.EmbeddingRequest{Model: "embed-small", Inputs: []string{"a"}})
	assert.ErrorIs(t, err, ai.ErrProviderRequestFailed)

	derived, err := manager.Embed(ctx, &ai.EmbeddingRequest{Model: "embed-small", Inputs: []string{"same", "other", "same"}})
	require.NoError(t, err)
	require.Len(t, derived.Vectors, 3)
	assert.Len(t, derived.Vectors[0], 4)
	assert.Equal(t, derived.Vectors[0], derived.Vectors[2], "equal inputs embed equally")
	assert.NotEqual(t, derived.Vectors[0], derived.Vectors[1])

	sized, err := manager.Embed(ctx, &ai.EmbeddingRequest{Model: "embed-small", Inputs: []string{"same"}, Dimensions: 8})
	require.NoError(t, err)
	assert.Len(t, sized.Vectors[0], 8)

	requests := provider.EmbeddingRequests()
	require.Len(t, requests, 4)
	assert.Equal(t, []string{"a", "b"}, requests[0].Inputs)
}

func TestProviderScriptsAToolConversation(t *testing.T) {
	call := ai.ToolCall{ID: "call_1", Name: "lookup_order", Arguments: []byte(`{"id":"o1"}`)}
	provider := aitest.NewProvider(t).
		ReplyTools(ai.ToolResponse{Calls: []ai.ToolCall{call}, State: []byte("turn-1")}).
		ReplyTools(ai.ToolResponse{Text: "Your order shipped."}).
		FailTools(ai.ErrProviderRequestFailed)
	manager := aitest.NewManager(t, provider)
	ctx := context.Background()
	tools := []ai.Tool{{Name: "lookup_order", Description: "Find an order", Parameters: []byte(`{"type":"object"}`)}}

	first, err := manager.GenerateWithTools(ctx, &ai.ToolRequest{Input: "where is o1?", Tools: tools})
	require.NoError(t, err)
	require.Equal(t, []ai.ToolCall{call}, first.Calls)
	final, err := manager.GenerateWithTools(ctx, &ai.ToolRequest{
		Tools:   tools,
		State:   first.State,
		Results: []ai.ToolResult{{CallID: "call_1", Output: `{"status":"shipped"}`}},
	})
	require.NoError(t, err)
	_, err = manager.GenerateWithTools(ctx, &ai.ToolRequest{Input: "again", Tools: tools})
	assert.ErrorIs(t, err, ai.ErrProviderRequestFailed)

	assert.Equal(t, "Your order shipped.", final.Text)
	assert.Equal(t, aitest.Model, final.Model)
	turns := provider.ToolRequests()
	require.Len(t, turns, 3)
	assert.Equal(t, []byte("turn-1"), turns[1].State)
	assert.Equal(t, "call_1", turns[1].Results[0].CallID)
}

func TestProviderKeepsAToolConversationHonest(t *testing.T) {
	provider := aitest.NewProvider(t, aitest.WithoutUsage()).
		ReplyToolCalls(aitest.ToolCall("call_1", "lookup_order", `{}`)).
		ReplyTools(ai.ToolResponse{Text: "never sent"}).
		HangTools()
	manager := aitest.NewManager(t, provider)
	tools := []ai.Tool{{Name: "lookup_order", Parameters: []byte(`{"type":"object"}`)}}

	first, err := manager.GenerateWithTools(context.Background(), &ai.ToolRequest{Input: "where is o1?", Tools: tools})
	require.NoError(t, err)
	assert.NotEmpty(t, first.State)
	assert.Nil(t, first.Usage)
	_, err = manager.GenerateWithTools(context.Background(), &ai.ToolRequest{
		Tools: tools, State: first.State, Results: []ai.ToolResult{{CallID: "call_2"}},
	})
	assert.ErrorIs(t, err, ai.ErrToolResultsMismatch)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = manager.GenerateWithTools(ctx, &ai.ToolRequest{Input: "x", Tools: tools})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	provider.AssertScriptConsumed()
}

func TestUnscriptedCallsAndLeftoverScriptFailTheTest(t *testing.T) {
	recorder := &recordingTB{TB: t}
	provider := aitest.NewProvider(recorder)
	ctx := context.Background()

	_, err := provider.GenerateText(ctx, &ai.TextRequest{Input: "hi", Model: "m"})
	assert.ErrorIs(t, err, aitest.ErrUnscripted)
	_, err = provider.GenerateTextStream(ctx, &ai.TextRequest{Input: "hi", Model: "m"})
	assert.ErrorIs(t, err, aitest.ErrUnscripted)
	_, err = provider.Embed(ctx, &ai.EmbeddingRequest{Model: "m", Inputs: []string{"a"}})
	assert.ErrorIs(t, err, aitest.ErrUnscripted)
	_, err = provider.GenerateWithTools(ctx, &ai.ToolRequest{Input: "hi", Model: "m"})
	assert.ErrorIs(t, err, aitest.ErrUnscripted)

	provider.ReplyText("unused")
	provider.ReplyEmbedding([]float32{1})
	_, err = provider.Embed(ctx, &ai.EmbeddingRequest{Model: "m", Inputs: []string{"a", "b"}})
	assert.ErrorIs(t, err, ai.ErrInvalidProviderResponse)
	provider.AssertScriptConsumed()
	provider.AssertNoRequests()

	require.Len(t, recorder.failures, 7)
	assert.Contains(t, recorder.failures[0], "GenerateText with nothing scripted")
	assert.Contains(t, recorder.failures[4], "1 embedding vector(s) for 2 input(s)")
	assert.Contains(t, recorder.failures[5], "never requested")
}

func TestCacheAndAttemptAssertionsReportMismatches(t *testing.T) {
	recorder := &recordingTB{TB: t}
	provider := aitest.NewProvider(recorder).AlwaysReplyText("ok")
	manager := aitest.NewManager(t, provider)
	provider.AssertCacheMarked() // nothing was requested

	resp, err := manager.GenerateText(context.Background(), &ai.TextRequest{Input: "ab", Cache: &ai.PromptCache{Context: "cde"}})
	require.NoError(t, err)
	assert.Equal(t, int64(5), resp.Usage.InputTokens, "the context is input too")
	require.Len(t, recorder.failures, 1)
	provider.AssertCacheMarked()
	require.Len(t, recorder.failures, 1)

	_, err = manager.GenerateText(context.Background(), &ai.TextRequest{Input: "ab"})
	require.NoError(t, err)
	provider.AssertCacheMarked()
	aitest.AssertAttempts(recorder, resp.Attempts, "fake/fake-model answered")
	require.Len(t, recorder.failures, 3)
}

func TestSeveralNamedProvidersShareOneManager(t *testing.T) {
	primary := aitest.NewProvider(t).AlwaysReplyText("primary")
	backup := aitest.NewProvider(t, aitest.WithName("backup")).AlwaysReplyText("backup")
	manager := aitest.NewManager(t, primary, backup)

	response, err := manager.GenerateText(context.Background(), &ai.TextRequest{Provider: "backup", Input: "hi"})

	require.NoError(t, err)
	assert.Equal(t, "backup", response.Text)
	assert.Equal(t, []string{"backup", "fake"}, manager.ProviderNames())
	primary.AssertNoRequests()
}

func TestProviderIsSafeForConcurrentUse(t *testing.T) {
	provider := aitest.NewProvider(t).AlwaysReplyText("ok").AlwaysReplyStream(aitest.TextStream("ok")...)
	manager := aitest.NewManager(t, provider)
	var wg sync.WaitGroup
	for range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := manager.GenerateText(context.Background(), &ai.TextRequest{Input: "hi"})
			assert.NoError(t, err)
			stream, err := manager.GenerateTextStream(context.Background(), &ai.TextRequest{Input: "hi"})
			if assert.NoError(t, err) {
				for range stream { //nolint:revive // drain
				}
			}
			_ = provider.TextRequests()
		}()
	}
	wg.Wait()
	assert.Equal(t, 80, provider.RequestCount())
}
