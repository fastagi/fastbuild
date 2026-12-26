package feature

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/modules/user"
	"github.com/fastagi/fastbuild/api/internal/starter/assembly"
	httphandler "github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

var overrideVersionETagPattern = regexp.MustCompile(`^"feature-override-v(0|[1-9][0-9]{0,19})"$`)

// Handler owns the active-organization feature flag management routes.
type Handler struct {
	service        Service
	cleaner        user.AccountDeletionCleaner
	deletionPolicy *user.AccountDeletionPolicy
}

var (
	_ assembly.Module           = (*Handler)(nil)
	_ assembly.RouteModule      = (*Handler)(nil)
	_ assembly.MiddlewareModule = (*Handler)(nil)
	_ assembly.ActivationModule = (*Handler)(nil)
	_ assembly.ErrorModule      = (*Handler)(nil)
)

// NewHandler creates the optional feature flag HTTP boundary.
func NewHandler(service *service, deletionPolicy *user.AccountDeletionPolicy) *Handler {
	return &Handler{service: service, cleaner: service, deletionPolicy: deletionPolicy}
}

// Name returns the starter name.
func (h *Handler) Name() string { return config.StarterFeature }

// Activate installs user-override cleanup only when the starter is selected.
func (h *Handler) Activate() error {
	return h.deletionPolicy.RegisterCleaner(h.cleaner)
}

// EvaluationScopeMiddleware gives each request one evaluation scope, so every flag check in the
// request shares a single override query. It allocates one small value and runs no query itself.
func EvaluationScopeMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request = c.Request.WithContext(WithEvaluationScope(c.Request.Context()))
		c.Next()
	}
}

// List returns every flag with the overrides that decide it for the caller in the active
// organization: the caller's own, the organization's, and the app's.
//
// fastbuild:bounded-list max=128 reason=finite-code-owned-catalog
func (h *Handler) List(c *gin.Context) {
	setPrivateFlagResponse(c)
	organization, ok := activeOrganization(c)
	if !ok {
		return
	}
	listFlags(c, h.service, domain.FeatureSubject{
		UserID:         organization.UserID,
		OrganizationID: organization.OrganizationID,
	}, organizationAudience)
}

// SetOrganizationOverride creates or replaces the active organization's override; owner/admin only.
func (h *Handler) SetOrganizationOverride(c *gin.Context) {
	setPrivateFlagResponse(c)
	organization, ok := manageableOrganization(c)
	if !ok {
		return
	}
	setOverride(c, h.service, domain.FeatureTarget{
		Scope:   domain.FeatureScopeOrganization,
		ScopeID: organization.OrganizationID,
	})
}

// DeleteOrganizationOverride removes the active organization's override; owner/admin only.
func (h *Handler) DeleteOrganizationOverride(c *gin.Context) {
	setPrivateFlagResponse(c)
	organization, ok := manageableOrganization(c)
	if !ok {
		return
	}
	deleteOverride(c, h.service, domain.FeatureTarget{
		Scope:   domain.FeatureScopeOrganization,
		ScopeID: organization.OrganizationID,
	})
}

// activeOrganization returns the membership that the organization_context middleware verified.
// It is the only source of the organization: never a header, path, query, or body value.
func activeOrganization(c *gin.Context) (domain.OrganizationContext, bool) {
	organization, ok := domain.OrganizationContextFromContext(c.Request.Context())
	if !ok {
		response.HandleError(c, "Organization context required", domain.ErrOrganizationContextRequired)
		return domain.OrganizationContext{}, false
	}
	return organization, true
}

func manageableOrganization(c *gin.Context) (domain.OrganizationContext, bool) {
	organization, ok := activeOrganization(c)
	if !ok {
		return domain.OrganizationContext{}, false
	}
	if !organization.Role.CanManageOrganization() {
		response.HandleError(c, "Feature flag override change forbidden", domain.ErrPermissionDenied)
		return domain.OrganizationContext{}, false
	}
	return organization, true
}

// listAudience says who reads a flag list.
type listAudience int

const (
	// organizationAudience is a member of the active organization.
	organizationAudience listAudience = iota
	// operatorAudience is a platform operator.
	operatorAudience
)

func listFlags(c *gin.Context, service Service, subject domain.FeatureSubject, audience listAudience) {
	states, err := service.ListFlags(c.Request.Context(), subject)
	if err != nil {
		response.HandleError(c, "Failed to load feature flags", err)
		return
	}
	flags := toFeatureFlagResponses(states)
	if audience == organizationAudience {
		hideOperatorActors(flags)
	}
	response.Success(c, flags)
}

// hideOperatorActors removes who set an app or user override. Operators set those, and an
// organization member has no business learning an operator's user ID.
func hideOperatorActors(flags []*FeatureFlagResponse) {
	for _, flag := range flags {
		if flag == nil {
			continue
		}
		for _, override := range flag.Overrides {
			if override != nil && override.Scope != domain.FeatureScopeOrganization {
				override.UpdatedBy = nil
			}
		}
	}
}

func setOverride(c *gin.Context, service Service, target domain.FeatureTarget) {
	expectedVersion, ok := expectedOverrideVersion(c)
	if !ok {
		return
	}
	actor, ok := httphandler.GetUserID(c)
	if !ok {
		return
	}
	var request SetFeatureOverrideRequest
	if !httphandler.BindJSON(c, &request) {
		return
	}
	override, err := service.SetFeatureOverride(
		c.Request.Context(), target, c.Param("name"), *request.Enabled, expectedVersion, actor,
	)
	if err != nil {
		response.HandleError(c, "Failed to set feature flag override", err)
		return
	}
	c.Header("ETag", overrideVersionETag(override.Version))
	response.Success(c, toFeatureOverrideResponse(override))
}

func deleteOverride(c *gin.Context, service Service, target domain.FeatureTarget) {
	expectedVersion, ok := expectedOverrideVersion(c)
	if !ok {
		return
	}
	if err := service.DeleteFeatureOverride(c.Request.Context(), target, c.Param("name"), expectedVersion); err != nil {
		response.HandleError(c, "Failed to delete feature flag override", err)
		return
	}
	response.NoContent(c)
}

// expectedOverrideVersion reads the single strong validator "feature-override-v{version}".
// Version 0 states that no override is stored yet.
func expectedOverrideVersion(c *gin.Context) (uint64, bool) {
	values := c.Request.Header.Values("If-Match")
	if len(values) == 0 {
		response.HandleError(c, "Feature flag override version precondition required",
			domain.ErrFeatureOverridePreconditionRequired)
		return 0, false
	}
	if len(values) != 1 || strings.Contains(values[0], ",") {
		response.ErrorWithCode(c, http.StatusBadRequest, domain.CodeInvalidInput, "Invalid If-Match header")
		return 0, false
	}
	match := overrideVersionETagPattern.FindStringSubmatch(values[0])
	if len(match) != 2 {
		response.ErrorWithCode(c, http.StatusBadRequest, domain.CodeInvalidInput, "Invalid If-Match header")
		return 0, false
	}
	version, err := strconv.ParseUint(match[1], 10, 64)
	if err != nil {
		response.ErrorWithCode(c, http.StatusBadRequest, domain.CodeInvalidInput, "Invalid If-Match header")
		return 0, false
	}
	return version, true
}

func overrideVersionETag(version uint64) string {
	return `"feature-override-v` + strconv.FormatUint(version, 10) + `"`
}

func setPrivateFlagResponse(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Pragma", "no-cache")
	c.Header("Vary", "Authorization, Organization-Id")
}
