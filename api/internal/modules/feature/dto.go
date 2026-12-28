package feature

import (
	"time"

	"github.com/fastagi/fastbuild/api/internal/domain"
)

// SetFeatureOverrideRequest is the body of an override replacement.
type SetFeatureOverrideRequest struct {
	Enabled *bool `json:"enabled" binding:"required"`
}

// FeatureRuleResponse is the code-defined default rule of a flag.
type FeatureRuleResponse struct {
	Kind       domain.FeatureRuleKind `json:"kind"`
	Percentage *int                   `json:"percentage,omitempty"`
}

// FeatureOverrideResponse is one stored override.
type FeatureOverrideResponse struct {
	Flag      string              `json:"flag"`
	Scope     domain.FeatureScope `json:"scope"`
	Enabled   bool                `json:"enabled"`
	Version   uint64              `json:"version"`
	UpdatedBy *uint               `json:"updated_by"`
	UpdatedAt time.Time           `json:"updated_at"`
}

// FeatureFlagResponse is one flag as the caller sees it.
type FeatureFlagResponse struct {
	Name        string                     `json:"name"`
	Description string                     `json:"description"`
	Default     FeatureRuleResponse        `json:"default"`
	Enabled     bool                       `json:"enabled"`
	Overrides   []*FeatureOverrideResponse `json:"overrides"`
}

func toFeatureOverrideResponse(override *domain.FeatureOverride) *FeatureOverrideResponse {
	if override == nil {
		return nil
	}
	response := &FeatureOverrideResponse{
		Flag:      override.Flag,
		Scope:     override.Scope,
		Enabled:   override.Enabled,
		Version:   override.Version,
		UpdatedAt: override.UpdatedAt,
	}
	if override.UpdatedBy != nil {
		actor := *override.UpdatedBy
		response.UpdatedBy = &actor
	}
	return response
}

func toFeatureFlagResponses(states []*FlagState) []*FeatureFlagResponse {
	result := make([]*FeatureFlagResponse, 0, len(states))
	for _, state := range states {
		if state == nil {
			continue
		}
		rule := FeatureRuleResponse{Kind: state.Definition.Default.Kind}
		if rule.Kind == domain.FeatureRulePercentage {
			percentage := state.Definition.Default.Percentage
			rule.Percentage = &percentage
		}
		overrides := make([]*FeatureOverrideResponse, 0, len(state.Overrides))
		for _, override := range state.Overrides {
			overrides = append(overrides, toFeatureOverrideResponse(override))
		}
		result = append(result, &FeatureFlagResponse{
			Name:        state.Definition.Name,
			Description: state.Definition.Description,
			Default:     rule,
			Enabled:     state.Enabled,
			Overrides:   overrides,
		})
	}
	return result
}
