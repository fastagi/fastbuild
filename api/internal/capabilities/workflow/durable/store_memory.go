package durable

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// memoryStore keeps runs in process memory with the same rules as the PostgreSQL store. It backs
// NewMemory, the engine for unit tests. It joins no database transaction: writes apply at once.
type memoryStore struct {
	mu    sync.Mutex
	runs  map[string]*runPO
	steps map[string]map[string]*stepPO
	waker waker
}

func newMemoryStore(wake waker) *memoryStore {
	return &memoryStore{runs: map[string]*runPO{}, steps: map[string]map[string]*stepPO{}, waker: wake}
}

func cloneRun(run *runPO) *runPO {
	copied := *run
	copied.Input = append(jsonDocument(nil), run.Input...)
	if run.Output != nil {
		copied.Output = append(jsonDocument{}, run.Output...)
	}
	return &copied
}

func cloneStep(step *stepPO) *stepPO {
	copied := *step
	if step.Result != nil {
		copied.Result = append(jsonDocument{}, step.Result...)
	}
	return &copied
}

func idle(run *runPO, now time.Time) bool {
	return run.LeaseToken == "" || (run.LeaseExpiresAt != nil && !run.LeaseExpiresAt.After(now))
}

func (s *memoryStore) orderedSteps(runID string) []stepPO {
	steps := make([]stepPO, 0, len(s.steps[runID]))
	for _, step := range s.steps[runID] {
		steps = append(steps, *cloneStep(step))
	}
	sort.Slice(steps, func(i, j int) bool {
		if !steps[i].CreatedAt.Equal(steps[j].CreatedAt) {
			return steps[i].CreatedAt.Before(steps[j].CreatedAt)
		}
		return steps[i].Name < steps[j].Name
	})
	return steps
}

func (s *memoryStore) insertRun(ctx context.Context, run *runPO) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run.IdempotencyKey != nil {
		for _, existing := range s.runs {
			if existing.Workflow == run.Workflow && existing.IdempotencyKey != nil && *existing.IdempotencyKey == *run.IdempotencyKey {
				return existing.ID, false, nil
			}
		}
	}
	if err := s.waker.wake(ctx, run.Queue, run.ID, 0); err != nil {
		return "", false, err
	}
	s.runs[run.ID] = cloneRun(run)
	s.steps[run.ID] = map[string]*stepPO{}
	return run.ID, true, nil
}

func (s *memoryStore) settleCanceled(run *runPO, now time.Time) {
	run.Status = StatusCanceled
	run.LeaseToken, run.LeaseExpiresAt, run.WakeAt = "", nil, nil
	run.FinishedAt, run.UpdatedAt = &now, now
}

func (s *memoryStore) claim(_ context.Context, runID, token string, now, until time.Time) (*runPO, []stepPO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[runID]
	if !ok || run.Status.Terminal() || !idle(run, now) {
		return nil, nil, nil
	}
	if run.CancelRequestedAt != nil {
		s.settleCanceled(run, now)
		return nil, nil, nil
	}
	if run.Status != StatusRunning && run.WakeAt != nil && run.WakeAt.After(now) {
		return nil, nil, nil
	}
	run.Status = StatusRunning
	run.LeaseToken, run.LeaseExpiresAt = token, &until
	run.FencingToken++
	run.Advances++
	run.UpdatedAt = now
	return cloneRun(run), s.orderedSteps(runID), nil
}

// owned proves the lease like the PostgreSQL store's fenced transaction. The caller holds mu.
func (s *memoryStore) owned(l lease, now time.Time) (*runPO, error) {
	run, ok := s.runs[l.runID]
	if !ok || run.Status != StatusRunning || run.LeaseToken != l.token || run.FencingToken != l.fencing {
		return nil, ErrLeaseLost
	}
	if run.CancelRequestedAt != nil {
		s.settleCanceled(run, now)
		return nil, errRunCanceled
	}
	return run, nil
}

