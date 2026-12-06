package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/internal/starter"
)

type testAuditMiddlewareModule struct{}

func (testAuditMiddlewareModule) Name() string { return "audit" }

func (testAuditMiddlewareModule) RegisterMiddleware(r *router.Router) {
	r.AliasMiddleware("audit", func(c *gin.Context) { c.Next() })
}

func testStarterRegistry() *starter.Registry {
	registry := starter.NewRegistry()
	registry.RegisterModule(testAuditMiddlewareModule{})
	return registry
}

func TestSetupDoesNotExposeUnwiredOperationalSurfaces(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()

	Setup(engine, testStarterRegistry())

	for _, route := range engine.Routes() {
		for _, prefix := range []string{"/monitor", "/swagger"} {
			if strings.HasPrefix(route.Path, prefix) {
				t.Fatalf("route %s %s exposes unwired operational surface %q", route.Method, route.Path, prefix)
			}
		}
	}
}

func TestWelcomeDoesNotLinkUnwiredOperationalSurfaces(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	Setup(engine, testStarterRegistry())

	request := httptest.NewRequest(http.MethodGet, "/", nil)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want %d", response.Code, http.StatusOK)
	}
	for _, path := range []string{"/monitor", "/swagger"} {
		if strings.Contains(response.Body.String(), path) {
			t.Fatalf("welcome page links unwired operational surface %q", path)
		}
	}
}

type testPermissionModule struct {
	known      domain.PermissionKey
	declared   domain.PermissionKey
	middleware []string
}

func (testPermissionModule) Name() string { return "projects" }

func (m testPermissionModule) Known(permission string) bool {
	return permission == m.known.String()
}

func (testPermissionModule) Require(string) gin.HandlerFunc {
	return func(c *gin.Context) { c.Next() }
}

func (m testPermissionModule) RegisterMiddleware(r *router.Router) {
	r.AliasMiddleware("auth", func(c *gin.Context) { c.Next() })
	r.MiddlewareGroup("organization_context", func(c *gin.Context) { c.Next() })
	r.PermissionEnforcer(m, "auth", "organization_context")
}

func (m testPermissionModule) RegisterRoutes(r *router.Router) {
	r.Group("", func(group *router.Router) {
		group.WithMiddleware(m.middleware...)
		group.GET("/projects", func(c *gin.Context) { c.Status(http.StatusNoContent) }).
			RequirePermission(m.declared)
	})
}

func TestSetupRejectsInvalidRoutePermissionDeclarations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	protected := []string{"auth", "organization_context"}
	tests := []struct {
		name   string
		module testPermissionModule
		want   string
	}{
		{
			name:   "unknown key",
			module: testPermissionModule{known: "projects.read", declared: "projects.raed", middleware: protected},
			want:   "not registered in the permission catalog",
		},
		{
			name:   "missing organization context",
			module: testPermissionModule{known: "projects.read", declared: "projects.read", middleware: []string{"auth"}},
			want:   `does not run the "organization_context" middleware`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry := testStarterRegistry()
			registry.RegisterModule(tt.module)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatal("Setup() did not panic for an invalid permission declaration")
				}
				if message, _ := recovered.(string); !strings.Contains(message, tt.want) {
					t.Fatalf("panic = %v, want it to contain %q", recovered, tt.want)
				}
			}()
			Setup(gin.New(), registry)
		})
	}

	registry := testStarterRegistry()
	registry.RegisterModule(testPermissionModule{known: "projects.read", declared: "projects.read", middleware: protected})
	declarations := Setup(gin.New(), registry).Declarations()
	found := false
	for _, declaration := range declarations {
		if declaration.Method == http.MethodGet && declaration.Path == "/v1/projects" {
			found = declaration.RequiredPermission == "projects.read"
		}
	}
	if !found {
		t.Fatalf("declarations %+v do not report GET /v1/projects with projects.read", declarations)
	}
}
