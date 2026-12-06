package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/app"
	"github.com/fastagi/fastbuild/api/internal/bootstrap"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/internal/starter"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

type seededAuditModule struct{}

func (seededAuditModule) Name() string { return "audit" }
func (seededAuditModule) RegisterMiddleware(r *router.Router) {
	r.AliasMiddleware("audit", func(c *gin.Context) { c.Next() })
}

// seededDefectModule is a starter with three unrelated assembly defects.
type seededDefectModule struct{}

func (seededDefectModule) Name() string { return "billing" }

func (seededDefectModule) RegisterRoutes(r *router.Router) {
	handler := func(c *gin.Context) { c.Status(http.StatusOK) }
	r.Group("", func(group *router.Router) {
		group.WithMiddleware("auht")
		group.GET("/invoices", handler)
		group.GET("/invoices", handler)
	})
}

func (seededDefectModule) RegisterErrorMappings(mapper *response.ErrorMapper) {
	mapper.Register(errors.New("invoice not found"), http.StatusNotFound, "USER.INVOICE_NOT_FOUND")
}

func seededDefectApplication() *app.Application {
	registry := starter.NewRegistry()
	registry.RegisterModule(seededAuditModule{})
	registry.RegisterModule(seededDefectModule{})
	return &app.Application{
		Config: &config.Config{
			Server: config.ServerConfig{Mode: gin.TestMode},
			CORS:   config.CORSConfig{AllowOrigins: []string{"http://localhost:3000"}},
		},
		Starters: registry,
	}
}

var seededDefectCodes = []string{
	preflight.CodeErrorCodeUnknown,
	preflight.CodeMiddlewareUnregistered,
	preflight.CodeRouteDuplicate,
}

func TestServeRefusesToStartAndListsEveryAssemblyProblem(t *testing.T) {
	kernel, err := buildServeKernel(seededDefectApplication())

	if kernel != nil || err == nil {
		t.Fatalf("buildServeKernel() = (%v, %v), want no kernel and an error", kernel, err)
	}
	var listed *preflight.Error
	if !errors.As(err, &listed) {
		t.Fatalf("buildServeKernel() error = %v, want a wrapped *preflight.Error", err)
	}
	codes := make([]string, 0, len(listed.Problems))
	for _, problem := range listed.Problems {
		codes = append(codes, problem.Code)
	}
	if !slices.Equal(codes, seededDefectCodes) {
		t.Fatalf("problem codes = %v, want %v", codes, seededDefectCodes)
	}
	text := err.Error()
	for _, fragment := range []string{
		"refusing to start",
		"3 problem(s)",
		`[middleware.unregistered] billing: middleware "auht"`,
		"[route.duplicate] billing: GET /v1/invoices",
		`[error.code_unknown] billing: error "invoice not found"`,
	} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("serve error is missing %q:\n%s", fragment, text)
		}
	}
}

func TestDoctorReportsTheSameAssemblyProblemsAsServe(t *testing.T) {
	_, serveErr := buildServeKernel(seededDefectApplication())
	var served *preflight.Error
	if !errors.As(serveErr, &served) {
		t.Fatalf("buildServeKernel() error = %v, want *preflight.Error", serveErr)
	}

	path := writeDoctorEnvExample(t, "APP_NAME=FastBuild\n")
	report := auditDoctor(
		path,
		func() (*config.Config, error) { return healthyDoctorConfig(), nil },
		func(*config.Config) []preflight.Problem {
			_, problems := bootstrap.AssembleHTTPRoutes(gin.New(), seededDefectApplication())
			return problems
		},
	)

	if !slices.Equal(report.problems, served.Problems) {
		t.Fatalf("doctor problems = %#v, want the serve list %#v", report.problems, served.Problems)
	}
	if report.failures() != len(served.Problems) {
		t.Fatalf("doctor failures = %d, want one per assembly problem (%d)", report.failures(), len(served.Problems))
	}
	if !report.has(checkFailure, `[middleware.unregistered] billing: middleware "auht"`) {
		t.Fatalf("doctor text report is missing the middleware problem: %#v", report.checks)
	}

	var buffer bytes.Buffer
	if err := writeDoctorReport(&buffer, report); err != nil {
		t.Fatalf("writeDoctorReport() error = %v", err)
	}
	var document struct {
		Kind          string              `json:"kind"`
		SchemaVersion int                 `json:"schema_version"`
		OK            bool                `json:"ok"`
		Checks        []map[string]string `json:"checks"`
		Problems      []preflight.Problem `json:"problems"`
	}
	if err := json.Unmarshal(buffer.Bytes(), &document); err != nil {
		t.Fatalf("doctor JSON is invalid: %v\n%s", err, buffer.String())
	}
	if document.Kind != doctorReportKind || document.SchemaVersion != doctorReportSchemaVersion || document.OK {
		t.Fatalf("doctor JSON header = %+v", document)
	}
	if !slices.Equal(document.Problems, served.Problems) || len(document.Checks) != len(report.checks) {
		t.Fatalf("doctor JSON problems = %#v, want %#v", document.Problems, served.Problems)
	}
}

func TestDoctorReportsCleanAssembly(t *testing.T) {
	path := writeDoctorEnvExample(t, "APP_NAME=FastBuild\n")
	report := auditDoctor(
		path,
		func() (*config.Config, error) { return healthyDoctorConfig(), nil },
		func(*config.Config) []preflight.Problem { return nil },
	)

	if report.failures() != 0 || !report.has(checkOK, "assembly validation") {
		t.Fatalf("clean assembly report = %#v", report.checks)
	}
	var buffer bytes.Buffer
	if err := writeDoctorReport(&buffer, report); err != nil {
		t.Fatalf("writeDoctorReport() error = %v", err)
	}
	if !strings.Contains(buffer.String(), `"ok": true`) || !strings.Contains(buffer.String(), `"problems": []`) {
		t.Fatalf("clean doctor JSON = %s", buffer.String())
	}
}

func TestDoctorReportsInvalidStarterSelectionAsAnAssemblyProblem(t *testing.T) {
	cfg := healthyDoctorConfig()
	cfg.Starters.Optional = []string{config.StarterPermission} // requires organization

	problems := inspectDoctorAssembly(cfg)

	if len(problems) != 1 || problems[0].Code != preflight.CodeStarterSelection ||
		!strings.Contains(problems[0].Message, config.StarterOrganization) {
		t.Fatalf("inspectDoctorAssembly() = %#v, want one starter selection problem", problems)
	}
}

func TestParseDoctorArgsFormat(t *testing.T) {
	options, err := parseDoctorArgs([]string{"--format=json", "--env-example=custom.env"})
	if err != nil || options.format != doctorFormatJSON || options.envExample != "custom.env" {
		t.Fatalf("parseDoctorArgs() = (%+v, %v)", options, err)
	}
	if options, err = parseDoctorArgs(nil); err != nil || options.format != doctorFormatText {
		t.Fatalf("parseDoctorArgs(nil) = (%+v, %v), want text", options, err)
	}
	if _, err = parseDoctorArgs([]string{"--format=yaml"}); err == nil {
		t.Fatal("parseDoctorArgs() accepted an unknown format")
	}
}
