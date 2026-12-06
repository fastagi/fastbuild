package permission

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

func newPermissionRouteTestRouter(t *testing.T, handler *Handler) *router.Router {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := router.New(gin.New())
	r.AliasMiddleware("auth", func(c *gin.Context) { c.Next() })
	r.MiddlewareGroup("organization_context", func(c *gin.Context) { c.Next() })
	handler.RegisterMiddleware(r)
	return r
}

func TestGuardKnowsExactlyTheCatalog(t *testing.T) {
	catalog, err := NewDefaultCatalog()
	require.NoError(t, err)
	guard := NewGuard(guardAuthorizerStub{}, catalog)

	assert.True(t, guard.Known(PermissionRolesRead))
	assert.False(t, guard.Known("permission.roles"))
	assert.False(t, guard.Known("permission.roles.read.extra"))
	assert.False(t, guard.Known("projects.read"))
	assert.False(t, NewGuard(guardAuthorizerStub{}, nil).Known(PermissionRolesRead))
	assert.False(t, (*Guard)(nil).Known(PermissionRolesRead))
}

func TestPermissionRoutesDeclareTheContractPermissions(t *testing.T) {
	catalog, err := NewDefaultCatalog()
	require.NoError(t, err)
	handler := &Handler{guard: NewGuard(guardAuthorizerStub{}, catalog)}
	r := newPermissionRouteTestRouter(t, handler)
	r.Group("/v1", handler.RegisterRoutes)
	require.NoError(t, r.ValidatePermissions())

	// Mirrors the "Required permission" column of packages/contracts/PERMISSIONS.md.
	assert.ElementsMatch(t, []router.RouteDeclaration{
		{Method: http.MethodGet, Path: "/v1/permission-context"},
		{Method: http.MethodGet, Path: "/v1/permissions", RequiredPermission: PermissionRolesRead.String()},
		{Method: http.MethodGet, Path: "/v1/access-roles", RequiredPermission: PermissionRolesRead.String()},
		{Method: http.MethodPost, Path: "/v1/access-roles", RequiredPermission: PermissionRolesManage.String()},
		{Method: http.MethodGet, Path: "/v1/access-roles/:id", RequiredPermission: PermissionRolesRead.String()},
		{Method: http.MethodPatch, Path: "/v1/access-roles/:id", RequiredPermission: PermissionRolesManage.String()},
		{Method: http.MethodDelete, Path: "/v1/access-roles/:id", RequiredPermission: PermissionRolesManage.String()},
		{Method: http.MethodGet, Path: "/v1/organization-members/:member_id/access-roles", RequiredPermission: PermissionAssignmentsRead.String()},
		{Method: http.MethodPut, Path: "/v1/organization-members/:member_id/access-roles", RequiredPermission: PermissionAssignmentsManage.String()},
	}, r.Declarations())
}

func TestRouteAssemblyRejectsKeysOutsideTheCatalog(t *testing.T) {
	catalog, err := NewDefaultCatalog()
	require.NoError(t, err)
	handler := &Handler{guard: NewGuard(guardAuthorizerStub{}, catalog)}
	ok := func(c *gin.Context) { c.Status(http.StatusNoContent) }

	for _, key := range []domain.PermissionKey{"projects.read", "permission.role.read", "permission.roles.reads"} {
		r := newPermissionRouteTestRouter(t, handler)
		r.Group("/v1", func(group *router.Router) {
			group.WithMiddleware("auth", "organization_context")
			group.GET("/projects", ok).RequirePermission(key)
		})
		err := r.ValidatePermissions()
		require.Error(t, err, key)
		assert.Contains(t, err.Error(), "not registered in the permission catalog", key)
	}
}

