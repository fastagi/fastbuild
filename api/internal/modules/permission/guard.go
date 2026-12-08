package permission

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// Guard adapts the domain authorizer to route middleware without global state.
type Guard struct {
	authorizer domain.PermissionAuthorizer

	// required remembers every key handed to Require so startup validation can compare the keys
	// routes depend on with the catalog. Routes are assembled once, but the lock keeps a guard
	// shared by concurrent test routers safe.
	mu       sync.Mutex
	required map[domain.PermissionKey]struct{}
	catalog  *Catalog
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
	g.remember(permission)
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

func (g *Guard) remember(permission domain.PermissionKey) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.required == nil {
		g.required = make(map[domain.PermissionKey]struct{})
	}
	g.required[permission] = struct{}{}
}

// RequiredKeys returns every key routes have asked this guard to enforce, in lexical order.
func (g *Guard) RequiredKeys() []domain.PermissionKey {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	keys := make([]domain.PermissionKey, 0, len(g.required))
	for key := range g.required {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// UnknownRequiredKeys reports each required key the catalog does not contain. Such a route can
// never be authorized: the service fails closed for an unregistered key on every request.
func UnknownRequiredKeys(required []domain.PermissionKey, catalog *Catalog) []preflight.Problem {
	var problems []preflight.Problem
	for _, key := range required {
		if catalog.Contains(key) {
			continue
		}
		problems = append(problems, preflight.Problem{
			Code:    preflight.CodePermissionKeyUnknown,
			Owner:   config.StarterPermission,
			Message: fmt.Sprintf("permission key %q is required by a route guard but is not in the permission catalog", key),
			Hint:    "add the key to the catalog passed to permission.NewCatalog, or fix the key at the Require call",
		})
	}
	return problems
}

func abortPermission(c *gin.Context, err error) {
	descriptor := response.DefaultErrorMapper.Resolve(err)
	message := "Permission check failed"
	if errors.Is(err, domain.ErrPermissionDenied) {
		message = "Permission denied"
	}
	response.AbortWithCode(c, descriptor.StatusCode, descriptor.ErrorCode, message)
}
