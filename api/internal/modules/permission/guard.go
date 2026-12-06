package permission

import (
	"errors"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// Guard adapts the domain authorizer to route middleware without global state.
type Guard struct {
	authorizer domain.PermissionAuthorizer
	catalog    *Catalog
}

// NewGuard creates a permission route guard factory over the code-owned catalog.
func NewGuard(authorizer domain.PermissionAuthorizer, catalog *Catalog) *Guard {
	return &Guard{authorizer: authorizer, catalog: catalog}
}

// Known reports exact catalog registration, so route assembly rejects an unregistered key.
func (g *Guard) Known(permission domain.PermissionKey) bool {
	return g != nil && g.catalog.Contains(permission)
}

// routeEnforcer adapts the guard to the router, which carries declared keys as text.
type routeEnforcer struct {
	guard *Guard
}

var _ router.PermissionEnforcer = routeEnforcer{}

func (e routeEnforcer) Known(permission string) bool {
	return e.guard.Known(domain.PermissionKey(permission))
}

func (e routeEnforcer) Require(permission string) gin.HandlerFunc {
	return e.guard.Require(domain.PermissionKey(permission))
}

// Require returns middleware for one exact registered permission.
func (g *Guard) Require(permission domain.PermissionKey) gin.HandlerFunc {
	return func(c *gin.Context) {
		organization, ok := domain.OrganizationContextFromContext(c.Request.Context())
		if !ok {
			abortPermission(c, domain.ErrOrganizationContextRequired)
			return
		}
		if g == nil || g.authorizer == nil {
			abortPermission(c, domain.ErrServiceUnavailable)
			return
		}
		if err := g.authorizer.Authorize(c.Request.Context(), organization, permission); err != nil {
			abortPermission(c, err)
			return
		}
		c.Next()
	}
}

func abortPermission(c *gin.Context, err error) {
	descriptor := response.DefaultErrorMapper.Resolve(err)
	message := "Permission check failed"
	if errors.Is(err, domain.ErrPermissionDenied) {
		message = "Permission denied"
	}
	response.AbortWithCode(c, descriptor.StatusCode, descriptor.ErrorCode, message)
}
