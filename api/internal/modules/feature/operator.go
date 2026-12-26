package feature

import (
	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/domain"
	httphandler "github.com/fastagi/fastbuild/api/pkg/handler"
)

// OperatorHandler serves app-scope and user-scope overrides to the starter that owns operator
// authorization. It applies no ownership check and must only be mounted behind that authorization.
type OperatorHandler struct {
	service Service
}

// NewOperatorHandler creates the operator-facing feature flag handler.
func NewOperatorHandler(service *service) *OperatorHandler {
	return &OperatorHandler{service: service}
}

type operatorFlagsQuery struct {
	UserID uint `form:"user_id" binding:"omitempty,min=1"`
}

// List returns every flag with its app override. With user_id it resolves the flags for that user
// outside any organization and includes the user's own overrides.
//
// fastbuild:bounded-list max=128 reason=finite-code-owned-catalog
func (h *OperatorHandler) List(c *gin.Context) {
	var query operatorFlagsQuery
	if !httphandler.BindQuery(c, &query) {
		return
	}
	listFlags(c, h.service, domain.FeatureSubject{UserID: query.UserID}, operatorAudience)
}

// SetAppOverride creates or replaces the app-wide override of one flag.
func (h *OperatorHandler) SetAppOverride(c *gin.Context) {
	setOverride(c, h.service, domain.FeatureTarget{Scope: domain.FeatureScopeApp})
}

// DeleteAppOverride removes the app-wide override of one flag.
func (h *OperatorHandler) DeleteAppOverride(c *gin.Context) {
	deleteOverride(c, h.service, domain.FeatureTarget{Scope: domain.FeatureScopeApp})
}

// SetUserOverride creates or replaces one user's override of one flag.
func (h *OperatorHandler) SetUserOverride(c *gin.Context) {
	userID, ok := httphandler.ParseID(c, "user_id")
	if !ok {
		return
	}
	setOverride(c, h.service, domain.FeatureTarget{Scope: domain.FeatureScopeUser, ScopeID: userID})
}

// DeleteUserOverride removes one user's override of one flag.
func (h *OperatorHandler) DeleteUserOverride(c *gin.Context) {
	userID, ok := httphandler.ParseID(c, "user_id")
	if !ok {
		return
	}
	deleteOverride(c, h.service, domain.FeatureTarget{Scope: domain.FeatureScopeUser, ScopeID: userID})
}
