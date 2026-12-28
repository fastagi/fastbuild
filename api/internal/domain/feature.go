package domain

import (
	"context"
	"time"
)

// FeatureScope identifies the owner boundary of one stored feature flag override.
type FeatureScope string

const (
	FeatureScopeApp          FeatureScope = "app"
	FeatureScopeOrganization FeatureScope = "organization"
	FeatureScopeUser         FeatureScope = "user"
)

// IsValid reports whether the scope belongs to the stable feature flag vocabulary.
func (s FeatureScope) IsValid() bool {
	switch s {
	case FeatureScopeApp, FeatureScopeOrganization, FeatureScopeUser:
		return true
	default:
		return false
	}
}

// FeatureTarget identifies the app, one organization, or one user as the owner of an override.
type FeatureTarget struct {
	Scope   FeatureScope
	ScopeID uint
}

// IsValid enforces the canonical owner identity for each scope: the app uses 0.
func (t FeatureTarget) IsValid() bool {
	if !t.Scope.IsValid() {
		return false
	}
	if t.Scope == FeatureScopeApp {
		return t.ScopeID == 0
	}
	return t.ScopeID > 0
}

// FeatureRuleKind is the shape of a code-defined default rule.
type FeatureRuleKind string

const (
	FeatureRuleOff        FeatureRuleKind = "off"
	FeatureRuleOn         FeatureRuleKind = "on"
	FeatureRulePercentage FeatureRuleKind = "percentage"
)

// FeatureRule is the code-defined default of one flag. Percentage is 0-100 and is meaningful only
// for FeatureRulePercentage.
type FeatureRule struct {
	Kind       FeatureRuleKind
	Percentage int
}

// FeatureSubject is who a flag is evaluated for. A zero ID means that part is unknown.
type FeatureSubject struct {
	UserID         uint
	OrganizationID uint
}

type featureSubjectKey struct{}

// WithFeatureSubject binds an explicit evaluation subject, for code that has no verified
// organization context: a route without organization_context, a worker, or a command.
func WithFeatureSubject(ctx context.Context, subject FeatureSubject) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, featureSubjectKey{}, subject)
}

// FeatureSubjectFromContext returns the explicit subject when one is bound, otherwise the user and
// organization of the verified organization context, otherwise the anonymous zero subject.
func FeatureSubjectFromContext(ctx context.Context) FeatureSubject {
	if ctx == nil {
		return FeatureSubject{}
	}
	if subject, ok := ctx.Value(featureSubjectKey{}).(FeatureSubject); ok {
		return subject
	}
	if organization, ok := OrganizationContextFromContext(ctx); ok {
		return FeatureSubject{UserID: organization.UserID, OrganizationID: organization.OrganizationID}
	}
	return FeatureSubject{}
}

// FeatureOverride is one stored boolean that replaces a flag's default rule for its owner.
type FeatureOverride struct {
	Flag      string
	Scope     FeatureScope
	ScopeID   uint
	Enabled   bool
	Version   uint64
	UpdatedBy *uint
	UpdatedAt time.Time
}

// FeatureReader is the read seam other modules depend on to check a code-defined feature flag.
// The subject comes from the context (see FeatureSubjectFromContext).
type FeatureReader interface {
	// Enabled never fails: an unknown flag or an unavailable store is logged and reads as false.
	Enabled(ctx context.Context, name string) bool
	// Evaluate is the strict form: it returns false with ErrFeatureFlagNotFound for an unknown
	// flag, and false with the store error when overrides cannot be read.
	Evaluate(ctx context.Context, name string) (bool, error)
}

// FeatureOverrideWriter is the mutation seam for stored overrides. expectedVersion is 0 to create
// an override and the current version to replace or delete one.
type FeatureOverrideWriter interface {
	SetFeatureOverride(
		ctx context.Context,
		target FeatureTarget,
		name string,
		enabled bool,
		expectedVersion uint64,
		actorUserID uint,
	) (*FeatureOverride, error)
	DeleteFeatureOverride(ctx context.Context, target FeatureTarget, name string, expectedVersion uint64) error
}
