package realtime

import (
	"errors"
	"sync"
)

var (
	// ErrTotalLimit means the process already serves its maximum number of streams.
	ErrTotalLimit = errors.New("realtime: process stream limit reached")
	// ErrKeyLimit means one key, usually a user, already holds its maximum number of streams.
	ErrKeyLimit = errors.New("realtime: per-key stream limit reached")
)

// Limiter bounds concurrently open streams in one process, in total and per key.
type Limiter struct {
	total  int
	perKey int

	mu   sync.Mutex
	open int
	keys map[string]int
}

// NewLimiter creates a Limiter. Both limits must be positive; a limit of zero admits nothing.
func NewLimiter(total, perKey int) *Limiter {
	return &Limiter{total: total, perKey: perKey, keys: make(map[string]int)}
}

// Acquire reserves one stream for key. The caller must call release when the stream ends; calling
// it again has no effect.
func (l *Limiter) Acquire(key string) (release func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys[key] >= l.perKey {
		return nil, ErrKeyLimit
	}
	if l.open >= l.total {
		return nil, ErrTotalLimit
	}
	l.open++
	l.keys[key]++
	return sync.OnceFunc(func() { l.release(key) }), nil
}

func (l *Limiter) release(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open--
	if l.keys[key]--; l.keys[key] <= 0 {
		delete(l.keys, key)
	}
}
