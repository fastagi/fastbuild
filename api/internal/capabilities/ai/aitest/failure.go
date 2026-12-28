package aitest

import (
	"fmt"
	"net/http"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
)

// Status is the error of a provider that answered with an HTTP status, classified as the built-in
// adapters classify it. Queue it with FailText, FailStream, FailTools, or StreamError.
func Status(statusCode int) error {
	return &ai.ProviderError{
		Provider: ProviderName, StatusCode: statusCode,
		Retryable: statusCode == http.StatusRequestTimeout || statusCode == http.StatusTooManyRequests || statusCode >= http.StatusInternalServerError,
	}
}

// RateLimited is a 429 whose Retry-After asks to wait.
func RateLimited(retryAfter time.Duration) error {
	return &ai.ProviderError{Provider: ProviderName, StatusCode: http.StatusTooManyRequests, Retryable: true, RetryAfter: retryAfter}
}

// Unreachable is a refused connection.
func Unreachable() error {
	return fmt.Errorf("%w: %w: %w", ai.ErrProviderRequestFailed, ai.ErrProviderUnreachable, syscall.ECONNREFUSED)
}

// AssertAttempts fails the test unless the attempts are exactly these, each written as
// "provider/model outcome", for example "openai/gpt-5 rate_limited".
func AssertAttempts(tb testing.TB, attempts []ai.Attempt, want ...string) {
	tb.Helper()
	got := make([]string, 0, len(attempts))
	for _, attempt := range attempts {
		got = append(got, fmt.Sprintf("%s/%s %s", attempt.Provider, attempt.Model, attempt.Outcome))
	}
	if !slices.Equal(got, want) {
		tb.Errorf("aitest: attempts = %q, want %q", got, want)
	}
}

// AssertCacheMarked fails the test unless the provider received text, stream, or tool requests and
// each of them marked its stable prefix for the prompt cache.
func (p *Provider) AssertCacheMarked() {
	p.tb.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	marked, total := 0, 0
	count := func(cache *ai.PromptCache) {
		total++
		if cache != nil {
			marked++
		}
	}
	for _, req := range p.textRequests {
		count(req.Cache)
	}
	for _, req := range p.streamRequests {
		count(req.Cache)
	}
	for _, req := range p.toolRequests {
		count(req.Cache)
	}
	if total == 0 || marked < total {
		p.tb.Errorf("aitest: %d of %d request(s) to provider %q were marked for the prompt cache", marked, total, p.name)
	}
}
