package lock

import (
	"context"
	"sync"
	"time"
)

// MemoryStore keeps leases in one process. It serves tests and single-process deployments; it
// does not coordinate replicas.
type MemoryStore struct {
	mu     sync.Mutex
	now    func() time.Time
	token  int64
	leases map[string]memoryLease
}

type memoryLease struct {
	owner string
	lease Lease
}

// NewMemoryStore creates an empty in-process store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{now: time.Now, leases: make(map[string]memoryLease)}
}

// SetClock replaces the store clock so a test can expire leases without sleeping.
func (s *MemoryStore) SetClock(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

// Acquire implements Store.
func (s *MemoryStore) Acquire(_ context.Context, name, owner string, ttl time.Duration) (Lease, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if current, held := s.leases[name]; held && current.lease.ExpiresAt.After(now) {
		return Lease{}, false, nil
	}
	s.token++
	lease := Lease{Token: s.token, ExpiresAt: now.Add(ttl)}
	s.leases[name] = memoryLease{owner: owner, lease: lease}
	return lease, true, nil
}

// Renew implements Store.
func (s *MemoryStore) Renew(_ context.Context, name, owner string, ttl time.Duration) (Lease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	current, held := s.leases[name]
	if !held || current.owner != owner || !current.lease.ExpiresAt.After(now) {
		return Lease{}, ErrLost
	}
	current.lease.ExpiresAt = now.Add(ttl)
	s.leases[name] = current
	return current.lease, nil
}

// Release implements Store.
func (s *MemoryStore) Release(_ context.Context, name, owner string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, held := s.leases[name]
	if !held || current.owner != owner {
		return false, nil
	}
	delete(s.leases, name)
	return true, nil
}
