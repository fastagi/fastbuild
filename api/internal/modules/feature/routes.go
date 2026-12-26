package feature

import "github.com/fastagi/fastbuild/api/internal/infra/router"

// RegisterMiddleware gives every request an evaluation scope, so any module's flag checks share
// one override query per request. It runs before authentication and reads nothing.
func (h *Handler) RegisterMiddleware(r *router.Router) {
	r.Use(EvaluationScopeMiddleware())
}

// RegisterRoutes attaches feature flag management for the active organization: members read,
// owners and admins change the organization's override.
func (h *Handler) RegisterRoutes(r *router.Router) {
	r.Group("", func(scoped *router.Router) {
		scoped.WithMiddleware("auth", "organization_context")
		scoped.GET("/feature-flags", h.List).Name("feature-flags.index")
		scoped.PUT("/feature-flags/:name/override", h.SetOrganizationOverride).
			Name("feature-flag-override.update")
		scoped.DELETE("/feature-flags/:name/override", h.DeleteOrganizationOverride).
			Name("feature-flag-override.destroy")
	})
}