func (s *memoryStore) heartbeat(_ context.Context, l lease, now, until time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[l.runID]
	if !ok || run.Status != StatusRunning || run.LeaseToken != l.token || run.FencingToken != l.fencing {
		return false, ErrLeaseLost
	}
	run.LeaseExpiresAt, run.UpdatedAt = &until, now
	return run.CancelRequestedAt != nil, nil
}

func (s *memoryStore) upsertStep(step *stepPO) error {
	existing, ok := s.steps[step.RunID][step.Name]
	if ok && (existing.Kind != step.Kind || existing.Status != stepPending) {
		return fmt.Errorf("workflow run step %q is already settled", step.Name)
	}
	stored := cloneStep(step)
	if ok {
		stored.ID, stored.CreatedAt = existing.ID, existing.CreatedAt
	}
	s.steps[step.RunID][step.Name] = stored
	return nil
}

func (s *memoryStore) saveStep(_ context.Context, l lease, step *stepPO, now, until time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, err := s.owned(l, now)
	if err != nil {
		return err
	}
	if err := s.upsertStep(step); err != nil {
		return err
	}
	run.LeaseExpiresAt, run.UpdatedAt = &until, now
	return nil
}

func (s *memoryStore) stepByID(runID, stepID string) *stepPO {
	for _, step := range s.steps[runID] {
		if step.ID == stepID {
			return step
		}
	}
	return nil
}

func (s *memoryStore) suspend(ctx context.Context, l lease, sus suspension) (bool, *stepPO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, err := s.owned(l, sus.now)
	if err != nil {
		return false, nil, err
	}
	if sus.pendingTokenID != "" {
		token := s.stepByID(l.runID, sus.pendingTokenID)
		if token == nil {
			return false, nil, errors.New("workflow token disappeared")
		}
		if token.Status != stepPending {
			return false, cloneStep(token), nil
		}
	}
	if sus.enqueue {
		if err := s.waker.wake(ctx, sus.queue, l.runID, sus.wakeAt.Sub(sus.now)); err != nil {
			return false, nil, err
		}
	}
	if sus.step != nil {
		if err := s.upsertStep(sus.step); err != nil {
			return false, nil, err
		}
	}
	wakeAt := sus.wakeAt
	run.Status, run.WakeAt = sus.status, &wakeAt
	run.LeaseToken, run.LeaseExpiresAt, run.UpdatedAt = "", nil, sus.now
	return true, nil, nil
}

func (s *memoryStore) finish(_ context.Context, l lease, c completion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, err := s.owned(l, c.now)
	if err != nil {
		return err
	}
	now := c.now
	run.Status = c.status
	run.Output = nil
	if c.output != nil {
		run.Output = append(jsonDocument{}, c.output...)
	}
	run.FailedStep, run.ErrorMessage = c.failedStep, c.errorMessage
	run.WakeAt, run.LeaseToken, run.LeaseExpiresAt = nil, "", nil
	run.FinishedAt, run.UpdatedAt = &now, now
	return nil
}

func (s *memoryStore) timeOutWait(_ context.Context, l lease, stepID string, now, until time.Time) (*stepPO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, err := s.owned(l, now)
	if err != nil {
		return nil, err
	}
	token := s.stepByID(l.runID, stepID)
	if token == nil {
		return nil, errors.New("workflow token disappeared")
	}
	if token.Status == stepPending {
		token.Status, token.UpdatedAt = stepTimedOut, now
	}
	run.LeaseExpiresAt, run.UpdatedAt = &until, now
	return cloneStep(token), nil
}

func (s *memoryStore) resume(ctx context.Context, tokenID string, value []byte, now time.Time) (ResumeResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for runID, run := range s.runs {
		token := s.stepByID(runID, tokenID)
		if token == nil || token.Kind != kindWait {
			continue
		}
		if run.Status.Terminal() || token.Status != stepPending {
			return ResumeClosed, nil
		}
		if run.Status == StatusWaiting {
			if err := s.waker.wake(ctx, run.Queue, runID, 0); err != nil {
				return ResumeNotFound, err
			}
			run.WakeAt, run.UpdatedAt = &now, now
		}
		token.Status, token.UpdatedAt = stepCompleted, now
		token.Result = append(jsonDocument{}, value...)
		return ResumeDelivered, nil
	}
	return ResumeNotFound, nil
}

