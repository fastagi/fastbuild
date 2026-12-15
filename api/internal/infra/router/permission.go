package router

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// PermissionKey is a typed, self-validating permission key such as domain.PermissionKey. The
// router accepts this interface instead of a string so a declaration cannot be an untyped literal,
// and instead of the domain type because infrastructure does not import the domain layer.
type PermissionKey interface {
	// IsValid reports whether the key uses the canonical lowercase dotted grammar.
	IsValid() bool
	// String returns the exact key text.
	String() string
}

// PermissionEnforcer turns a declared permission key into a pre-handler guard. The permission
// starter registers the one enforcer of an assembly; the router never decides authorization itself.
type PermissionEnforcer interface {
	// Known reports whether the key is registered in the code-owned permission catalog.
	Known(permission string) bool
	// Require returns the guard that aborts the request unless the caller holds the permission.
	Require(permission string) gin.HandlerFunc
}

// RouteDeclaration is the authorization metadata one registered route declares.
type RouteDeclaration struct {
	Method string
	Path   string
	// RequiredPermission is the declared key, or "" when the route declares none.
	RequiredPermission string
}

// permissionRegistry is the state shared by every group of one router tree.
type permissionRegistry struct {
	enforcer           PermissionEnforcer
	requiredMiddleware []string
	routes             []*Route
}

// RequirePermission declares the exact permission key this route requires. The declaration is
// route metadata (see Router.Declarations) and is enforced through the registered
// PermissionEnforcer before route guards and the handler run. It replaces a group default.
//
// A declared key never fails open: a malformed key panics here, ValidatePermissions rejects an
// unknown key or a route missing the middleware the enforcer needs during assembly, and a request
// reaching a route whose guard was never resolved is answered with 503.
func (r *Route) RequirePermission(permission PermissionKey) *Route {
	r.permission = declaredPermission(permission, fmt.Sprintf("route %s %s", r.method, r.path))
	r.permissionGuard = nil
	return r
}

// RequirePermission sets the permission key required by every route registered on this group, and
// on groups created from it, after this call. A route may replace it with Route.RequirePermission.
func (r *Router) RequirePermission(permission PermissionKey) *Router {
	r.permission = declaredPermission(permission, fmt.Sprintf("group %q", r.prefix))
	return r
}

// declaredPermission returns the key text, panicking during assembly on a missing or malformed
// key so a bad declaration can never be mistaken for "no permission required".
func declaredPermission(permission PermissionKey, owner string) string {
	if permission == nil {
		panic(fmt.Sprintf("router: %s declares a nil permission key", owner))
	}
	key := permission.String()
	if key == "" || !permission.IsValid() {
		panic(fmt.Sprintf("router: %s declares permission %q, which is not a canonical lowercase dotted key", owner, key))
	}
	return key
}

// PermissionEnforcer registers the enforcer for declared permission keys together with the named
// middleware (WithMiddleware names) a protected route must run first, because the enforcer reads
// the identity and tenant context they establish. Registering a second enforcer panics.
func (r *Router) PermissionEnforcer(enforcer PermissionEnforcer, requiredMiddleware ...string) *Router {
	if enforcer == nil {
		panic("router: permission enforcer must not be nil")
	}
	if r.permissions.enforcer != nil {
		panic("router: a permission enforcer is already registered")
	}
	r.permissions.enforcer = enforcer
	r.permissions.requiredMiddleware = append([]string(nil), requiredMiddleware...)
	return r
}

// ValidatePermissions resolves the guard of every route that declares a permission. It must run
// once after all routes are registered. It fails when a declared key is unknown to the enforcer,
// when no enforcer is registered, when a route lacks the middleware the enforcer requires, or when
// a route is registered in a way that cannot be guarded. A malformed key already panicked when it
// was declared.
func (r *Router) ValidatePermissions() error {
	failures := r.resolvePermissions()
	errs := make([]error, 0, len(failures))
	for _, failure := range failures {
		errs = append(errs, failure.err)
	}
	return errors.Join(errs...)
}

// ResolvePermissions runs ValidatePermissions the way the router's mode demands: a strict router
// panics on the first assembly with a bad declaration, like an unknown middleware name, and a
// collecting router records one problem per failure so they are reported with every other defect.
// Either way a route whose guard was not resolved answers 503, so a bad declaration cannot fail
// open.
func (r *Router) ResolvePermissions() {
	failures := r.resolvePermissions()
	if len(failures) == 0 {
		return
	}
	if !r.state.collecting {
		errs := make([]error, 0, len(failures))
		for _, failure := range failures {
			errs = append(errs, failure.err)
		}
		panic(fmt.Sprintf("router: invalid route permission declarations:\n%v", errors.Join(errs...)))
	}
	for _, failure := range failures {
		r.report(preflight.Problem{
			Code:    preflight.CodePermissionDeclaration,
			Owner:   failure.route.router.owner,
			Message: failure.err.Error(),
			Hint:    "declare a key from the permission catalog on a route that runs the middleware the enforcer requires",
		})
	}
}

type permissionFailure struct {
	route *Route
	err   error
}

func (r *Router) resolvePermissions() []permissionFailure {
	registry := r.permissions
	var failures []permissionFailure
	fail := func(route *Route, format string, args ...any) {
		failures = append(failures, permissionFailure{route: route, err: fmt.Errorf(format, args...)})
	}
	for _, route := range registry.routes {
		if route.permission == "" {
			continue
		}
		label := fmt.Sprintf("route %s %s requires permission %q", route.method, route.path, route.permission)
		switch {
		case !route.guarded:
			fail(route, "%s but is registered with Match or Any, which cannot be guarded", label)
			continue
		case registry.enforcer == nil:
			fail(route, "%s but no permission enforcer is registered (is the permission starter selected?)", label)
			continue
		case !registry.enforcer.Known(route.permission):
			fail(route, "%s, which is not registered in the permission catalog", label)
			continue
		}
		missing := false
		for _, name := range registry.requiredMiddleware {
			if !slices.Contains(route.middlewareNames, name) {
				fail(route, "%s but does not run the %q middleware", label, name)
				missing = true
			}
		}
		if missing {
			continue
		}
		guard := registry.enforcer.Require(route.permission)
		if guard == nil {
			fail(route, "%s but the enforcer returned no guard", label)
			continue
		}
		route.permissionGuard = guard
	}
	return failures
}

// Declarations returns the authorization metadata of every registered route, sorted by path and
// then method. A Match route is reported once per method.
func (r *Router) Declarations() []RouteDeclaration {
	declarations := make([]RouteDeclaration, 0, len(r.permissions.routes))
	for _, route := range r.permissions.routes {
		methods := strings.Split(route.method, "|")
		for _, method := range methods {
			declarations = append(declarations, RouteDeclaration{
				Method:             method,
				Path:               route.path,
				RequiredPermission: route.permission,
			})
		}
	}
	sort.SliceStable(declarations, func(i, j int) bool {
		if declarations[i].Path == declarations[j].Path {
			return declarations[i].Method < declarations[j].Method
		}
		return declarations[i].Path < declarations[j].Path
	})
	return declarations
}

// enforcePermission runs the resolved guard and reports whether the request may continue.
func (rt *Route) enforcePermission(c *gin.Context) bool {
	if rt.permissionGuard == nil {
		// Assembly skipped ValidatePermissions; refuse rather than serve an unchecked route.
		response.AbortWithCode(c, http.StatusServiceUnavailable, response.ErrorCodeServiceUnavailable, "Permission check failed")
		return false
	}
	rt.permissionGuard(c)
	return !c.IsAborted()
}
