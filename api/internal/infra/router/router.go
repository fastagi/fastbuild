package router

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// Handler is an alias for gin.HandlerFunc
type Handler = gin.HandlerFunc

// Middleware is an alias for gin.HandlerFunc
type Middleware = gin.HandlerFunc

// Route represents a single route definition
type Route struct {
	method      string
	path        string
	handler     Handler
	name        string
	middleware  []Middleware
	router      *Router
	constraints map[string]*regexp.Regexp
	// detached marks a route a collecting router refused to register; see Router.addRoute.
	detached bool

	// permission is the declared required permission key; see permission.go.
	permission      string
	permissionGuard Middleware
	// middlewareNames are the named middleware applied to the owning group when the route was
	// registered, which is exactly the set Gin runs for it.
	middlewareNames []string
	// guarded reports whether requests pass through wrapHandler, the only place a declared
	// permission is enforced.
	guarded bool
}

// Shared constraint patterns are compiled once per process.
var (
	numberConstraint       = regexp.MustCompile(`^\d+$`)
	alphaConstraint        = regexp.MustCompile(`^[a-zA-Z]+$`)
	alphaNumericConstraint = regexp.MustCompile(`^[a-zA-Z0-9]+$`)
	uuidConstraint         = regexp.MustCompile(
		`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`,
	)
)

// Name sets the route name for URL generation
//
// A name must identify one route. Reusing a name keeps the latest route for URL generation and is
// reported through Router.Problems.
func (r *Route) Name(name string) *Route {
	r.name = name
	if r.router == nil || r.detached {
		return r
	}
	if existing, taken := r.router.namedRoutes[name]; taken && existing != r {
		r.router.report(preflight.Problem{
			Code:  preflight.CodeRouteDuplicateName,
			Owner: r.router.owner,
			Message: fmt.Sprintf(
				"route name %q is used by %s %s (%s) and %s %s",
				name, existing.method, existing.path, existing.router.owner, r.method, r.path,
			),
			Hint: "give each route a unique name",
		})
	}
	r.router.namedRoutes[name] = r
	return r
}

// Middleware adds pre-handler guards to this specific route. Guards run in order after the group
// middleware and before the handler, and a guard that aborts stops the request. They are not
// wrapped around the handler: code after c.Next() in a guard runs before the handler does, so
// middleware that must observe the response belongs on the group (Router.Middleware).
func (r *Route) Middleware(middleware ...Middleware) *Route {
	r.middleware = append(r.middleware, middleware...)
	return r
}

// Router wraps gin.Engine/RouterGroup with a fluent API
type Router struct {
	engine           *gin.Engine
	group            *gin.RouterGroup
	prefix           string
	middleware       []Middleware
	namedRoutes      map[string]*Route
	parent           *Router
	middlewareGroups map[string][]Middleware
	middlewareAlias  map[string]Middleware
	globalPatterns   map[string]string
	// owner names the starter whose registration code is running; see OwnedBy.
	owner string
	// state is shared by every group derived from one root router.
	state *assemblyState

	// middlewareNames records WithMiddleware names applied to this group and its ancestors.
	middlewareNames []string
	// permission is the group default for routes registered after RequirePermission.
	permission string
	// permissions is shared by every group of one router tree.
	permissions *permissionRegistry
}

// assemblyState records what one router tree has assembled so defects can be reported together.
type assemblyState struct {
	collecting       bool
	problems         []preflight.Problem
	routes           map[string]*Route // "METHOD /path"
	shapes           map[string]*Route // "METHOD /path" with parameter names erased
	middlewareOwners map[string]string
}

// New creates a strict Router wrapping a gin.Engine: an unknown middleware name or a conflicting
// route panics at the registration that causes it.
func New(engine *gin.Engine) *Router {
	return &Router{
		engine:           engine,
		group:            &engine.RouterGroup,
		namedRoutes:      make(map[string]*Route),
		middlewareGroups: make(map[string][]Middleware),
		middlewareAlias:  make(map[string]Middleware),
		globalPatterns:   make(map[string]string),
		owner:            preflight.OwnerCore,
		state: &assemblyState{
			routes:           make(map[string]*Route),
			shapes:           make(map[string]*Route),
			middlewareOwners: make(map[string]string),
		},
		permissions: &permissionRegistry{},
	}
}

