package feature

import (
	"context"
	"sync"

	"github.com/fastagi/fastbuild/api/internal/domain"
)

type evaluationScopeKey struct{}

// evaluationScope memoizes the overrides loaded during one request, per subject, so any number of
// flag checks in that request cost one query. It lives and dies with the request context; nothing
// is shared between requests.
type evaluationScope struct {
	mu       sync.Mutex
	subjects map[domain.FeatureSubject]subjectOverrides
}

// subjectOverrides indexes one subject's relevant overrides by flag name.
type subjectOverrides struct {
	app          map[string]*domain.FeatureOverride
	organization map[string]*domain.FeatureOverride
	user         map[string]*domain.FeatureOverride
}

// WithEvaluationScope returns a context whose flag checks share one override load per subject.
// The starter installs it on every HTTP request; a worker or command that checks several flags for
// one unit of work can call it for the same saving. Without it each check runs its own query.
func WithEvaluationScope(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(evaluationScopeKey{}).(*evaluationScope); ok {
		return ctx
	}
	return context.WithValue(ctx, evaluationScopeKey{}, &evaluationScope{
		subjects: make(map[domain.FeatureSubject]subjectOverrides),
	})
}

func evaluationScopeFrom(ctx context.Context) *evaluationScope {
	if scope, ok := ctx.Value(evaluationScopeKey{}).(*evaluationScope); ok {
		return scope
	}
	return nil
}

// load returns the memoized overrides of a subject, running fetch at most once per subject while
// it succeeds. The lock is held across fetch so concurrent checks in one request still share one
// query; a failed fetch is not remembered.
func (s *evaluationScope) load(
	subject domain.FeatureSubject,
	fetch func() (subjectOverrides, error),
) (subjectOverrides, error) {
	if s == nil {
		return fetch()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if loaded, ok := s.subjects[subject]; ok {
		return loaded, nil
	}
	loaded, err := fetch()
	if err != nil {
		return subjectOverrides{}, err
	}
	s.subjects[subject] = loaded
	return loaded, nil
}

// reset forgets every memoized subject after a write in the same request.
func (s *evaluationScope) reset() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.subjects)
}

func indexOverrides(rows []*domain.FeatureOverride) subjectOverrides {
	indexed := subjectOverrides{
		app:          make(map[string]*domain.FeatureOverride),
		organization: make(map[string]*domain.FeatureOverride),
		user:         make(map[string]*domain.FeatureOverride),
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		switch row.Scope {
		case domain.FeatureScopeApp:
			indexed.app[row.Flag] = row
		case domain.FeatureScopeOrganization:
			indexed.organization[row.Flag] = row
		case domain.FeatureScopeUser:
			indexed.user[row.Flag] = row
		}
	}
	return indexed
}

// inResolutionOrder returns the overrides stored for one flag, most specific first.
func (o subjectOverrides) inResolutionOrder(flag string) []*domain.FeatureOverride {
	result := make([]*domain.FeatureOverride, 0, 3)
	for _, scoped := range []map[string]*domain.FeatureOverride{o.user, o.organization, o.app} {
		if override, ok := scoped[flag]; ok {
			result = append(result, override)
		}
	}
	return result
}
