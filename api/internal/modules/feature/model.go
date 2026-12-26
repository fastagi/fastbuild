package feature

import (
	"time"

	"github.com/fastagi/fastbuild/api/internal/domain"
)

// OverridePO is one stored override row. The table is created by frozen SQL in
// database/migrations; the constraints and foreign keys live there, not in these tags.
type OverridePO struct {
	ID             uint   `gorm:"primaryKey"`
	Flag           string `gorm:"size:96;not null"`
	ScopeType      string `gorm:"size:24;not null"`
	ScopeID        uint   `gorm:"not null"`
	OrganizationID *uint
	UserID         *uint
	Enabled        bool   `gorm:"not null"`
	Version        uint64 `gorm:"not null"`
	UpdatedBy      *uint
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// TableName returns the override table name.
func (OverridePO) TableName() string { return "feature_overrides" }

func overrideFromPO(po *OverridePO) *domain.FeatureOverride {
	if po == nil {
		return nil
	}
	override := &domain.FeatureOverride{
		Flag:      po.Flag,
		Scope:     domain.FeatureScope(po.ScopeType),
		ScopeID:   po.ScopeID,
		Enabled:   po.Enabled,
		Version:   po.Version,
		UpdatedAt: po.UpdatedAt,
	}
	if po.UpdatedBy != nil {
		actor := *po.UpdatedBy
		override.UpdatedBy = &actor
	}
	return override
}
