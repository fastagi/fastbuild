package ai

import (
	"sync"
	"time"
)

const (
	// circuitThreshold is how many attempts in a row must find a provider down to open its circuit.
	circuitThreshold = 5
	// circuitCooldown is how long an open circuit skips a provider before one call probes it.
	circuitCooldown = 30 * time.Second
)

// circuits remembers which providers are down, so that calls with fallbacks stop paying a full
// timeout for each of them. It is process-local, and only ever makes a call prefer another of its
// own targets: a call without fallbacks neither reads nor changes it.
type circuits struct {
	mu         sync.Mutex
	now        func() time.Time
	byProvider map[string]*circuit // bounded by the registered providers
}

type circuit struct {
	failures int
	retryAt  time.Time
}

func newCircuits() *circuits {
	return &circuits{now: time.Now, byProvider: make(map[string]*circuit)}
}

// allow reports whether a provider may be called. After the cooldown it lets one call through and
// starts the next cooldown at once, so a probe that never reports back needs no cleanup.
func (c *circuits) allow(provider string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.byProvider[provider]
	if state == nil || state.failures < circuitThreshold {
		return true
	}
	now := c.now()
	if now.Before(state.retryAt) {
		return false
	}
	state.retryAt = now.Add(circuitCooldown)
	return true
}

func (c *circuits) succeeded(provider string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.byProvider, provider)
}

func (c *circuits) failed(provider string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.byProvider[provider]
	if state == nil {
		state = &circuit{}
		c.byProvider[provider] = state
	}
	if state.failures++; state.failures >= circuitThreshold {
		state.retryAt = c.now().Add(circuitCooldown)
	}
}

// soonest returns the target whose provider is due for a probe first; the earlier target wins a tie.
func (c *circuits) soonest(targets []Target) Target {
	c.mu.Lock()
	defer c.mu.Unlock()
	best, bestAt := targets[0], time.Time{}
	for index, target := range targets {
		var at time.Time
		if state := c.byProvider[target.Provider]; state != nil {
			at = state.retryAt
		}
		if index == 0 || at.Before(bestAt) {
			best, bestAt = target, at
		}
	}
	return best
}
