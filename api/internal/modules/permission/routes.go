package permission

import (
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/pkg/handler"
)

// RegisterRoutes attaches permission routes behind authentication and organization context.
func (h *Handler) RegisterRoutes(r *router.Router) {
	r.Group("", func(auth *router.Router) {
		auth.WithMiddleware("auth", "organization_context")
		auth.GET("/permission-context", handler.Wrap(h.GetEffective)).Name("permission-context.show")
		auth.GET("/permissions", handler.Wrap(h.ListPermissions)).Name("permissions.index")
		auth.GET("/access-roles", handler.Wrap(h.ListRoles)).Name("access-roles.index")
		auth.POST("/access-roles", handler.Wrap(h.CreateRole)).Name("access-roles.store")
		auth.GET("/access-roles/:id", handler.Wrap(h.GetRole)).Name("access-roles.show").WhereNumber("id")
		auth.PATCH("/access-roles/:id", handler.Wrap(h.UpdateRole)).Name("access-roles.update").WhereNumber("id")
		auth.DELETE("/access-roles/:id", handler.Wrap(h.DeleteRole)).Name("access-roles.destroy").WhereNumber("id")
		auth.GET("/organization-members/:member_id/access-roles", handler.Wrap(h.GetMemberRoles)).
			Name("member-access-roles.show").
			WhereNumber("member_id")
		auth.PUT("/organization-members/:member_id/access-roles", handler.Wrap(h.ReplaceMemberRoles)).
			Name("member-access-roles.update").
			WhereNumber("member_id")
	})
}
