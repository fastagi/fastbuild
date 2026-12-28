package ai

import (
	"context"
	"slices"
	"time"
)

// streamFailover joins the streams of successive targets into one. Another target is tried only
// until the first output is passed on: text the caller has seen cannot be taken back.
type streamFailover struct {
	*failover
	start func(ctx context.Context, target Target) (<-chan StreamChunk, error)
}

type openedStream struct {
	target  Target
	started time.Time
	chunks  <-chan StreamChunk
	cancel  context.CancelFunc
}

// run returns once a provider accepted the request, or with the error when none did. A provider
// that accepts and then fails without output is replaced behind the returned channel.
func (s *streamFailover) run(cancel context.CancelFunc) (<-chan StreamChunk, error) {
	stream, ok := s.open()
	if !ok {
		cancel()
		return nil, s.failure()
	}
	out := make(chan StreamChunk, 16)
	go func() {
		defer cancel()
		defer close(out)
		for {
			again := s.forward(stream, out)
			stream.cancel()
			if !again {
				return
			}
			if stream, ok = s.open(); !ok {
				s.send(out, streamFailure(s.failure()))
				return
			}
		}
	}()
	return out, nil
}

func (s *streamFailover) open() (openedStream, bool) {
	for {
		target, ok := s.advance()
		if !ok {
			return openedStream{}, false
		}
		ctx, cancel := context.WithCancel(s.ctx)
		started := time.Now()
		chunks, err := s.start(ctx, target)
		if err == nil {
			return openedStream{target: target, started: started, chunks: chunks, cancel: cancel}, true
		}
		cancel()
		if !s.settle(target, started, err) {
			return openedStream{}, false
		}
	}
}

// forward passes one stream on and reports whether another target should replace it.
func (s *streamFailover) forward(stream openedStream, out chan<- StreamChunk) bool {
	answered := false
	for {
		var chunk StreamChunk
		var open bool
		select {
		case chunk, open = <-stream.chunks:
			if !open {
				return false // abandoned: the channel closes without a terminal chunk
			}
		case <-s.ctx.Done():
			chunk = streamFailure(providerRequestError(s.ctx.Err()))
		}

		if chunk.Kind == StreamEventError || chunk.Err != nil {
			err := chunk.Err
			if err == nil {
				err = ErrInvalidProviderResponse
			}
			if answered {
				s.err = err
				s.attempts[len(s.attempts)-1].Outcome = classifyFailure(s.caller, err)
			} else if s.settle(stream.target, stream.started, err) {
				return true
			}
			s.send(out, streamFailure(s.failure()))
			return false
		}
		if chunk.Kind == StreamEventDelta && chunk.Delta == "" {
			continue
		}
		if !answered {
			answered = true
			s.settle(stream.target, stream.started, nil)
		}
		if chunk.Kind == StreamEventCompleted && chunk.Completion != nil {
			completion := *chunk.Completion
			completion.Provider = stream.target.Provider
			completion.Attempts = slices.Clone(s.attempts)
			chunk.Completion = &completion
		}
		if !s.send(out, chunk) || chunk.Kind == StreamEventCompleted {
			return false
		}
	}
}

// send never blocks on a consumer that stopped reading once the call's context has ended.
func (s *streamFailover) send(out chan<- StreamChunk, chunk StreamChunk) bool {
	if sendOrAbort(s.ctx, out, chunk) {
		return true
	}
	if chunk.Kind == StreamEventError {
		sendTerminal(out, chunk.Err)
	} else {
		sendTerminal(out, providerRequestError(s.ctx.Err()))
	}
	return false
}