// NewCollecting creates a Router that records assembly defects instead of panicking at the first
// one, so a caller can report all of them together. A defective registration is skipped (an unknown
// middleware name protects nothing), so the caller MUST read Problems after assembly and refuse to
// serve the engine when it is not empty.
func NewCollecting(engine *gin.Engine) *Router {
	r := New(engine)
	r.state.collecting = true
	return r
}

// OwnedBy returns a view of this router that attributes later registrations to owner, normally the
// starter name. Groups created from the view inherit the owner.
func (r *Router) OwnedBy(owner string) *Router {
	if r == nil {
		return nil
	}
	view := *r
	view.middleware = append([]Middleware{}, r.middleware...)
	view.middlewareNames = append([]string(nil), r.middlewareNames...)
	if owner != "" {
		view.owner = owner
	}
	return &view
}

// Problems returns every assembly defect recorded so far in deterministic order. A strict router
// records only the defects it does not panic on (reused route and middleware names).
func (r *Router) Problems() []preflight.Problem {
	problems := append([]preflight.Problem(nil), r.state.problems...)
	preflight.Sort(problems)
	return problems
}

func (r *Router) report(problem preflight.Problem) {
	r.state.problems = append(r.state.problems, problem)
}

// Group creates a new route group with shared attributes
func (r *Router) Group(prefix string, fn func(*Router)) *Router {
	child := &Router{
		engine:           r.engine,
		group:            r.group.Group(prefix),
		prefix:           r.prefix + prefix,
		middleware:       append([]Middleware{}, r.middleware...),
		namedRoutes:      r.namedRoutes,
		parent:           r,
		middlewareGroups: r.middlewareGroups,
		middlewareAlias:  r.middlewareAlias,
		globalPatterns:   r.globalPatterns,
		owner:            r.owner,
		state:            r.state,
		middlewareNames:  append([]string(nil), r.middlewareNames...),
		permission:       r.permission,
		permissions:      r.permissions,
	}
	fn(child)
	return r
}

// Prefix creates a group with only prefix (no callback)
func (r *Router) Prefix(prefix string) *Router {
	return &Router{
		engine:           r.engine,
		group:            r.group.Group(prefix),
		prefix:           r.prefix + prefix,
		middleware:       append([]Middleware{}, r.middleware...),
		namedRoutes:      r.namedRoutes,
		parent:           r,
		middlewareGroups: r.middlewareGroups,
		middlewareAlias:  r.middlewareAlias,
		globalPatterns:   r.globalPatterns,
		owner:            r.owner,
		state:            r.state,
		middlewareNames:  append([]string(nil), r.middlewareNames...),
		permission:       r.permission,
		permissions:      r.permissions,
	}
}

// Middleware adds middleware to all routes in this group
func (r *Router) Middleware(middleware ...Middleware) *Router {
	r.middleware = append(r.middleware, middleware...)
	// Apply to gin group
	r.group.Use(middleware...)
	return r
}

// Use is an alias for Middleware (gin-style)
func (r *Router) Use(middleware ...Middleware) *Router {
	return r.Middleware(middleware...)
}

// GET registers a GET route
func (r *Router) GET(path string, handler Handler) *Route {
	return r.addRoute(http.MethodGet, path, handler)
}

// POST registers a POST route
func (r *Router) POST(path string, handler Handler) *Route {
	return r.addRoute(http.MethodPost, path, handler)
}

// PUT registers a PUT route
func (r *Router) PUT(path string, handler Handler) *Route {
	return r.addRoute(http.MethodPut, path, handler)
}

// PATCH registers a PATCH route
func (r *Router) PATCH(path string, handler Handler) *Route {
	return r.addRoute(http.MethodPatch, path, handler)
}

// DELETE registers a DELETE route
func (r *Router) DELETE(path string, handler Handler) *Route {
	return r.addRoute(http.MethodDelete, path, handler)
}

// OPTIONS registers an OPTIONS route
func (r *Router) OPTIONS(path string, handler Handler) *Route {
	return r.addRoute(http.MethodOptions, path, handler)
}

// HEAD registers a HEAD route
func (r *Router) HEAD(path string, handler Handler) *Route {
	return r.addRoute(http.MethodHead, path, handler)
}