// TestDownstreamRouteDeclaresCatalogKeyAgainstPersistence is the downstream-module path: a module
// extends the catalog with its own key, declares it on a route, and the real authorizer decides
// from persisted grants of the active organization.
func TestDownstreamRouteDeclaresCatalogKeyAgainstPersistence(t *testing.T) {
	response.DefaultErrorMapper.Register(domain.ErrPermissionDenied, http.StatusForbidden, domain.CodePermissionDenied)
	db := newPermissionTestDB(t)
	catalog := newPermissionTestCatalog(t)
	permissions := NewService(NewRepository(db), catalog)
	owner, manager, target := createPermissionTestOrganization(t, db, "primary")
	otherOwner, _, _ := createPermissionTestOrganization(t, db, "other")

	role, err := permissions.CreateRole(context.Background(), owner, &CreateAccessRoleRequest{
		Name: "Project viewer", Slug: "project-viewer", Permissions: []domain.PermissionKey{"projects.read"},
	})
	require.NoError(t, err)
	_, err = permissions.ReplaceMemberRoles(context.Background(), owner, manager.MembershipID, &ReplaceMemberAccessRolesRequest{
		AccessRoleIDs: []uint{role.ID},
	})
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	r := router.New(engine)
	var active *domain.OrganizationContext
	r.AliasMiddleware("auth", func(c *gin.Context) { c.Next() })
	r.MiddlewareGroup("organization_context", func(c *gin.Context) {
		if active != nil {
			c.Request = c.Request.WithContext(domain.WithOrganizationContext(c.Request.Context(), *active))
		}
		c.Next()
	})
	(&Handler{guard: NewGuard(permissions, catalog)}).RegisterMiddleware(r)
	reached := 0
	handler := func(c *gin.Context) {
		reached++
		c.Status(http.StatusNoContent)
	}
	r.Group("/v1", func(projects *router.Router) {
		projects.WithMiddleware("auth", "organization_context")
		projects.RequirePermission(domain.PermissionKey("projects.read"))
		projects.GET("/projects", handler)
		projects.DELETE("/projects/:id", handler).RequirePermission(domain.PermissionKey("projects.delete"))
	})
	require.NoError(t, r.ValidatePermissions())

	// A stale context: the manager's membership presented for another organization.
	crossTenant := manager
	crossTenant.OrganizationID = otherOwner.OrganizationID

	tests := []struct {
		name       string
		context    *domain.OrganizationContext
		method     string
		path       string
		wantStatus int
		wantCode   string
	}{
		{name: "granted member", context: &manager, method: http.MethodGet, path: "/v1/projects", wantStatus: http.StatusNoContent},
		{name: "owner holds every key", context: &owner, method: http.MethodDelete, path: "/v1/projects/1", wantStatus: http.StatusNoContent},
		{name: "exact key only", context: &manager, method: http.MethodDelete, path: "/v1/projects/1", wantStatus: http.StatusForbidden, wantCode: domain.CodePermissionDenied},
		{name: "member without grant", context: &target, method: http.MethodGet, path: "/v1/projects", wantStatus: http.StatusForbidden, wantCode: domain.CodePermissionDenied},
		{name: "owner of another organization", context: &otherOwner, method: http.MethodGet, path: "/v1/projects", wantStatus: http.StatusNoContent},
		{name: "grant does not cross organizations", context: &crossTenant, method: http.MethodGet, path: "/v1/projects", wantCode: "not-allowed"},
		{name: "missing organization context", method: http.MethodGet, path: "/v1/projects", wantCode: "not-allowed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			active = tt.context
			before := reached
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(tt.method, tt.path, nil))

			if tt.wantCode == "not-allowed" {
				assert.GreaterOrEqual(t, recorder.Code, http.StatusBadRequest)
				assert.Equal(t, before, reached)
				return
			}
			assert.Equal(t, tt.wantStatus, recorder.Code)
			if tt.wantCode == "" {
				assert.Equal(t, before+1, reached)
				return
			}
			assert.Equal(t, before, reached)
			var body struct {
				ErrorCode string `json:"error_code"`
			}
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
			assert.Equal(t, tt.wantCode, body.ErrorCode)
		})
	}
}
