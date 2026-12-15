package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
)

func noopHandler(*gin.Context) {}

func problemCodes(problems []preflight.Problem) []string {
	codes := make([]string, 0, len(problems))
	for _, problem := range problems {
		codes = append(codes, problem.Code)
	}
	return codes
}

func requireOneProblem(t *testing.T, r *Router, code, owner string, fragments ...string) {
	t.Helper()
	problems := r.Problems()
	if len(problems) != 1 {
		t.Fatalf("Problems() = %#v, want exactly one %s", problems, code)
	}
	problem := problems[0]
	if problem.Code != code || problem.Owner != owner || problem.Hint == "" {
		t.Fatalf("problem = %#v, want code %s owned by %s with a hint", problem, code, owner)
	}
	for _, fragment := range fragments {
		if !strings.Contains(problem.Message, fragment) {
			t.Fatalf("problem message %q is missing %q", problem.Message, fragment)
		}
	}
}

func TestCollectingRouterReportsDuplicateRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := NewCollecting(gin.New())
	r.OwnedBy("user").GET("/users", noopHandler)
	r.OwnedBy("billing").GET("/users", noopHandler)

	requireOneProblem(t, r, preflight.CodeRouteDuplicate, "billing", "GET /users", "first by user")
}

func TestCollectingRouterReportsRoutesThatDifferOnlyByParameterName(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := NewCollecting(gin.New())
	r.OwnedBy("user").GET("/users/:id", noopHandler)
	r.OwnedBy("billing").GET("/users/:name", noopHandler)

	requireOneProblem(t, r, preflight.CodeRouteAmbiguous, "billing", "GET /users/:name", "GET /users/:id")
}

func TestCollectingRouterReportsConflictsTheEngineRejects(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/health", noopHandler) // registered directly, as the health package does
	r := NewCollecting(engine)
	r.OwnedBy("user").GET("/health", noopHandler)

	requireOneProblem(t, r, preflight.CodeRouteConflict, "user", "GET /health")
}

func TestRouterReportsDuplicateRouteName(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for name, r := range map[string]*Router{"strict": New(gin.New()), "collecting": NewCollecting(gin.New())} {
		t.Run(name, func(t *testing.T) {
			r.OwnedBy("user").GET("/users", noopHandler).Name("users.index")
			r.OwnedBy("billing").GET("/invoices", noopHandler).Name("users.index")

			requireOneProblem(t, r, preflight.CodeRouteDuplicateName, "billing", `"users.index"`, "GET /users", "GET /invoices")
		})
	}
}

func TestCollectingRouterReportsUnregisteredMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := NewCollecting(gin.New())
	r.OwnedBy("asset").Group("/v1", func(group *Router) {
		group.WithMiddleware("auht")
		group.GET("/assets", noopHandler)
	})

	requireOneProblem(t, r, preflight.CodeMiddlewareUnregistered, "asset", `"auht"`, `"/v1"`)
}

func TestStrictRouterStillPanicsOnUnregisteredMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := New(gin.New())
	defer func() {
		if recovered := recover(); recovered == nil {
			t.Fatal("WithMiddleware() did not panic for an unregistered name on a strict router")
		}
	}()
	r.WithMiddleware("auht")
}

func TestRouterReportsMiddlewareNameRegisteredTwice(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := NewCollecting(gin.New())
	r.OwnedBy("user").MiddlewareGroup("auth", noopHandler)
	r.OwnedBy("billing").AliasMiddleware("auth", noopHandler)

	requireOneProblem(t, r, preflight.CodeMiddlewareDuplicate, "billing", `"auth"`, "first by user")
}

func TestCollectingRouterReportsEveryProblemAndKeepsValidRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	r := NewCollecting(engine)
	r.OwnedBy("user").GET("/users", noopHandler).Name("users.index")
	r.OwnedBy("billing").Group("/billing", func(group *Router) {
		group.WithMiddleware("missing")
		group.GET("/invoices", noopHandler).Name("users.index")
	})
	r.OwnedBy("billing").GET("/users", noopHandler)
	r.OwnedBy("billing").GET("/plans", noopHandler)

	got := strings.Join(problemCodes(r.Problems()), ",")
	want := "middleware.unregistered,route.duplicate,route.duplicate_name"
	if got != want {
		t.Fatalf("problem codes = %s, want %s", got, want)
	}

	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/plans", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /plans status = %d, want a route registered after the defects", response.Code)
	}
}

func TestCleanAssemblyReportsNoProblems(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := NewCollecting(gin.New())
	r.MiddlewareGroup("auth", noopHandler)
	r.Group("/v1", func(group *Router) {
		group.WithMiddleware("auth")
		group.GET("/users/:id", noopHandler).Name("users.show")
		group.GET("/users/new", noopHandler).Name("users.new")
		group.PATCH("/users/:id", noopHandler).Name("users.update")
	})

	if problems := r.Problems(); len(problems) != 0 {
		t.Fatalf("Problems() = %#v, want none", problems)
	}
}