// Any registers a route for all HTTP methods
func (r *Router) Any(path string, handler Handler) *Route {
	route := r.addRoute("ANY", path, handler)
	// The handler below serves every real method without wrapHandler, so ValidatePermissions
	// rejects a permission declared on this route.
	route.guarded = false
	r.group.Any(path, handler)
	return route
}

// Match registers a route for specific HTTP methods
func (r *Router) Match(methods []string, path string, handler Handler) *Route {
	route := &Route{
		method:          strings.Join(methods, "|"),
		path:            r.prefix + path,
		handler:         handler,
		router:          r,
		permission:      r.permission,
		middlewareNames: append([]string(nil), r.middlewareNames...),
	}
	// Match bypasses wrapHandler, so ValidatePermissions rejects a permission declared here.
	r.permissions.routes = append(r.permissions.routes, route)
	for _, method := range methods {
		r.group.Handle(method, path, handler)
	}
	return route
}

// addRoute adds a route to the router
func (r *Router) addRoute(method, path string, handler Handler) *Route {
	route := &Route{
		method:          method,
		path:            r.prefix + path,
		handler:         handler,
		router:          r,
		constraints:     make(map[string]*regexp.Regexp),
		permission:      r.permission,
		middlewareNames: append([]string(nil), r.middlewareNames...),
		guarded:         true,
	}
	if !r.state.collecting {
		// Register with a wrapper that will apply constraints
		r.group.Handle(method, path, route.wrapHandler())
		r.permissions.routes = append(r.permissions.routes, route)
		return route
	}

	// Collecting mode: report the defect and leave the route out of the engine, so one bad
	// registration cannot hide the ones after it.
	key := method + " " + route.path
	shape := method + " " + routeShape(route.path)
	if existing, duplicate := r.state.routes[key]; duplicate {
		route.detached = true
		r.report(preflight.Problem{
			Code:    preflight.CodeRouteDuplicate,
			Owner:   r.owner,
			Message: fmt.Sprintf("%s is registered more than once (first by %s)", key, existing.router.owner),
			Hint:    "remove one registration or change its method or path",
		})
		return route
	}
	if existing, ambiguous := r.state.shapes[shape]; ambiguous {
		route.detached = true
		r.report(preflight.Problem{
			Code:  preflight.CodeRouteAmbiguous,
			Owner: r.owner,
			Message: fmt.Sprintf(
				"%s matches the same requests as %s %s (%s)",
				key, existing.method, existing.path, existing.router.owner,
			),
			Hint: "two routes may not differ only by parameter name; merge them or change a static segment",
		})
		return route
	}
	if conflict := r.tryHandle(method, path, route.wrapHandler()); conflict != "" {
		route.detached = true
		r.report(preflight.Problem{
			Code:    preflight.CodeRouteConflict,
			Owner:   r.owner,
			Message: fmt.Sprintf("%s cannot be registered: %s", key, conflict),
			Hint:    "change the path so it does not collide with an existing route or wildcard",
		})
		return route
	}
	r.state.routes[key] = route
	r.state.shapes[shape] = route
	r.permissions.routes = append(r.permissions.routes, route)
	return route
}

// tryHandle registers a route and returns the engine's refusal, if any, as text. Gin reports
// conflicts it detects itself (wildcards, routes registered directly on the engine) by panicking.
func (r *Router) tryHandle(method, path string, handler Handler) (conflict string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			conflict = fmt.Sprint(recovered)
		}
	}()
	r.group.Handle(method, path, handler)
	return ""
}

// routeShape erases parameter names, so "/users/:id" and "/users/:name" compare equal.
func routeShape(path string) string {
	segments := strings.Split(path, "/")
	for index, segment := range segments {
		switch {
		case strings.HasPrefix(segment, ":"):
			segments[index] = ":"
		case strings.HasPrefix(segment, "*"):
			segments[index] = "*"
		}
	}
	return strings.Join(segments, "/")
}

// wrapHandler wraps the handler with constraint middleware
func (rt *Route) wrapHandler() Handler {
	return func(c *gin.Context) {
		if rt.name != "" {
			c.Set("route_name", rt.name)
		}

		// Apply constraints
		for param, pattern := range rt.constraints {
			if value := c.Param(param); value != "" && !pattern.MatchString(value) {
				response.AbortNotFound(c, fmt.Sprintf("Invalid parameter: %s", param))
				return
			}
		}
		// Enforce the declared permission before any route guard or the handler.
		if rt.permission != "" && !rt.enforcePermission(c) {
			return
		}
		// Apply route-specific guards; see Route.Middleware for the ordering contract.
		for _, mw := range rt.middleware {
			mw(c)
			if c.IsAborted() {
				return
			}
		}
		// Call actual handler
		rt.handler(c)
	}
}

