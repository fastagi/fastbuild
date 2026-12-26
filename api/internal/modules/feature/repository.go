package feature

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/fastagi/fastbuild/api/internal/domain"
	infradatabase "github.com/fastagi/fastbuild/api/internal/infra/database"
)

type overrideStore interface {
	ListForSubject(context.Context, domain.FeatureSubject) ([]*domain.FeatureOverride, error)
	Set(context.Context, domain.FeatureTarget, string, bool, uint64, uint) (*domain.FeatureOverride, error)
	Delete(context.Context, domain.FeatureTarget, string, uint64) error
	DeleteForUser(context.Context, uint) error
}

type repository struct {
	db  *gorm.DB
	now func() time.Time
}

var _ overrideStore = (*repository)(nil)

// NewRepository creates the feature flag override persistence adapter.
func NewRepository(db *gorm.DB) *repository {
	return &repository{db: db, now: time.Now}
}

// ListForSubject reads, in one statement, every override that can decide a flag for the subject:
// the app rows, the rows of the subject's organization, and the rows of the subject's user. Rows
// of any other organization or user never match.
func (r *repository) ListForSubject(
	ctx context.Context,
	subject domain.FeatureSubject,
) ([]*domain.FeatureOverride, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return nil, err
	}
	var rows []OverridePO
	if err := db.
		Where(`(scope_type = 'app' AND scope_id = 0 AND organization_id IS NULL)
			OR (scope_type = 'organization' AND scope_id = @organization AND organization_id = @organization)
			OR (scope_type = 'user' AND scope_id = @user AND organization_id IS NULL)`,
			sql.Named("organization", subject.OrganizationID),
			sql.Named("user", subject.UserID),
		).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list feature flag overrides: %w", err)
	}
	result := make([]*domain.FeatureOverride, len(rows))
	for index := range rows {
		result[index] = overrideFromPO(&rows[index])
	}
	return result, nil
}

// Set creates the override when expectedVersion is 0 and replaces it when expectedVersion is the
// stored version. Any other state is a version conflict; nothing is locked or read first.
func (r *repository) Set(
	ctx context.Context,
	target domain.FeatureTarget,
	flag string,
	enabled bool,
	expectedVersion uint64,
	actorUserID uint,
) (*domain.FeatureOverride, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return nil, err
	}
	if !target.IsValid() || flag == "" {
		return nil, domain.ErrInvalidInput
	}
	now := r.now().UTC()
	var actor *uint
	if actorUserID > 0 {
		actor = &actorUserID
	}

	if expectedVersion == 0 {
		po := &OverridePO{
			Flag:           flag,
			ScopeType:      string(target.Scope),
			ScopeID:        target.ScopeID,
			OrganizationID: organizationOf(target),
			UserID:         userOf(target),
			Enabled:        enabled,
			Version:        1,
			UpdatedBy:      actor,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		create := db.Clauses(clause.OnConflict{DoNothing: true}).Create(po)
		if create.Error != nil {
			return nil, translateOwnerError(target, create.Error, "create feature flag override")
		}
		if create.RowsAffected != 1 {
			return nil, domain.ErrFeatureOverrideVersionConflict
		}
		return overrideFromPO(po), nil
	}

	var updated []OverridePO
	update := db.Model(&updated).
		Clauses(clause.Returning{}).
		Where("flag = ? AND scope_type = ? AND scope_id = ? AND organization_id IS NOT DISTINCT FROM ? AND version = ?",
			flag, string(target.Scope), target.ScopeID, organizationOf(target), expectedVersion).
		Updates(map[string]any{
			"enabled":    enabled,
			"version":    gorm.Expr("version + 1"),
			"updated_by": actor,
			"updated_at": now,
		})
	if update.Error != nil {
		return nil, fmt.Errorf("update feature flag override: %w", update.Error)
	}
	if update.RowsAffected != 1 || len(updated) != 1 {
		return nil, domain.ErrFeatureOverrideVersionConflict
	}
	return overrideFromPO(&updated[0]), nil
}

// Delete removes the override only at expectedVersion. A missing override is reported as not
// found; a stored override at another version is a version conflict.
func (r *repository) Delete(
	ctx context.Context,
	target domain.FeatureTarget,
	flag string,
	expectedVersion uint64,
) error {
	db, err := r.withContext(ctx)
	if err != nil {
		return err
	}
	if !target.IsValid() || flag == "" {
		return domain.ErrInvalidInput
	}
	removed := db.
		Where("flag = ? AND scope_type = ? AND scope_id = ? AND organization_id IS NOT DISTINCT FROM ? AND version = ?",
			flag, string(target.Scope), target.ScopeID, organizationOf(target), expectedVersion).
		Delete(&OverridePO{})
	if removed.Error != nil {
		return fmt.Errorf("delete feature flag override: %w", removed.Error)
	}
	if removed.RowsAffected == 1 {
		return nil
	}
	var remaining int64
	if err := db.Model(&OverridePO{}).
		Where("flag = ? AND scope_type = ? AND scope_id = ? AND organization_id IS NOT DISTINCT FROM ?",
			flag, string(target.Scope), target.ScopeID, organizationOf(target)).
		Count(&remaining).Error; err != nil {
		return fmt.Errorf("find feature flag override: %w", err)
	}
	if remaining == 0 {
		return domain.ErrFeatureOverrideNotFound
	}
	return domain.ErrFeatureOverrideVersionConflict
}

// DeleteForUser removes one user's own overrides during account deletion. User rows belong to no
// organization, which the predicate states.
func (r *repository) DeleteForUser(ctx context.Context, userID uint) error {
	db, err := r.withContext(ctx)
	if err != nil {
		return err
	}
	if userID == 0 {
		return domain.ErrInvalidInput
	}
	if err := db.
		Where("scope_type = 'user' AND scope_id = ? AND organization_id IS NULL", userID).
		Delete(&OverridePO{}).Error; err != nil {
		return fmt.Errorf("delete user feature flag overrides: %w", err)
	}
	return nil
}

func (r *repository) withContext(ctx context.Context) (*gorm.DB, error) {
	db := infradatabase.ResolveContextDB(ctx, r.db)
	if db == nil {
		return nil, domain.ErrServiceUnavailable
	}
	return db, nil
}

func organizationOf(target domain.FeatureTarget) *uint {
	if target.Scope != domain.FeatureScopeOrganization {
		return nil
	}
	id := target.ScopeID
	return &id
}

func userOf(target domain.FeatureTarget) *uint {
	if target.Scope != domain.FeatureScopeUser {
		return nil
	}
	id := target.ScopeID
	return &id
}

// translateOwnerError reports a foreign-key failure as the missing owner instead of a server error.
func translateOwnerError(target domain.FeatureTarget, err error, operation string) error {
	var stateError interface{ SQLState() string }
	if errors.As(err, &stateError) && stateError.SQLState() == "23503" {
		switch target.Scope {
		case domain.FeatureScopeOrganization:
			return domain.ErrOrganizationNotFound
		case domain.FeatureScopeUser:
			return domain.ErrUserNotFound
		case domain.FeatureScopeApp:
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}
