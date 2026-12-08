package assembly

import (
	"context"

	"github.com/fastagi/fastbuild/api/internal/infra/events"
	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// Module is the minimal assembly seam shared by all FastBuild modules.
// Optional capabilities are expressed via narrower interfaces below.
type Module interface {
	// Name returns the unique name of the module.
	Name() string
}

// ActivationModule installs runtime hooks only when its owning starter is selected.
type ActivationModule interface {
	Module
	Activate() error
}

// ShutdownModule finishes background work after the HTTP server stops taking requests and before
// shared resources such as the database close.
type ShutdownModule interface {
	Module
	Shutdown(ctx context.Context) error
}

// RouteModule registers HTTP routes for a module.
type RouteModule interface {
	Module
	RegisterRoutes(r *router.Router)
}

// MiddlewareModule registers middleware aliases or groups for a module.
type MiddlewareModule interface {
	Module
	RegisterMiddleware(r *router.Router)
}

// EventModule registers event subscribers for a module.
type EventModule interface {
	Module
	RegisterEvents(bus *events.EventBus)
}

// ErrorModule maps the module's domain errors to public HTTP status codes and error codes, so a
// starter owns its error contract without editing core bootstrap.
type ErrorModule interface {
	Module
	RegisterErrorMappings(mapper *response.ErrorMapper)
}

// PreflightModule reports assembly problems only the module can see, such as a permission key a
// route requires that its catalog does not contain. It runs after routes are registered, must not
// touch the network or the database, and returns every problem it finds.
type PreflightModule interface {
	Module
	Preflight() []preflight.Problem
}
