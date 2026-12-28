// Package aistream delivers an AI capability text stream to an HTTP client as Server-Sent
// Events. It owns only the wire framing: the route, its authorization, moderation, persistence,
// and usage attribution belong to the module that calls it.
package aistream

import (
	"context"
	"errors"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
	"github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// Event names written by SSE. A failed stream ends with handler.SSEEventError instead of
// EventCompleted.
const (
	EventDelta     = "delta"
	EventCompleted = "completed"
)

// errNoTerminalChunk means the provider channel closed without saying how the stream ended.
var errNoTerminalChunk = errors.New("aistream: stream closed without a terminal chunk")

// DeltaEvent is the data of a "delta" event.
type DeltaEvent struct {
	Text string `json:"text"`
}

// CompletedEvent is the data of the "completed" event that ends a successful stream.
type CompletedEvent struct {
	ProviderResponseID string      `json:"provider_response_id,omitempty"`
	Model              string      `json:"model,omitempty"`
	FinishReason       string      `json:"finish_reason"`
	Usage              *UsageEvent `json:"usage,omitempty"`
}

// UsageEvent is the provider's token count for the response.
type UsageEvent struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
}

// Options tunes one stream.
type Options struct {
	// KeepAlive is the idle time before a keep-alive comment. Zero means the SSE default.
	KeepAlive time.Duration
	// OnChunk, when set, sees every chunk before it is sent: the place to collect the text and
	// record the provider's usage. It runs on the request goroutine and must not block.
	OnChunk func(chunk ai.StreamChunk)
}

// SSE writes chunks to the client as Server-Sent Events: one "delta" event per text delta, then
// one "completed" event, or one "error" event that carries a stable error_code and never the
// provider's error text.
//
// Open chunks with the request context so that a client who goes away, the route's stream limit,
// and server shutdown all stop the provider request:
//
//	chunks, err := h.ai.GenerateTextStream(c.Request.Context(), req)
//	if err != nil {
//	    return nil, handler.Fail("Generation failed", err)
//	}
//	return nil, aistream.SSE(c, chunks, aistream.Options{})
//
// Like handler.StreamSSE, it returns an error only when nothing was written, and the route must
// be declared with middleware.Streaming.
func SSE(c *gin.Context, chunks <-chan ai.StreamChunk, opts Options) error {
	return handler.StreamSSE(c, handler.SSEOptions{KeepAlive: opts.KeepAlive}, func(stream *handler.SSEStream) error {
		ctx := stream.Context()
		for {
			select {
			case <-ctx.Done():
				return context.Cause(ctx)
			case chunk, open := <-chunks:
				if !open {
					return handler.SSEError(response.ErrorCodeInternal, errNoTerminalChunk)
				}
				if opts.OnChunk != nil {
					opts.OnChunk(chunk)
				}
				done, err := send(stream, chunk)
				if done || err != nil {
					return err
				}
			}
		}
	})
}

// send writes one chunk and reports whether it ended the stream.
func send(stream *handler.SSEStream, chunk ai.StreamChunk) (bool, error) {
	switch {
	case chunk.Err != nil || chunk.Kind == ai.StreamEventError:
		err := chunk.Err
		if err == nil {
			err = errNoTerminalChunk
		}
		return true, handler.SSEError(errorCode(err), err)
	case chunk.Kind == ai.StreamEventCompleted:
		return true, stream.Send(EventCompleted, completedEvent(chunk.Completion))
	case chunk.Delta == "":
		return false, nil
	default:
		return false, stream.Send(EventDelta, DeltaEvent{Text: chunk.Delta})
	}
}

func completedEvent(completion *ai.StreamCompletion) CompletedEvent {
	if completion == nil {
		return CompletedEvent{FinishReason: ai.FinishReasonCompleted}
	}
	event := CompletedEvent{
		ProviderResponseID: completion.ProviderResponseID,
		Model:              completion.Model,
		FinishReason:       completion.FinishReason,
	}
	if usage := completion.Usage; usage != nil {
		event.Usage = &UsageEvent{
			InputTokens:  usage.InputTokens,
			OutputTokens: usage.OutputTokens,
			TotalTokens:  usage.TotalTokens,
		}
	}
	return event
}

// errorCode maps a capability error to the stable code a client may branch on.
func errorCode(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return response.ErrorCodeTimeout
	case errors.Is(err, ai.ErrProviderRequestFailed),
		errors.Is(err, ai.ErrInvalidProviderResponse),
		errors.Is(err, ai.ErrProviderResponseTooLarge):
		return response.ErrorCodeServiceUnavailable
	default:
		return response.ErrorCodeInternal
	}
}
