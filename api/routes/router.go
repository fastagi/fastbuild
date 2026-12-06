package routes

import (
	"fmt"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/internal/starter"
)

// Setup configures all application routes using the fluent router API
func Setup(engine *gin.Engine, starters *starter.Registry) *router.Router {
	r := router.New(engine)

	// Let modules extend router middleware without editing the core route setup.
	starters.RegisterMiddleware(r)

	// Root endpoint - Welcome page
	RegisterWelcome(engine)

	// Register V1 API Routes
	r.Group("/v1", func(api *router.Router) {
		RegisterAPI(api, starters)
	})

	// A declared permission key must resolve to a guard before any request is served. Like an
	// unknown middleware name, a bad declaration stops assembly so it cannot fail open.
	if err := r.ValidatePermissions(); err != nil {
		panic(fmt.Sprintf("routes: invalid route permission declarations:\n%v", err))
	}

	return r
}
