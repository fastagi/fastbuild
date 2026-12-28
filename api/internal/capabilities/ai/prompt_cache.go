package ai

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const maxCacheKeyBytes = 64

// ErrInvalidPromptCache reports a cache key that is not 1 to 64 bytes without whitespace.
var ErrInvalidPromptCache = errors.New("ai: prompt cache key is invalid")

// PromptCache marks the start of a request that stays the same across requests: its tools, its
// Instructions, and Context. The provider may then keep its processed form for some minutes or
// hours and charge less for reading it again.
//
// Marking is a hint. A prefix below the model's minimum size is processed normally, and writing to
// the cache can cost more than plain input, so mark only what other requests will repeat.
// [TokenUsage] says what was read and written. See api/docs/AI.md for sizes, lifetimes, and what
// the provider retains.
type PromptCache struct {
	// Context is stable material the model reads before Input, such as a document that several
	// questions are about. It is sent as user content of its own, never as instructions. In a tool
	// conversation it belongs to the first turn and is ignored afterwards, because the state holds it.
	Context string
	// Key optionally groups requests that may share cached content, for example one per customer. It
	// reaches the provider, so it must not contain personal data. Anthropic has no such field and
	// does not receive it.
	Key string
}

func (c *PromptCache) context() string {
	if c == nil {
		return ""
	}
	return c.Context
}

// normalize returns a trimmed copy.
func (c *PromptCache) normalize() *PromptCache {
	if c == nil {
		return nil
	}
	return &PromptCache{Context: strings.TrimSpace(c.Context), Key: strings.TrimSpace(c.Key)}
}

func (c *PromptCache) validate() error {
	switch {
	case c == nil:
		return nil
	case !utf8.ValidString(c.Context):
		return ErrInvalidInput
	case c.Key != "" && !validOpaqueName(c.Key, maxCacheKeyBytes):
		return fmt.Errorf("%w: at most %d bytes without whitespace", ErrInvalidPromptCache, maxCacheKeyBytes)
	}
	return nil
}
