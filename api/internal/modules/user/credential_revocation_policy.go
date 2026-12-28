package user

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// CredentialRevoker lets an active starter revoke credentials it issued for a user.
type CredentialRevoker interface {
	CredentialRevokerName() string
	// RevokeUserCredentials runs inside the caller's transaction, which it must join through ctx.
	RevokeUserCredentials(ctx context.Context, userID uint, now time.Time) error
}

// CredentialRevocationPolicy composes the credentials that active starters own, so discarding an
// account's credentials reaches every one of them and not only passwords and sessions.
type CredentialRevocationPolicy struct {
	mu       sync.RWMutex
	revokers []CredentialRevoker
	names    map[string]struct{}
}

// NewCredentialRevocationPolicy creates an empty policy.
func NewCredentialRevocationPolicy() *CredentialRevocationPolicy {
	return &CredentialRevocationPolicy{names: make(map[string]struct{})}
}

// Register adds one active starter's credentials.
func (p *CredentialRevocationPolicy) Register(revoker CredentialRevoker) error {
	if p == nil || revoker == nil {
		return fmt.Errorf("credential revocation policy and revoker are required")
	}
	name := strings.TrimSpace(revoker.CredentialRevokerName())
	if name == "" {
		return fmt.Errorf("credential revoker name is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.names[name]; exists {
		return fmt.Errorf("credential revoker %q is already registered", name)
	}
	p.names[name] = struct{}{}
	p.revokers = append(p.revokers, revoker)
	return nil
}

// Revoke runs every revoker and stops at the first failure, which rolls the transaction back.
func (p *CredentialRevocationPolicy) Revoke(ctx context.Context, userID uint, now time.Time) error {
	if p == nil {
		return nil
	}
	p.mu.RLock()
	revokers := append([]CredentialRevoker(nil), p.revokers...)
	p.mu.RUnlock()
	for _, revoker := range revokers {
		if err := revoker.RevokeUserCredentials(ctx, userID, now); err != nil {
			return fmt.Errorf("revoke %s credentials: %w", revoker.CredentialRevokerName(), err)
		}
	}
	return nil
}
