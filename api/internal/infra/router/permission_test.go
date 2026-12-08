package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/pkg/response"
)

// testKey is a typed key in the domain grammar; the router accepts no untyped literal.
type testKey string

var testKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)+$`)

func (k testKey) IsValid() bool  { return testKeyPattern.MatchString(string(k)) }
func (k testKey) String() string { return string(k) }

// permissionDeniedCode is the stable error_code the permission starter's guard answers with.
const permissionDeniedCode = "PERMISSION.DENIED"

const (
	projectsRead   testKey = "projects.read"
	projectsManage testKey = "projects.manage"
)

// enforcerStub grants exactly the keys in granted and knows exactly the keys in known.
type enforcerStub struct {
	known   map[string]bool
	granted map[string]bool
	checked []string
}

func (e *enforcerStub) Known(permission string) bool { return e.known[permission] }

func (e *enforcerStub) Require(permission string) gin.HandlerFunc {
	return func(c *gin.Context) {
		e.checked = append(e.checked, permission)
		if !e.granted[permission] {
			response.AbortWithCode(c, http.StatusForbidden, permissionDeniedCode, "Permission denied")
			return
		}
		c.Next()
	}
}

func passthrough(c *gin.Context) { c.Next() }

func newPermissionRouter(enforcer PermissionEnforcer) (*gin.Engine, *Router) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	r := New(engine)
	r.AliasMiddleware("auth", passthrough)
	r.MiddlewareGroup("organization_context", passthrough)
	if enforcer != nil {
		r.PermissionEnforcer(enforcer, "auth", "organization_context")
	}
	return engine, r
}

func serve(engine *gin.Engine, method, path string) (int, string) {
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(method, path, nil))
	var body struct {
		ErrorCode string `json:"error_code"`
	}
	_ = json.Unmarshal(recorder.Body.Bytes(), &body)
	return recorder.Code, body.ErrorCode
}

func TestDeclaredPermissionIsEnforcedBeforeGuardsAndHandler(t *testing.T) {
	enforcer := &enforcerStub{
		known:   map[string]bool{"projects.read": true, "projects.manage": true},
		granted: map[string]bool{"projects.read": true},
	}
	engine, r := newPermissionRouter(enforcer)
	var reached []string
	handler := func(name string) Handler {
		return func(c *gin.Context) {
			reached = append(reached, name)
			c.Status(http.StatusNoContent)
		}
	}
	routeGuard := func(*gin.Context) { reached = append(reached, "route-guard") }
	r.Group("/v1", func(api *Router) {
		api.WithMiddleware("auth", "organization_context")
		api.GET("/projects", handler("index")).RequirePermission(projectsRead)
		api.POST("/projects", handler("store")).Middleware(routeGuard).RequirePermission(projectsManage)
		api.GET("/open", handler("open"))
	})
	require.NoError(t, r.ValidatePermissions())

	status, _ := serve(engine, http.MethodGet, "/v1/projects")
	assert.Equal(t, http.StatusNoContent, status)

	status, code := serve(engine, http.MethodPost, "/v1/projects")
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, permissionDeniedCode, code)

	status, _ = serve(engine, http.MethodGet, "/v1/open")
	assert.Equal(t, http.StatusNoContent, status)

	// The denied request reached neither its route guard nor its handler.
	assert.Equal(t, []string{"index", "open"}, reached)
	assert.Equal(t, []string{"projects.read", "projects.manage"}, enforcer.checked)
}

func TestGroupPermissionAppliesToLaterRoutesAndChildGroups(t *testing.T) {
	enforcer := &enforcerStub{
		known:   map[string]bool{"projects.read": true, "projects.manage": true},
		granted: map[string]bool{"projects.manage": true},
	}
	engine, r := newPermissionRouter(enforcer)
	ok := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	r.Group("/v1", func(api *Router) {
		api.WithMiddleware("auth", "organization_context")
		api.GET("/before", ok)
		api.RequirePermission(projectsRead)
		api.GET("/projects", ok)
		api.POST("/projects", ok).RequirePermission(projectsManage)
		api.Group("/nested", func(nested *Router) {
			nested.GET("/projects", ok)
		})
	})
	require.NoError(t, r.ValidatePermissions())

	assert.Equal(t, []RouteDeclaration{
		{Method: "GET", Path: "/v1/before"},
		{Method: "GET", Path: "/v1/nested/projects", RequiredPermission: "projects.read"},
		{Method: "GET", Path: "/v1/projects", RequiredPermission: "projects.read"},
		{Method: "POST", Path: "/v1/projects", RequiredPermission: "projects.manage"},
	}, r.Declarations())

	for path, want := range map[string]int{
		"/v1/before":          http.StatusNoContent,
		"/v1/projects":        http.StatusForbidden,
		"/v1/nested/projects": http.StatusForbidden,
	} {
		status, _ := serve(engine, http.MethodGet, path)
		assert.Equal(t, want, status, path)
	}
	status, _ := serve(engine, http.MethodPost, "/v1/projects")
	assert.Equal(t, http.StatusNoContent, status)
}

func TestValidatePermissionsRejectsUnsafeDeclarations(t *testing.T) {
	known := &enforcerStub{known: map[string]bool{"projects.read": true}}
	ok := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	tests := []struct {
		name     string
		enforcer PermissionEnforcer
		register func(r *Router)
		want     string
	}{
		{
			name:     "unknown key",
			enforcer: known,
			register: func(r *Router) {
				r.WithMiddleware("auth", "organization_context")
				r.GET("/projects", ok).RequirePermission(testKey("projects.raed"))
			},
			want: `requires permission "projects.raed", which is not registered in the permission catalog`,
		},
		{
			name: "no enforcer",
			register: func(r *Router) {
				r.WithMiddleware("auth", "organization_context")
				r.GET("/projects", ok).RequirePermission(projectsRead)
			},
			want: "no permission enforcer is registered",
		},
		{
			name:     "missing authentication",
			enforcer: known,
			register: func(r *Router) {
				r.WithMiddleware("organization_context")
				r.GET("/projects", ok).RequirePermission(projectsRead)
			},
			want: `does not run the "auth" middleware`,
		},
		{
			name:     "missing organization context",
			enforcer: known,
			register: func(r *Router) {
				r.WithMiddleware("auth")
				r.GET("/projects", ok).RequirePermission(projectsRead)
			},
			want: `does not run the "organization_context" middleware`,
		},
		{
			name:     "middleware applied after the route does not protect it",
			enforcer: known,
			register: func(r *Router) {
				r.GET("/projects", ok).RequirePermission(projectsRead)
				r.WithMiddleware("auth", "organization_context")
			},
			want: `does not run the "auth" middleware`,
		},
		{
			name:     "match route cannot be guarded",
			enforcer: known,
			register: func(r *Router) {
				r.WithMiddleware("auth", "organization_context")
				r.RequirePermission(projectsRead)
				r.Match([]string{http.MethodGet, http.MethodHead}, "/projects", ok)
			},
			want: "registered with Match or Any, which cannot be guarded",
		},
		{
			name:     "any route cannot be guarded",
			enforcer: known,
			register: func(r *Router) {
				r.WithMiddleware("auth", "organization_context")
				r.Any("/projects", ok).RequirePermission(projectsRead)
			},
			want: "registered with Match or Any, which cannot be guarded",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, r := newPermissionRouter(tt.enforcer)
			r.Group("/v1", tt.register)
			err := r.ValidatePermissions()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestDeclaredPermissionFailsClosedWithoutValidation(t *testing.T) {
	enforcer := &enforcerStub{
		known:   map[string]bool{"projects.read": true},
		granted: map[string]bool{"projects.read": true},
	}
	engine, r := newPermissionRouter(enforcer)
	called := false
	r.Group("/v1", func(api *Router) {
		api.WithMiddleware("auth", "organization_context")
		api.GET("/projects", func(c *gin.Context) { called = true }).RequirePermission(projectsRead)
	})

	// ValidatePermissions was never called, so no guard was resolved.
	status, code := serve(engine, http.MethodGet, "/v1/projects")
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Equal(t, response.ErrorCodeServiceUnavailable, code)
	assert.False(t, called)

	// Redeclaring after validation drops the resolved guard instead of reusing the old key's.
	require.NoError(t, r.ValidatePermissions())
	route := r.permissions.routes[0]
	route.RequirePermission(projectsManage)
	status, _ = serve(engine, http.MethodGet, "/v1/projects")
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.False(t, called)
}

func TestPermissionEnforcerRegistrationIsExclusive(t *testing.T) {
	_, r := newPermissionRouter(&enforcerStub{})
	assert.Panics(t, func() { r.PermissionEnforcer(&enforcerStub{}) })
	assert.Panics(t, func() { r.PermissionEnforcer(nil) })
}

func TestMalformedPermissionDeclarationPanicsAtRegistration(t *testing.T) {
	_, r := newPermissionRouter(&enforcerStub{})
	for _, key := range []testKey{"", "projects", "Projects.read", "projects.*", "projects..read"} {
		assert.Panics(t, func() { r.RequirePermission(key) }, "group %q", key)
		assert.Panics(t, func() { r.GET("/x", passthrough).RequirePermission(key) }, "route %q", key)
	}
	assert.Panics(t, func() { r.RequirePermission(nil) })
	assert.Empty(t, r.permission)
}