func (s *memoryStore) cancel(_ context.Context, runID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[runID]
	if !ok {
		return ErrRunNotFound
	}
	if run.Status.Terminal() {
		return ErrRunFinished
	}
	if run.CancelRequestedAt == nil {
		run.CancelRequestedAt = &now
	}
	run.UpdatedAt = now
	if idle(run, now) {
		s.settleCanceled(run, now)
	}
	return nil
}

func (s *memoryStore) retry(ctx context.Context, runID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[runID]
	if !ok {
		return ErrRunNotFound
	}
	if run.Status != StatusFailed {
		return ErrRunNotRetryable
	}
	if err := s.waker.wake(ctx, run.Queue, runID, 0); err != nil {
		return err
	}
	if failed, exists := s.steps[runID][run.FailedStep]; exists && failed.Status == stepFailed {
		delete(s.steps[runID], run.FailedStep)
	}
	run.Status, run.WakeAt = StatusPending, &now
	run.FailedStep, run.ErrorMessage = "", ""
	run.FinishedAt, run.CancelRequestedAt = nil, nil
	run.LeaseToken, run.LeaseExpiresAt, run.UpdatedAt = "", nil, now
	return nil
}

func (s *memoryStore) recoverLost(ctx context.Context, now, staleBefore time.Time, limit int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.runs))
	for id, run := range s.runs {
		if run.Status.Terminal() {
			continue
		}
		var lost bool
		if run.Status == StatusRunning {
			lost = run.LeaseExpiresAt != nil && !run.LeaseExpiresAt.After(staleBefore)
		} else {
			lost = run.WakeAt != nil && !run.WakeAt.After(staleBefore) && idle(run, staleBefore)
		}
		if lost {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if len(ids) > limit {
		ids = ids[:limit]
	}
	for _, id := range ids {
		run := s.runs[id]
		if err := s.waker.wake(ctx, run.Queue, id, 0); err != nil {
			return 0, err
		}
		run.Status, run.WakeAt = StatusPending, &now
		run.LeaseToken, run.LeaseExpiresAt, run.UpdatedAt = "", nil, now
	}
	return len(ids), nil
}

func (s *memoryStore) prune(_ context.Context, before time.Time, batch int) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var deleted int64
	for id, run := range s.runs {
		if deleted >= int64(batch) {
			break
		}
		if run.Status.Terminal() && run.FinishedAt != nil && run.FinishedAt.Before(before) {
			delete(s.runs, id)
			delete(s.steps, id)
			deleted++
		}
	}
	return deleted, nil
}

func (s *memoryStore) get(_ context.Context, runID string) (*runPO, []stepPO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[runID]
	if !ok {
		return nil, nil, ErrRunNotFound
	}
	return cloneRun(run), s.orderedSteps(runID), nil
}

func (s *memoryStore) list(_ context.Context, filter ListFilter) ([]runPO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	runs := make([]runPO, 0, len(s.runs))
	for _, run := range s.runs {
		if filter.Workflow != "" && run.Workflow != filter.Workflow {
			continue
		}
		if filter.Status != "" && run.Status != filter.Status {
			continue
		}
		copied := *run
		copied.Input, copied.Output = nil, nil
		runs = append(runs, copied)
	}
	sort.Slice(runs, func(i, j int) bool {
		if !runs[i].CreatedAt.Equal(runs[j].CreatedAt) {
			return runs[i].CreatedAt.After(runs[j].CreatedAt)
		}
		return runs[i].ID > runs[j].ID
	})
	if len(runs) > filter.Limit {
		runs = runs[:filter.Limit]
	}
	return runs, nil
}
