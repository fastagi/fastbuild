package permission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

// updateHandlerGoldenEnv regenerates testdata/handler_responses.golden.json instead of comparing.
// The committed file was recorded from the handlers before they moved to the result-returning
// style, so it pins status, headers and body bytes across that migration.
const updateHandlerGoldenEnv = "FASTBUILD_UPDATE_GOLDEN_HANDLER"

const handlerGoldenPath = "testdata/handler_responses.golden.json"

type recordedResponse struct {
	Status  int         `json:"status"`
	Headers http.Header `json:"headers"`
	Body    string      `json:"body"`
}

// handlerProbeService answers from fixed data; role and member IDs select the failure to return.
type handlerProbeService struct {
	Service
}

var errHandlerProbeStorage = errors.New("probe storage unavailable")

func handlerProbeRole(id uint) *domain.AccessRole {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return &domain.AccessRole{
		ID: id, OrganizationID: 42, Name: "Billing", Slug: "billing",
		Permissions: []domain.PermissionKey{"billing.read"}, CreatedAt: at, UpdatedAt: at,
	}
}

func handlerProbeFailure(id uint) error {
	switch id {
	case 404:
		return fmt.Errorf("load role: %w", domain.ErrAccessRoleNotFound)
	case 409:
		return fmt.Errorf("save role: %w", domain.ErrAccessRoleSlugAlreadyExists)
	case 500:
		return errHandlerProbeStorage
	}
	return nil
}

func (handlerProbeService) Effective(context.Context, domain.OrganizationContext) (*domain.PermissionContext, error) {
	return &domain.PermissionContext{OrganizationID: 42, MembershipID: 91}, nil
}

func (handlerProbeService) Catalog(context.Context, domain.OrganizationContext) ([]domain.PermissionKey, error) {
	return []domain.PermissionKey{"billing.read", "billing.write"}, nil
}

func (handlerProbeService) ListRoles(_ context.Context, _ domain.OrganizationContext, page, _ int) ([]*domain.AccessRole, int64, error) {
	if page == 500 {
		return nil, 0, errHandlerProbeStorage
	}
	return []*domain.AccessRole{handlerProbeRole(1), handlerProbeRole(2)}, 37, nil
}

func (handlerProbeService) GetRole(_ context.Context, _ domain.OrganizationContext, id uint) (*domain.AccessRole, error) {
	if err := handlerProbeFailure(id); err != nil {
		return nil, err
	}
	return handlerProbeRole(id), nil
}

func (handlerProbeService) CreateRole(_ context.Context, _ domain.OrganizationContext, request *CreateAccessRoleRequest) (*domain.AccessRole, error) {
	if request.Slug == "taken" {
		return nil, handlerProbeFailure(409)
	}
	return handlerProbeRole(7), nil
}

func (handlerProbeService) UpdateRole(_ context.Context, _ domain.OrganizationContext, id uint, _ *UpdateAccessRoleRequest) (*domain.AccessRole, error) {
	if err := handlerProbeFailure(id); err != nil {
		return nil, err
	}
	return handlerProbeRole(id), nil
}

func (handlerProbeService) DeleteRole(_ context.Context, _ domain.OrganizationContext, id uint) error {
	return handlerProbeFailure(id)
}

func (handlerProbeService) MemberRoles(_ context.Context, _ domain.OrganizationContext, id uint) (*MemberAccessRolesResponse, error) {
	if err := handlerProbeFailure(id); err != nil {
		return nil, err
	}
	return &MemberAccessRolesResponse{MemberID: id, AccessRoleIDs: []uint{1, 2}}, nil
}

func (handlerProbeService) ReplaceMemberRoles(_ context.Context, _ domain.OrganizationContext, id uint, request *ReplaceMemberAccessRolesRequest) (*MemberAccessRolesResponse, error) {
	if err := handlerProbeFailure(id); err != nil {
		return nil, err
	}
	return &MemberAccessRolesResponse{MemberID: id, AccessRoleIDs: request.AccessRoleIDs}, nil
}

func handlerProbeEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	h := &Handler{service: handlerProbeService{}}
	h.RegisterErrorMappings(response.DefaultErrorMapper)
	response.DefaultErrorMapper.Register(
		domain.ErrOrganizationContextRequired, http.StatusBadRequest, domain.CodeOrganizationContextRequired,
	)

	routes := router.New(engine)
	routes.MiddlewareGroup("auth", func(c *gin.Context) {
		c.Set("request_id", "req-permission-1")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256)
	})
	routes.MiddlewareGroup("organization_context", func(c *gin.Context) {
		if c.GetHeader("X-Test-Organization") == "" {
			return
		}
		c.Request = c.Request.WithContext(domain.WithOrganizationContext(c.Request.Context(), domain.OrganizationContext{
			OrganizationID: 42, OrganizationName: "Probe", OrganizationSlug: "probe",
			MembershipID: 91, UserID: 17, Role: domain.OrganizationRoleAdmin,
		}))
	})
	// The probe records what the handlers answer, so declared permissions pass straight through.
	routes.PermissionEnforcer(handlerProbeEnforcer{})
	h.RegisterRoutes(routes)
	require.NoError(t, routes.ValidatePermissions())
	return engine
}