// ResourceController defines the interface for RESTful resource controllers
type ResourceController interface {
	Index(c *gin.Context)
	Show(c *gin.Context)
	Store(c *gin.Context)
	Update(c *gin.Context)
	Destroy(c *gin.Context)
}

// ResourceOptions configures which actions to include/exclude
type ResourceOptions struct {
	Only   []string
	Except []string
	Names  map[string]string
	Param  string
}

// Resource registers RESTful resource routes
// Generates: GET /, GET /:id, POST /, PUT /:id, DELETE /:id
func (r *Router) Resource(name string, controller ResourceController, opts ...ResourceOptions) *Router {
	opt := ResourceOptions{Param: "id"}
	if len(opts) > 0 {
		opt = opts[0]
		if opt.Param == "" {
			opt.Param = "id"
		}
	}

	actions := map[string]struct {
		method  string
		path    string
		handler Handler
	}{
		"index":   {http.MethodGet, "", controller.Index},
		"store":   {http.MethodPost, "", controller.Store},
		"show":    {http.MethodGet, "/:" + opt.Param, controller.Show},
		"update":  {http.MethodPut, "/:" + opt.Param, controller.Update},
		"destroy": {http.MethodDelete, "/:" + opt.Param, controller.Destroy},
	}

	// Filter actions based on Only/Except
	allowed := make(map[string]bool)
	if len(opt.Only) > 0 {
		for _, a := range opt.Only {
			allowed[a] = true
		}
	} else {
		for a := range actions {
			allowed[a] = true
		}
	}
	for _, a := range opt.Except {
		delete(allowed, a)
	}

	// Register routes
	basePath := "/" + strings.Trim(name, "/")
	for actionName, action := range actions {
		if !allowed[actionName] {
			continue
		}
		fullPath := basePath + action.path
		routeName := name + "." + actionName
		if customName, ok := opt.Names[actionName]; ok {
			routeName = customName
		}
		r.addRoute(action.method, fullPath, action.handler).Name(routeName)
	}

	return r
}

// APIResource registers API resource routes (without create/edit)
func (r *Router) APIResource(name string, controller ResourceController, opts ...ResourceOptions) *Router {
	opt := ResourceOptions{
		Only: []string{"index", "show", "store", "update", "destroy"},
	}
	if len(opts) > 0 {
		opt = opts[0]
		if len(opt.Only) == 0 {
			opt.Only = []string{"index", "show", "store", "update", "destroy"}
		}
	}
	return r.Resource(name, controller, opt)
}

// Redirect registers a redirect route
func (r *Router) Redirect(from, to string, code ...int) *Route {
	status := http.StatusFound
	if len(code) > 0 {
		status = code[0]
	}
	return r.GET(from, func(c *gin.Context) {
		c.Redirect(status, to)
	})
}

// PermanentRedirect registers a 301 redirect route
func (r *Router) PermanentRedirect(from, to string) *Route {
	return r.Redirect(from, to, http.StatusMovedPermanently)
}

// Route returns a named route by name
func (r *Router) Route(name string) (*Route, bool) {
	route, ok := r.namedRoutes[name]
	return route, ok
}

// URL generates a URL for a named route
func (r *Router) URL(name string, params ...string) string {
	route, ok := r.namedRoutes[name]
	if !ok {
		return ""
	}
	path := route.path
	for i := 0; i < len(params)-1; i += 2 {
		placeholder := ":" + params[i]
		path = strings.Replace(path, placeholder, params[i+1], 1)
	}
	return path
}

// Fallback registers a fallback route for 404
func (r *Router) Fallback(handler Handler) {
	r.engine.NoRoute(handler)
}

// Static serves static files
func (r *Router) Static(relativePath, root string) {
	r.group.Static(relativePath, root)
}

// StaticFile serves a single static file
func (r *Router) StaticFile(relativePath, filepath string) {
	r.group.StaticFile(relativePath, filepath)
}

