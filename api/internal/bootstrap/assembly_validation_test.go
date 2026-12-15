package bootstrap

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/app"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/internal/starter"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

var errBrokenInvoice = errors.New("invoice not found")

// brokenBillingModule seeds one defect of every kind the assembly validation pass owns.
type brokenBillingModule struct{}

func (brokenBillingModule) Name() string { return "billing" }

func (brokenBillingModule) RegisterMiddleware(r *router.Router) {
	r.AliasMiddleware("audit", func(c *gin.Context) { c.Next() }) // already owned by audit
}

func (brokenBillingModule) RegisterRoutes(r *router.Router) {
	handler := func(c *gin.Context) { c.Status(http.StatusOK) }
	r.Group("", func(group *router.Router) {
		group.WithMiddleware("auht") // typo: never registered
		group.GET("/invoices", handler).Name("invoices.index")
		group.GET("/invoices", handler)                              // duplicate route
		group.GET("/invoices/:id", handler).Name("invoices.index")   // duplicate name
		group.GET("/invoices/:number", handler).Name("invoices.get") // differs only by parameter name
	})
}

func (brokenBillingModule) RegisterErrorMappings(mapper *response.ErrorMapper) {
	mapper.Register(errBrokenInvoice, http.StatusNotFound, "USER.INVOICE_NOT_FOUND") // undeclared
	mapper.Register(domain.ErrNotFound, http.StatusConflict, domain.CodeConflict)    // remaps a core error
}

func (brokenBillingModule) Preflight() []preflight.Problem {
	return []preflight.Problem{{
		Code:    preflight.CodePermissionKeyUnknown,
		Owner:   "billing",
		Message: `permission key "invoices.read" is not in the permission catalog`,
		Hint:    "add the key to the catalog",
	}}
}

func brokenApplication() *app.Application {
	registry := testHTTPStarterRegistry()
	registry.RegisterModule(brokenBillingModule{})
	return &app.Application{Config: testHTTPConfig(), Starters: registry}
}

var seededProblemCodes = []string{
	preflight.CodeErrorCodeUnknown,
	preflight.CodeErrorMappingConflict,
	preflight.CodeMiddlewareDuplicate,
	preflight.CodeMiddlewareUnregistered,
	preflight.CodePermissionKeyUnknown,
	preflight.CodeRouteAmbiguous,
	preflight.CodeRouteDuplicate,
	preflight.CodeRouteDuplicateName,
}

func codesOf(problems []preflight.Problem) []string {
	codes := make([]string, 0, len(problems))
	for _, problem := range problems {
		codes = append(codes, problem.Code)
	}
	return codes
}

func TestAssembleHTTPRoutesReportsEveryProblemTogether(t *testing.T) {
	_, problems := AssembleHTTPRoutes(gin.New(), brokenApplication())

	if got := codesOf(problems); !slices.Equal(got, seededProblemCodes) {
		t.Fatalf("problem codes = %v, want %v", got, seededProblemCodes)
	}
	for _, problem := range problems {
		if problem.Owner != "billing" || problem.Message == "" || problem.Hint == "" {
			t.Fatalf("problem %#v must name its owner, the defect, and a fix", problem)
		}
	}
}

func TestAssembleHTTPRoutesAcceptsCleanAssembly(t *testing.T) {
	application := &app.Application{Config: testHTTPConfig(), Starters: testHTTPStarterRegistry()}

	if _, problems := AssembleHTTPRoutes(gin.New(), application); len(problems) != 0 {
		t.Fatalf("AssembleHTTPRoutes() problems = %#v, want none", problems)
	}
}

func TestBuildHttpKernelRefusesDefectiveAssembly(t *testing.T) {
	kernel, problems := BuildHttpKernel(brokenApplication())

	if kernel != nil {
		t.Fatal("BuildHttpKernel() returned a kernel for a defective assembly")
	}
	if got := codesOf(problems); !slices.Equal(got, seededProblemCodes) {
		t.Fatalf("problem codes = %v, want %v", got, seededProblemCodes)
	}
}

func TestNewHttpKernelPanicsWithTheCompleteProblemList(t *testing.T) {
	defer func() {
		recovered := recover()
		err, ok := recovered.(error)
		var listed *preflight.Error
		if !ok || !errors.As(err, &listed) || len(listed.Problems) != len(seededProblemCodes) {
			t.Fatalf("NewHttpKernel() panic = %#v, want *preflight.Error with every problem", recovered)
		}
	}()
	NewHttpKernel(brokenApplication())
}

func TestScaffoldErrorMappingsPassValidation(t *testing.T) {
	modules := allStartersRegistry().Modules()

	if problems := checkErrorMappings(errorMappingSources(modules), domain.ErrorCodes()); len(problems) != 0 {
		t.Fatalf("checkErrorMappings() = %#v, want none for the scaffold starters", problems)
	}
}

