package permission

import (
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/pkg/handler"
)

// RegisterMiddleware makes the guard the enforcer of every route-declared permission key. The
// guard reads the verified membership, so protected routes must run both named middleware.
func (h *Handler) RegisterMiddleware(r *router.Router) {
	r.PermissionEnforcer(routeEnforcer{guard: h.guard}, "auth", "organization_context")
}

// RegisterRoutes attaches permission routes behind authentication and organization context.
// Declared keys are enforced before the handler; the service repeats every check.
func (h *Handler) RegisterRoutes(r *router.Router) {
	r.Group("", func(auth *router.Router) {
		auth.WithMiddleware("auth", "organization_context")
		// The effective context needs only the current membership.
		auth.GET("/permission-context", handler.Wrap(h.GetEffective)).Name("permission-context.show")
		auth.GET("/permissions", handler.Wrap(h.ListPermissions)).Name("permissions.index").
			RequirePermission(PermissionRolesRead)
		auth.GET("/access-roles", handler.Wrap(h.ListRoles)).Name("access-roles.index").
			RequirePermission(PermissionRolesRead)
		auth.POST("/access-roles", handler.Wrap(h.CreateRole)).Name("access-roles.store").
			RequirePermission(PermissionRolesManage)
		auth.GET("/access-roles/:id", handler.Wrap(h.GetRole)).Name("access-roles.show").WhereNumber("id").
			RequirePermission(PermissionRolesRead)
		auth.PATCH("/access-roles/:id", handler.Wrap(h.UpdateRole)).Name("access-roles.update").WhereNumber("id").
			RequirePermission(PermissionRolesManage)
		auth.DELETE("/access-roles/:id", handler.Wrap(h.DeleteRole)).Name("access-roles.destroy").WhereNumber("id").
			RequirePermission(PermissionRolesManage)
		auth.GET("/organization-members/:member_id/access-roles", handler.Wrap(h.GetMemberRoles)).
			Name("member-access-roles.show").
			WhereNumber("member_id").
			RequirePermission(PermissionAssignmentsRead)
		auth.PUT("/organization-members/:member_id/access-roles", handler.Wrap(h.ReplaceMemberRoles)).
			Name("member-access-roles.update").
			WhereNumber("member_id").
			RequirePermission(PermissionAssignmentsManage)
	})
}
