package routes

import (
	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/internal/starter"
)

// Setup configures all application routes using the fluent router API. It is strict: an unknown
// middleware name or a conflicting route panics at the registration that causes it.
func Setup(engine *gin.Engine, starters *starter.Registry) *router.Router {
	return assemble(router.New(engine), engine, starters)
}

// Assemble configures the same routes as Setup but collects every assembly problem instead of
// panicking at the first. A defective registration is left out of the engine, so the caller must
// not serve it when the returned list is not empty.
func Assemble(engine *gin.Engine, starters *starter.Registry) (*router.Router, []preflight.Problem) {
	r := assemble(router.NewCollecting(engine), engine, starters)
	return r, r.Problems()
}

func assemble(r *router.Router, engine *gin.Engine, starters *starter.Registry) *router.Router {
	// Let modules extend router middleware without editing the core route setup.
	starters.RegisterMiddleware(r)

	// Root endpoint - Welcome page
	RegisterWelcome(engine)

	// Register V1 API Routes
	r.Group("/v1", func(api *router.Router) {
		RegisterAPI(api, starters)
	})

	// A declared permission key must resolve to a guard before any request is served. Like an
	// unknown middleware name, a bad declaration stops a strict assembly and is reported by a
	// collecting one, so it cannot fail open.
	r.ResolvePermissions()

	return r
}