func TestCheckErrorMappings(t *testing.T) {
	sentinel := errors.New("widget not found")
	registration := func(err error, status int, code string) response.ErrorRegistration {
		return response.ErrorRegistration{Err: err, Descriptor: response.ErrorDescriptor{StatusCode: status, ErrorCode: code}}
	}
	core := []string{"COMMON.NOT_FOUND", "WIDGET.NOT_FOUND"}

	tests := []struct {
		name     string
		mappings []errorMappingSource
		catalogs []string
		wantCode string
		wantText string
	}{
		{
			name: "code in a domain namespace missing from the catalog",
			mappings: []errorMappingSource{{owner: "widget", registrations: []response.ErrorRegistration{
				registration(sentinel, http.StatusNotFound, "WIDGET.MISSING"),
			}}},
			catalogs: core,
			wantCode: preflight.CodeErrorCodeUnknown,
			wantText: `"WIDGET.MISSING"`,
		},
		{
			name: "malformed code",
			mappings: []errorMappingSource{{owner: "widget", registrations: []response.ErrorRegistration{
				registration(sentinel, http.StatusNotFound, "widget_not_found"),
			}}},
			catalogs: core,
			wantCode: preflight.CodeErrorCodeMalformed,
			wantText: `"widget_not_found"`,
		},
		{
			name: "non-error status",
			mappings: []errorMappingSource{{owner: "widget", registrations: []response.ErrorRegistration{
				registration(sentinel, http.StatusOK, "WIDGET.NOT_FOUND"),
			}}},
			catalogs: core,
			wantCode: preflight.CodeErrorStatusInvalid,
			wantText: "200",
		},
		{
			name: "one error mapped to two responses by different owners",
			mappings: []errorMappingSource{
				{owner: preflight.OwnerCore, registrations: []response.ErrorRegistration{registration(sentinel, http.StatusNotFound, "COMMON.NOT_FOUND")}},
				{owner: "widget", registrations: []response.ErrorRegistration{registration(sentinel, http.StatusGone, "WIDGET.NOT_FOUND")}},
			},
			catalogs: core,
			wantCode: preflight.CodeErrorMappingConflict,
			wantText: "404 COMMON.NOT_FOUND by core and to 410 WIDGET.NOT_FOUND by widget",
		},
		{
			name: "core maps a code outside the catalog",
			mappings: []errorMappingSource{{owner: preflight.OwnerCore, registrations: []response.ErrorRegistration{
				registration(sentinel, http.StatusNotFound, "GADGET.NOT_FOUND"),
			}}},
			catalogs: core,
			wantCode: preflight.CodeErrorCodeUnknown,
			wantText: `"GADGET.NOT_FOUND"`,
		},
		{
			name:     "code declared by two constants",
			catalogs: []string{"WIDGET.NOT_FOUND", "WIDGET.NOT_FOUND"},
			wantCode: preflight.CodeErrorCodeDuplicate,
			wantText: `"WIDGET.NOT_FOUND"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems := checkErrorMappings(tt.mappings, tt.catalogs)
			if len(problems) != 1 {
				t.Fatalf("checkErrorMappings() = %#v, want exactly one problem", problems)
			}
			problem := problems[0]
			if problem.Code != tt.wantCode || !strings.Contains(problem.Message, tt.wantText) || problem.Hint == "" || problem.Owner == "" {
				t.Fatalf("problem = %#v, want code %s mentioning %q", problem, tt.wantCode, tt.wantText)
			}
		})
	}

	t.Run("identical repeat, transport code, and starter-owned namespace are accepted", func(t *testing.T) {
		mappings := []errorMappingSource{
			{owner: preflight.OwnerCore, registrations: []response.ErrorRegistration{registration(sentinel, http.StatusNotFound, "COMMON.NOT_FOUND")}},
			{owner: "tag", registrations: []response.ErrorRegistration{
				registration(sentinel, http.StatusNotFound, "COMMON.NOT_FOUND"),
				registration(errors.New("tag name taken"), http.StatusConflict, "TAG.NAME_TAKEN"),
				registration(errors.New("unauthorized"), http.StatusUnauthorized, response.ErrorCodeUnauthorized),
			}},
		}
		if problems := checkErrorMappings(mappings, core); len(problems) != 0 {
			t.Fatalf("checkErrorMappings() = %#v, want none", problems)
		}
	})
}

// BenchmarkAssemblyValidationChecks measures the checks startup adds on top of route registration.
func BenchmarkAssemblyValidationChecks(b *testing.B) {
	modules := allStartersRegistry().Modules()
	b.ReportAllocs()
	for b.Loop() {
		problems := checkErrorMappings(errorMappingSources(modules), domain.ErrorCodes())
		problems = append(problems, starter.AssetProblems()...)
		if len(problems) != 0 {
			b.Fatalf("unexpected problems: %#v", problems)
		}
	}
}