type handlerProbeEnforcer struct{}

func (handlerProbeEnforcer) Known(string) bool { return true }

func (handlerProbeEnforcer) Require(string) gin.HandlerFunc {
	return func(c *gin.Context) { c.Next() }
}

func TestHandlerResponsesMatchRecordedContract(t *testing.T) {
	validRole := `{"name":"Billing","slug":"billing","permissions":["billing.read"]}`
	cases := []struct {
		name           string
		method         string
		path           string
		body           string
		noOrganization bool
		wantStatus     int
	}{
		{name: "permission context", method: http.MethodGet, path: "/permission-context", wantStatus: 200},
		{name: "permission catalog", method: http.MethodGet, path: "/permissions", wantStatus: 200},
		{name: "list roles", method: http.MethodGet, path: "/access-roles?page=2&per_page=2", wantStatus: 200},
		{name: "list roles internal error", method: http.MethodGet, path: "/access-roles?page=500", wantStatus: 500},
		{name: "get role", method: http.MethodGet, path: "/access-roles/5", wantStatus: 200},
		{name: "get role not found", method: http.MethodGet, path: "/access-roles/404", wantStatus: 404},
		{name: "get role internal error", method: http.MethodGet, path: "/access-roles/500", wantStatus: 500},
		{name: "get role zero id", method: http.MethodGet, path: "/access-roles/0", wantStatus: 400},
		{name: "get role without organization", method: http.MethodGet, path: "/access-roles/5", noOrganization: true, wantStatus: 400},
		{name: "create role", method: http.MethodPost, path: "/access-roles", body: validRole, wantStatus: 201},
		{name: "create role binding failure", method: http.MethodPost, path: "/access-roles", body: `{"name":"B"}`, wantStatus: 422},
		{name: "create role slug failure", method: http.MethodPost, path: "/access-roles", body: `{"name":"Billing","slug":"Not A Slug"}`, wantStatus: 422},
		{name: "create role malformed json", method: http.MethodPost, path: "/access-roles", body: `{"name":`, wantStatus: 400},
		{
			name: "create role oversized body", method: http.MethodPost, path: "/access-roles",
			body: `{"name":"` + strings.Repeat("a", 300) + `"}`, wantStatus: 413,
		},
		{name: "create role conflict", method: http.MethodPost, path: "/access-roles", body: `{"name":"Billing","slug":"taken"}`, wantStatus: 409},
		{name: "create role without organization", method: http.MethodPost, path: "/access-roles", body: validRole, noOrganization: true, wantStatus: 400},
		{name: "update role", method: http.MethodPatch, path: "/access-roles/5", body: `{"name":"Billing"}`, wantStatus: 200},
		{name: "update role binding failure", method: http.MethodPatch, path: "/access-roles/5", body: `{}`, wantStatus: 422},
		{name: "update role not found", method: http.MethodPatch, path: "/access-roles/404", body: `{"name":"Billing"}`, wantStatus: 404},
		{name: "delete role", method: http.MethodDelete, path: "/access-roles/5", wantStatus: 204},
		{name: "delete role not found", method: http.MethodDelete, path: "/access-roles/404", wantStatus: 404},
		{name: "member roles", method: http.MethodGet, path: "/organization-members/8/access-roles", wantStatus: 200},
		{name: "replace member roles", method: http.MethodPut, path: "/organization-members/8/access-roles", body: `{"access_role_ids":[3,4]}`, wantStatus: 200},
		{name: "replace member roles duplicate", method: http.MethodPut, path: "/organization-members/8/access-roles", body: `{"access_role_ids":[3,3]}`, wantStatus: 422},
		{name: "replace member roles internal error", method: http.MethodPut, path: "/organization-members/500/access-roles", body: `{"access_role_ids":[3]}`, wantStatus: 500},
	}

	engine := handlerProbeEngine(t)
	actual := make(map[string]recordedResponse, len(cases))
	for _, tc := range cases {
		request := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		if tc.body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		if !tc.noOrganization {
			request.Header.Set("X-Test-Organization", "42")
		}
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		require.Equal(t, tc.wantStatus, recorder.Code, "%s: %s", tc.name, recorder.Body.String())
		actual[tc.name] = recordedResponse{Status: recorder.Code, Headers: recorder.Header(), Body: recorder.Body.String()}
	}

	if os.Getenv(updateHandlerGoldenEnv) == "1" {
		encoded, err := json.MarshalIndent(actual, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Dir(handlerGoldenPath), 0o755))
		require.NoError(t, os.WriteFile(handlerGoldenPath, append(encoded, '\n'), 0o600))
		t.Logf("updated %s", handlerGoldenPath)
		return
	}

	encoded, err := os.ReadFile(handlerGoldenPath)
	require.NoError(t, err, "missing golden responses; run with %s=1 to create them", updateHandlerGoldenEnv)
	var expected map[string]recordedResponse
	require.NoError(t, json.Unmarshal(encoded, &expected))
	require.Len(t, expected, len(cases))
	for _, tc := range cases {
		assert.Equal(t, expected[tc.name], actual[tc.name], tc.name)
	}
}
