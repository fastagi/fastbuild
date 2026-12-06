package permission

import (
	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
	"github.com/fastagi/fastbuild/api/internal/starter/assembly"
	"github.com/fastagi/fastbuild/api/pkg/handler"
	"github.com/fastagi/fastbuild/api/pkg/pagination"
)

// Handler owns permission starter HTTP routes.
type Handler struct {
	service Service
	guard   *Guard
	catalog *Catalog
}

var (
	_ assembly.Module           = (*Handler)(nil)
	_ assembly.RouteModule      = (*Handler)(nil)
	_ assembly.PreflightModule  = (*Handler)(nil)
	_ assembly.MiddlewareModule = (*Handler)(nil)
)

// NewHandler creates the permission HTTP handler.
func NewHandler(service *service, guard *Guard) *Handler {
	handler := &Handler{service: service, guard: guard}
	if service != nil {
		handler.catalog = service.catalog
	}
	return handler
}

// Preflight reports route guards that require a key outside the permission catalog.
func (h *Handler) Preflight() []preflight.Problem {
	if h == nil {
		return nil
	}
	return UnknownRequiredKeys(h.guard.RequiredKeys(), h.catalog)
}

// Name returns the starter module name.
func (h *Handler) Name() string { return config.StarterPermission }

// GetEffective returns the current persisted permission context.
func (h *Handler) GetEffective(c *gin.Context) (any, error) {
	organization, err := permissionOrganizationContext(c)
	if err != nil {
		return nil, err
	}
	effective, err := h.service.Effective(c.Request.Context(), organization)
	return effective, handler.Fail("Failed to resolve permission context", err)
}

// ListPermissions returns the immutable code-owned catalog.
func (h *Handler) ListPermissions(c *gin.Context) (any, error) {
	organization, err := permissionOrganizationContext(c)
	if err != nil {
		return nil, err
	}
	permissions, err := h.service.Catalog(c.Request.Context(), organization)
	if err != nil {
		return nil, handler.Fail("Failed to list permissions", err)
	}
	return &PermissionCatalogResponse{Permissions: permissions}, nil
}

// ListRoles returns paginated access roles for the active organization.
func (h *Handler) ListRoles(c *gin.Context) (any, error) {
	organization, err := permissionOrganizationContext(c)
	if err != nil {
		return nil, err
	}
	page := pagination.FromContext(c)
	roles, total, err := h.service.ListRoles(c.Request.Context(), organization, page.GetPage(), page.GetPerPage())
	if err != nil {
		return nil, handler.Fail("Failed to list access roles", err)
	}
	paginator := pagination.NewPaginator(roles, total, page.GetPage(), page.GetPerPage())
	paginator.SetPath(c.Request.URL.Path)
	return paginator, nil
}

// GetRole returns one active-organization access role.
func (h *Handler) GetRole(c *gin.Context) (any, error) {
	organization, roleID, err := permissionContextAndID(c, "id")
	if err != nil {
		return nil, err
	}
	role, err := h.service.GetRole(c.Request.Context(), organization, roleID)
	return role, handler.Fail("Access role not found", err)
}

// CreateRole creates one access role.
func (h *Handler) CreateRole(c *gin.Context) (any, error) {
	organization, err := permissionOrganizationContext(c)
	if err != nil {
		return nil, err
	}
	var request CreateAccessRoleRequest
	if err = decodeValidated(c, &request); err != nil {
		return nil, err
	}
	role, err := h.service.CreateRole(c.Request.Context(), organization, &request)
	return handler.Created(role), handler.Fail("Failed to create access role", err)
}

// UpdateRole changes one access role without changing its slug.
func (h *Handler) UpdateRole(c *gin.Context) (any, error) {
	organization, roleID, err := permissionContextAndID(c, "id")
	if err != nil {
		return nil, err
	}
	var request UpdateAccessRoleRequest
	if err = decodeValidated(c, &request); err != nil {
		return nil, err
	}
	role, err := h.service.UpdateRole(c.Request.Context(), organization, roleID, &request)
	return role, handler.Fail("Failed to update access role", err)
}

// DeleteRole removes a role and its assignments.
func (h *Handler) DeleteRole(c *gin.Context) (any, error) {
	organization, roleID, err := permissionContextAndID(c, "id")
	if err != nil {
		return nil, err
	}
	err = h.service.DeleteRole(c.Request.Context(), organization, roleID)
	return handler.NoContent(), handler.Fail("Failed to delete access role", err)
}

// GetMemberRoles returns one member's access-role IDs.
func (h *Handler) GetMemberRoles(c *gin.Context) (any, error) {
	organization, memberID, err := permissionContextAndID(c, "member_id")
	if err != nil {
		return nil, err
	}
	assignment, err := h.service.MemberRoles(c.Request.Context(), organization, memberID)
	return assignment, handler.Fail("Failed to read member access roles", err)
}

// ReplaceMemberRoles atomically replaces one member's access-role IDs.
func (h *Handler) ReplaceMemberRoles(c *gin.Context) (any, error) {
	organization, memberID, err := permissionContextAndID(c, "member_id")
	if err != nil {
		return nil, err
	}
	var request ReplaceMemberAccessRolesRequest
	if err = decodeValidated(c, &request); err != nil {
		return nil, err
	}
	assignment, err := h.service.ReplaceMemberRoles(c.Request.Context(), organization, memberID, &request)
	return assignment, handler.Fail("Failed to replace member access roles", err)
}

// decodeValidated binds a JSON body, then applies the request's catalog-aware field checks.
func decodeValidated(c *gin.Context, request interface{ validationErrors() map[string][]string }) error {
	if err := handler.DecodeJSON(c, request); err != nil {
		return err
	}
	return handler.Invalid(request.validationErrors())
}

func permissionOrganizationContext(c *gin.Context) (domain.OrganizationContext, error) {
	organization, ok := domain.OrganizationContextFromContext(c.Request.Context())
	if !ok {
		return domain.OrganizationContext{}, handler.Fail(
			"Organization context required",
			domain.ErrOrganizationContextRequired,
		)
	}
	return organization, nil
}

func permissionContextAndID(c *gin.Context, parameter string) (domain.OrganizationContext, uint, error) {
	organization, err := permissionOrganizationContext(c)
	if err != nil {
		return domain.OrganizationContext{}, 0, err
	}
	id, err := handler.PathID(c, parameter)
	return organization, id, err
}