// Routes returns all named routes for debugging
func (r *Router) Routes() map[string]string {
	routes := make(map[string]string)
	for name, route := range r.namedRoutes {
		routes[name] = fmt.Sprintf("%s %s", route.method, route.path)
	}
	return routes
}

// ============================================
// Middleware Groups & Aliases
// ============================================

// MiddlewareGroup registers a named middleware group
func (r *Router) MiddlewareGroup(name string, middleware ...Middleware) *Router {
	r.claimMiddlewareName(name)
	r.middlewareGroups[name] = middleware
	return r
}

// AliasMiddleware registers a middleware alias
func (r *Router) AliasMiddleware(alias string, middleware Middleware) *Router {
	r.claimMiddlewareName(alias)
	r.middlewareAlias[alias] = middleware
	return r
}

// claimMiddlewareName reports a name registered twice: the later registration silently replaces
// (or, across a group and an alias, is shadowed by) the earlier one, which can swap a guard.
func (r *Router) claimMiddlewareName(name string) {
	if previous, taken := r.state.middlewareOwners[name]; taken {
		r.report(preflight.Problem{
			Code:    preflight.CodeMiddlewareDuplicate,
			Owner:   r.owner,
			Message: fmt.Sprintf("middleware name %q is registered more than once (first by %s)", name, previous),
			Hint:    "rename one registration; a middleware name must have exactly one owner",
		})
		return
	}
	r.state.middlewareOwners[name] = r.owner
}

// WithMiddleware applies middleware by name (group or alias).
// Unknown names panic during route assembly so authorization typos cannot fail open. A collecting
// router reports the name instead; its caller refuses to serve (see NewCollecting).
func (r *Router) WithMiddleware(names ...string) *Router {
	var middlewares []Middleware
	for _, name := range names {
		if group, ok := r.middlewareGroups[name]; ok {
			middlewares = append(middlewares, group...)
		} else if alias, ok := r.middlewareAlias[name]; ok {
			middlewares = append(middlewares, alias)
		} else if r.state.collecting {
			r.report(preflight.Problem{
				Code:    preflight.CodeMiddlewareUnregistered,
				Owner:   r.owner,
				Message: fmt.Sprintf("middleware %q is applied under %q but never registered", name, r.prefix),
				Hint:    "register it in RegisterMiddleware of an active starter, select the starter that owns it, or fix the name",
			})
		} else {
			panic(fmt.Sprintf("router: middleware %q is not registered", name))
		}
	}
	if len(middlewares) > 0 {
		r.group.Use(middlewares...)
	}
	r.middlewareNames = append(r.middlewareNames, names...)
	return r
}

// ============================================
// Parameter Constraints
// ============================================

// Pattern sets a global pattern for a route parameter
func (r *Router) Pattern(param, pattern string) *Router {
	r.globalPatterns[param] = pattern
	return r
}

// Where adds a constraint to a route parameter. The pattern is compiled here, during route
// registration, so an invalid pattern stops startup instead of failing the first request.
func (rt *Route) Where(param, pattern string) *Route {
	return rt.where(param, regexp.MustCompile(pattern))
}

func (rt *Route) where(param string, pattern *regexp.Regexp) *Route {
	if rt.constraints == nil {
		rt.constraints = make(map[string]*regexp.Regexp)
	}
	rt.constraints[param] = pattern
	return rt
}

// WhereNumber constrains parameter to numbers only
func (rt *Route) WhereNumber(params ...string) *Route {
	for _, param := range params {
		rt.where(param, numberConstraint)
	}
	return rt
}

// WhereAlpha constrains parameter to letters only
func (rt *Route) WhereAlpha(params ...string) *Route {
	for _, param := range params {
		rt.where(param, alphaConstraint)
	}
	return rt
}

// WhereAlphaNumeric constrains parameter to alphanumeric
func (rt *Route) WhereAlphaNumeric(params ...string) *Route {
	for _, param := range params {
		rt.where(param, alphaNumericConstraint)
	}
	return rt
}

// WhereUUID constrains parameter to UUID format
func (rt *Route) WhereUUID(params ...string) *Route {
	for _, param := range params {
		rt.where(param, uuidConstraint)
	}
	return rt
}

// WhereIn constrains parameter to specific values
func (rt *Route) WhereIn(param string, values ...string) *Route {
	pattern := "^(" + strings.Join(values, "|") + ")$"
	return rt.Where(param, pattern)
}
