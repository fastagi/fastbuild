package feature

import (
	"context"
	"fmt"
	"strconv"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	auditstarter "github.com/fastagi/fastbuild/api/internal/modules/audit"
	"github.com/fastagi/fastbuild/api/pkg/logger"
)

// FlagState is one definition as a subject sees it: the code default, the stored overrides that
// can decide it (most specific first), and the resolved value.
type FlagState struct {
	Definition Definition
	Enabled    bool
	Overrides  []*domain.FeatureOverride
}

// Service owns flag resolution and override mutation.
type Service interface {
	domain.FeatureReader
	domain.FeatureOverrideWriter
	ListFlags(ctx context.Context, subject domain.FeatureSubject) ([]*FlagState, error)
}

type service struct {
	catalog *Catalog
	store   overrideStore
	enabled bool
}

var (
	_ Service                      = (*service)(nil)
	_ domain.FeatureReader         = (*service)(nil)
	_ domain.FeatureOverrideWriter = (*service)(nil)
)

// NewService creates the feature flag service. When the starter is not selected its table does not
// exist, so flags resolve from their code-defined rules alone and no query runs.
func NewService(catalog *Catalog, store overrideStore, cfg *config.Config) *service {
	value := &service{catalog: catalog, store: store}
	if cfg != nil {
		value.enabled = cfg.Starters.Selected(config.StarterFeature)
	}
	return value
}

// Enabled reports whether the flag is on for the subject of this context. It never fails: an
// unknown flag or an unreadable store is logged and reads as off.
func (s *service) Enabled(ctx context.Context, name string) bool {
	enabled, err := s.Evaluate(ctx, name)
	if err != nil {
		logger.Ctx(ctx).Warning("feature flag check failed; treating the flag as off", map[string]any{
			"flag":  name,
			"error": err.Error(),
		})
		return false
	}
	return enabled
}

// Evaluate resolves the flag: user override, then organization override, then app override, then
// the code-defined rule.
func (s *service) Evaluate(ctx context.Context, name string) (bool, error) {
	if s == nil || s.catalog == nil {
		return false, domain.ErrServiceUnavailable
	}
	definition, ok := s.catalog.Definition(name)
	if !ok {
		return false, fmt.Errorf("%w: %q", domain.ErrFeatureFlagNotFound, name)
	}
	subject := domain.FeatureSubjectFromContext(ctx)
	overrides, err := s.overridesFor(ctx, subject)
	if err != nil {
		return false, err
	}
	return resolve(definition, subject, overrides), nil
}

// ListFlags returns every definition with the overrides visible to the subject. It shares the
// request's override load with Enabled and Evaluate.
func (s *service) ListFlags(ctx context.Context, subject domain.FeatureSubject) ([]*FlagState, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	overrides, err := s.overridesFor(ctx, subject)
	if err != nil {
		return nil, err
	}
	definitions := s.catalog.Definitions()
	result := make([]*FlagState, 0, len(definitions))
	for _, definition := range definitions {
		result = append(result, &FlagState{
			Definition: definition,
			Enabled:    resolve(definition, subject, overrides),
			Overrides:  overrides.inResolutionOrder(definition.Name),
		})
	}
	return result, nil
}

// SetFeatureOverride creates or replaces one override under a version precondition.
func (s *service) SetFeatureOverride(
	ctx context.Context,
	target domain.FeatureTarget,
	name string,
	enabled bool,
	expectedVersion uint64,
	actorUserID uint,
) (*domain.FeatureOverride, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	if !target.IsValid() {
		return nil, domain.ErrInvalidInput
	}
	if _, ok := s.catalog.Definition(name); !ok {
		return nil, domain.ErrFeatureFlagNotFound
	}
	override, err := s.store.Set(ctx, target, name, enabled, expectedVersion, actorUserID)
	if err != nil {
		return nil, err
	}
	evaluationScopeFrom(ctx).reset()
	recordOverrideAudit(ctx, "set", target, name, expectedVersion, override.Version, &enabled)
	return override, nil
}

// DeleteFeatureOverride removes one override under a version precondition.
func (s *service) DeleteFeatureOverride(
	ctx context.Context,
	target domain.FeatureTarget,
	name string,
	expectedVersion uint64,
) error {
	if err := s.available(); err != nil {
		return err
	}
	if !target.IsValid() {
		return domain.ErrInvalidInput
	}
	if _, ok := s.catalog.Definition(name); !ok {
		return domain.ErrFeatureFlagNotFound
	}
	if err := s.store.Delete(ctx, target, name, expectedVersion); err != nil {
		return err
	}
	evaluationScopeFrom(ctx).reset()
	recordOverrideAudit(ctx, "delete", target, name, expectedVersion, 0, nil)
	return nil
}

// AccountDeletionCleanerName names this starter in the account deletion policy.
func (s *service) AccountDeletionCleanerName() string { return config.StarterFeature }

// CleanAccountDeletion removes the deleted user's own overrides inside the account transaction.
func (s *service) CleanAccountDeletion(ctx context.Context, userID uint) error {
	if err := s.available(); err != nil {
		return err
	}
	return s.store.DeleteForUser(ctx, userID)
}

func (s *service) available() error {
	if s == nil || !s.enabled || s.catalog == nil || s.store == nil {
		return domain.ErrServiceUnavailable
	}
	return nil
}

func (s *service) overridesFor(ctx context.Context, subject domain.FeatureSubject) (subjectOverrides, error) {
	if !s.enabled || s.store == nil {
		return subjectOverrides{}, nil
	}
	return evaluationScopeFrom(ctx).load(subject, func() (subjectOverrides, error) {
		rows, err := s.store.ListForSubject(ctx, subject)
		if err != nil {
			return subjectOverrides{}, err
		}
		return indexOverrides(rows), nil
	})
}

func resolve(definition Definition, subject domain.FeatureSubject, overrides subjectOverrides) bool {
	if stored := overrides.inResolutionOrder(definition.Name); len(stored) > 0 {
		return stored[0].Enabled
	}
	return defaultEnabled(definition, subject)
}

func recordOverrideAudit(
	ctx context.Context,
	operation string,
	target domain.FeatureTarget,
	flag string,
	beforeVersion uint64,
	afterVersion uint64,
	enabled *bool,
) {
	metadata := map[string]any{
		"operation":      operation,
		"flag":           flag,
		"scope":          target.Scope,
		"scope_id":       target.ScopeID,
		"before_version": beforeVersion,
		"after_version":  afterVersion,
	}
	if enabled != nil {
		metadata["enabled"] = *enabled
	}
	auditstarter.RecordChange(ctx, auditstarter.Change{
		TargetType: "feature_override",
		TargetID:   string(target.Scope) + ":" + strconv.FormatUint(uint64(target.ScopeID), 10) + ":" + flag,
		Result:     domain.AuditResultSuccess,
		Metadata:   metadata,
	})
}
