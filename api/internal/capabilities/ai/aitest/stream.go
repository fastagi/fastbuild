package aitest

import (
	"context"
	"fmt"
	"sync"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
)

// Delta is a text chunk.
func Delta(text string) ai.StreamChunk {
	return ai.StreamChunk{Kind: ai.StreamEventDelta, Delta: text}
}

// Completed is the completion event that ends a successful stream. The provider fills the model
// and response ID. Pass usage to report token counts; without it the completion carries none.
func Completed(usage ...ai.TokenUsage) ai.StreamChunk {
	completion := &ai.StreamCompletion{FinishReason: ai.FinishReasonCompleted}
	if len(usage) > 0 {
		reported := usage[0]
		completion.Usage = &reported
	}
	return ai.StreamChunk{Kind: ai.StreamEventCompleted, Completion: completion}
}

// Incomplete is the completion event of a stream the provider ended early, for example
// "max_output_tokens".
func Incomplete(finishReason string) ai.StreamChunk {
	return ai.StreamChunk{Kind: ai.StreamEventCompleted, Completion: &ai.StreamCompletion{FinishReason: finishReason}}
}

// StreamError is the error event that ends a failed stream. Place it after some deltas to script
// a failure in the middle of a stream.
func StreamError(err error) ai.StreamChunk {
	return ai.StreamChunk{Kind: ai.StreamEventError, Err: err}
}

// TextStream is a well-formed stream: one delta per text, then a completion event.
func TextStream(deltas ...string) []ai.StreamChunk {
	chunks := make([]ai.StreamChunk, 0, len(deltas)+1)
	for _, delta := range deltas {
		chunks = append(chunks, Delta(delta))
	}
	return append(chunks, Completed())
}

// LiveStream is a stream the test feeds while the code under test reads it. Chunks reach the
// consumer in the order they were sent. The stream ends itself when the test ends.
type LiveStream struct {
	chunks  chan ai.StreamChunk
	ended   chan struct{} // closed by End: the test has no more chunks
	stopped chan struct{} // closed when the stream stops delivering
	endOnce sync.Once
}

// Send hands one chunk to the stream and reports whether the stream accepted it. It waits for the
// code under test to request the stream, and returns false once the stream stopped: after a
// terminal chunk, after End, or after the request context ended.
func (s *LiveStream) Send(chunk ai.StreamChunk) bool {
	select {
	case <-s.stopped:
		return false
	case <-s.ended:
		return false
	default:
	}
	select {
	case s.chunks <- chunk:
		return true
	case <-s.stopped:
		return false
	case <-s.ended:
		return false
	}
}

// End closes the stream without a terminal chunk, as an abandoned stream closes. A stream that
// received a terminal chunk has already ended; calling End again is harmless.
func (s *LiveStream) End() {
	s.endOnce.Do(func() { close(s.ended) })
}

// Stopped is closed when the stream no longer delivers chunks: it reached a terminal chunk, End
// was called, or the request context ended.
func (s *LiveStream) Stopped() <-chan struct{} { return s.stopped }

func (s *LiveStream) start(ctx context.Context, complete func(ai.StreamChunk) ai.StreamChunk) <-chan ai.StreamChunk {
	out := make(chan ai.StreamChunk, 1)
	go func() {
		defer close(out)
		defer close(s.stopped)
		for {
			select {
			case <-ctx.Done():
				// Like a real provider, report the ended context if the consumer still listens.
				select {
				case out <- ai.StreamChunk{Kind: ai.StreamEventError, Err: fmt.Errorf("%w: %w", ai.ErrProviderRequestFailed, ctx.Err())}:
				default:
				}
				return
			case <-s.ended:
				return
			case chunk := <-s.chunks:
				select {
				case out <- complete(chunk):
				case <-ctx.Done():
					return
				}
				if isTerminal(chunk) {
					return
				}
			}
		}
	}()
	return out
}
