package feature

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/router"
	"github.com/fastagi/fastbuild/api/pkg/response"
)

type handlerFixture struct {
	postgresFixture
	engine *gin.Engine
}

// newHandlerFixture mounts the organization routes behind a stand-in for the auth and
// organization_context middleware, and the operator surface behind a stand-in operator session.
// The X-Test-* headers choose the caller.
func newHandlerFixture(t *testing.T) handlerFixture {
	t.Helper()
	fixture := handlerFixture{postgresFixture: newPostgresFixture(t)}
	handler := &Handler{service: fixture.service}
	handler.RegisterErrorMappings(response.DefaultErrorMapper)
	response.DefaultErrorMapper.Register(domain.ErrPermissionDenied, http.StatusForbidden, domain.CodePermissionDenied)
	response.DefaultErrorMapper.Register(domain.ErrUserNotFound, http.StatusNotFound, domain.CodeUserNotFound)
	operator := NewOperatorHandler(fixture.service)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(EvaluationScopeMiddleware())
	member := func(c *gin.Context) {
		index := 0
		if c.GetHeader("X-Test-Organization") == "b" {
			index = 1
		}
		role := domain.OrganizationRole(c.GetHeader("X-Test-Role"))
		if role == "" {
			role = domain.OrganizationRoleOwner
		}
		c.Set("userID", fixture.users[index].ID)
		c.Request = c.Request.WithContext(domain.WithOrganizationContext(c.Request.Context(), domain.OrganizationContext{
			OrganizationID:   fixture.orgs[index].ID,
			OrganizationName: fixture.orgs[index].Name,
			OrganizationSlug: fixture.orgs[index].Slug,
			MembershipID:     uint(index + 1),
			UserID:           fixture.users[index].ID,
			Role:             role,
		}))
	}
	scoped := engine.Group("", member)
	scoped.GET("/feature-flags", handler.List)
	scoped.PUT("/feature-flags/:name/override", handler.SetOrganizationOverride)
	scoped.DELETE("/feature-flags/:name/override", handler.DeleteOrganizationOverride)

	operators := engine.Group("/operator", func(c *gin.Context) { c.Set("userID", fixture.users[0].ID) })
	operators.GET("/feature-flags", operator.List)
	operators.PUT("/feature-flags/:name/override", operator.SetAppOverride)
	operators.DELETE("/feature-flags/:name/override", operator.DeleteAppOverride)
	operators.PUT("/feature-flags/:name/user-overrides/:user_id", operator.SetUserOverride)
	operators.DELETE("/feature-flags/:name/user-overrides/:user_id", operator.DeleteUserOverride)

	fixture.engine = engine
	return fixture
}

type flagCall struct {
	method       string
	path         string
	body         string
	ifMatch      string
	organization string
	role         string
}

func (f handlerFixture) do(call flagCall) *httptest.ResponseRecorder {
	request := httptest.NewRequest(call.method, call.path, bytes.NewBufferString(call.body))
	if call.body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if call.ifMatch != "" {
		request.Header.Set("If-Match", call.ifMatch)
	}
	request.Header.Set("X-Test-Organization", call.organization)
	request.Header.Set("X-Test-Role", call.role)
	recorder := httptest.NewRecorder()
	f.engine.ServeHTTP(recorder, request)
	return recorder
}

func decodeFlags(t *testing.T, recorder *httptest.ResponseRecorder) map[string]FeatureFlagResponse {
	t.Helper()
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var payload struct {
		Data []FeatureFlagResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
	flags := make(map[string]FeatureFlagResponse, len(payload.Data))
	for _, flag := range payload.Data {
		flags[flag.Name] = flag
	}
	return flags
}

func errorCodeOf(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		ErrorCode string `json:"error_code"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	return body.ErrorCode
}

func TestListShowsDefaultsAndNeverAnotherOrganizationsOverride(t *testing.T) {
	fixture := newHandlerFixture(t)
	path := "/feature-flags/" + flagCheckout + "/override"

	set := fixture.do(flagCall{method: http.MethodPut, path: path, body: `{"enabled":true}`, ifMatch: `"feature-override-v0"`})
	require.Equal(t, http.StatusOK, set.Code, set.Body.String())
	assert.Equal(t, `"feature-override-v1"`, set.Header().Get("ETag"))
	assert.Equal(t, "private, no-store", set.Header().Get("Cache-Control"))

	mine := decodeFlags(t, fixture.do(flagCall{method: http.MethodGet, path: "/feature-flags"}))
	require.Len(t, mine, 3)
	assert.True(t, mine[flagCheckout].Enabled)
	require.Len(t, mine[flagCheckout].Overrides, 1)
	assert.Equal(t, domain.FeatureScopeOrganization, mine[flagCheckout].Overrides[0].Scope)
	assert.Equal(t, uint64(1), mine[flagCheckout].Overrides[0].Version)
	require.NotNil(t, mine[flagCheckout].Overrides[0].UpdatedBy)
	assert.Equal(t, fixture.users[0].ID, *mine[flagCheckout].Overrides[0].UpdatedBy)
	assert.Equal(t, domain.FeatureRuleOff, mine[flagCheckout].Default.Kind)
	assert.Nil(t, mine[flagCheckout].Default.Percentage)
	require.NotNil(t, mine[flagSearch].Default.Percentage)
	assert.Equal(t, 50, *mine[flagSearch].Default.Percentage)
	assert.Equal(t, "New checkout flow.", mine[flagCheckout].Description)

	theirs := decodeFlags(t, fixture.do(flagCall{method: http.MethodGet, path: "/feature-flags", organization: "b"}))
	assert.False(t, theirs[flagCheckout].Enabled)
	assert.Empty(t, theirs[flagCheckout].Overrides, "organization B cannot see organization A's override")

	stolen := fixture.do(flagCall{method: http.MethodDelete, path: path, ifMatch: `"feature-override-v1"`, organization: "b"})
	assert.Equal(t, http.StatusNotFound, stolen.Code)
	assert.Equal(t, domain.CodeFeatureOverrideNotFound, errorCodeOf(t, stolen))
}

func TestOverrideMutationRequiresRoleVersionAndKnownFlag(t *testing.T) {
	fixture := newHandlerFixture(t)
	path := "/feature-flags/" + flagCheckout + "/override"

	forbidden := fixture.do(flagCall{method: http.MethodPut, path: path, body: `{"enabled":true}`, ifMatch: `"feature-override-v0"`, role: "member"})
	assert.Equal(t, http.StatusForbidden, forbidden.Code)
	assert.Equal(t, domain.CodePermissionDenied, errorCodeOf(t, forbidden))
	readable := fixture.do(flagCall{method: http.MethodGet, path: "/feature-flags", role: "member"})
	assert.Equal(t, http.StatusOK, readable.Code)

	missing := fixture.do(flagCall{method: http.MethodPut, path: path, body: `{"enabled":true}`})
	assert.Equal(t, http.StatusPreconditionRequired, missing.Code)
	assert.Equal(t, domain.CodeFeatureOverridePreconditionRequired, errorCodeOf(t, missing))

	malformed := fixture.do(flagCall{method: http.MethodPut, path: path, body: `{"enabled":true}`, ifMatch: `"setting-v0"`})
	assert.Equal(t, http.StatusBadRequest, malformed.Code)
	assert.Equal(t, domain.CodeInvalidInput, errorCodeOf(t, malformed))

	noValue := fixture.do(flagCall{method: http.MethodPut, path: path, body: `{}`, ifMatch: `"feature-override-v0"`})
	assert.Equal(t, http.StatusUnprocessableEntity, noValue.Code)

	wrongType := fixture.do(flagCall{method: http.MethodPut, path: path, body: `{"enabled":"yes"}`, ifMatch: `"feature-override-v0"`})
	assert.Equal(t, http.StatusBadRequest, wrongType.Code)
	assert.Equal(t, domain.CodeInvalidInput, errorCodeOf(t, wrongType))

	unknown := fixture.do(flagCall{method: http.MethodPut, path: "/feature-flags/missing.flag/override", body: `{"enabled":true}`, ifMatch: `"feature-override-v0"`})
	assert.Equal(t, http.StatusNotFound, unknown.Code)
	assert.Equal(t, domain.CodeFeatureFlagNotFound, errorCodeOf(t, unknown))

	created := fixture.do(flagCall{method: http.MethodPut, path: path, body: `{"enabled":false}`, ifMatch: `"feature-override-v0"`})
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())

	stale := fixture.do(flagCall{method: http.MethodPut, path: path, body: `{"enabled":true}`, ifMatch: `"feature-override-v0"`})
	assert.Equal(t, http.StatusPreconditionFailed, stale.Code)
	assert.Equal(t, domain.CodeFeatureOverrideVersionConflict, errorCodeOf(t, stale))

	staleDelete := fixture.do(flagCall{method: http.MethodDelete, path: path, ifMatch: `"feature-override-v9"`})
	assert.Equal(t, http.StatusPreconditionFailed, staleDelete.Code)

	deleted := fixture.do(flagCall{method: http.MethodDelete, path: path, ifMatch: `"feature-override-v1"`})
	assert.Equal(t, http.StatusNoContent, deleted.Code)
	assert.Empty(t, deleted.Body.String())
}

func TestOperatorSurfaceManagesAppAndUserOverrides(t *testing.T) {
	fixture := newHandlerFixture(t)
	appPath := "/operator/feature-flags/" + flagLegacy + "/override"

	off := fixture.do(flagCall{method: http.MethodPut, path: appPath, body: `{"enabled":false}`, ifMatch: `"feature-override-v0"`})
	require.Equal(t, http.StatusOK, off.Code, off.Body.String())

	operatorView := decodeFlags(t, fixture.do(flagCall{method: http.MethodGet, path: "/operator/feature-flags"}))
	assert.False(t, operatorView[flagLegacy].Enabled)
	require.Len(t, operatorView[flagLegacy].Overrides, 1)
	assert.Equal(t, domain.FeatureScopeApp, operatorView[flagLegacy].Overrides[0].Scope)

	// The app override reaches every organization, and each can see it.
	memberView := decodeFlags(t, fixture.do(flagCall{method: http.MethodGet, path: "/feature-flags", organization: "b"}))
	assert.False(t, memberView[flagLegacy].Enabled)
	require.Len(t, memberView[flagLegacy].Overrides, 1)

	userPath := "/operator/feature-flags/" + flagLegacy + "/user-overrides/" + uintString(fixture.users[1].ID)
	on := fixture.do(flagCall{method: http.MethodPut, path: userPath, body: `{"enabled":true}`, ifMatch: `"feature-override-v0"`})
	require.Equal(t, http.StatusOK, on.Code, on.Body.String())

	forUser := decodeFlags(t, fixture.do(flagCall{method: http.MethodGet, path: "/operator/feature-flags?user_id=" + uintString(fixture.users[1].ID)}))
	assert.True(t, forUser[flagLegacy].Enabled)
	require.Len(t, forUser[flagLegacy].Overrides, 2)
	assert.Equal(t, domain.FeatureScopeUser, forUser[flagLegacy].Overrides[0].Scope)

	// User B now has the flag in any organization; user A still follows the app override.
	assert.True(t, decodeFlags(t, fixture.do(flagCall{method: http.MethodGet, path: "/feature-flags", organization: "b"}))[flagLegacy].Enabled)
	assert.False(t, decodeFlags(t, fixture.do(flagCall{method: http.MethodGet, path: "/feature-flags"}))[flagLegacy].Enabled)

	ghost := fixture.do(flagCall{method: http.MethodPut, path: "/operator/feature-flags/" + flagLegacy + "/user-overrides/999999", body: `{"enabled":true}`, ifMatch: `"feature-override-v0"`})
	assert.Equal(t, http.StatusNotFound, ghost.Code)
	assert.Equal(t, domain.CodeUserNotFound, errorCodeOf(t, ghost))

	removedUser := fixture.do(flagCall{method: http.MethodDelete, path: userPath, ifMatch: `"feature-override-v1"`})
	assert.Equal(t, http.StatusNoContent, removedUser.Code)
	removedApp := fixture.do(flagCall{method: http.MethodDelete, path: appPath, ifMatch: `"feature-override-v1"`})
	assert.Equal(t, http.StatusNoContent, removedApp.Code)
	assert.True(t, decodeFlags(t, fixture.do(flagCall{method: http.MethodGet, path: "/operator/feature-flags"}))[flagLegacy].Enabled)
}

// A route owned by any other module gets the evaluation scope once the starter's middleware is
// registered, so its flag checks share one query without naming a middleware.
func TestRegisterMiddlewareGivesEveryRouteAnEvaluationScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	routes := router.New(engine)
	(&Handler{}).RegisterMiddleware(routes.OwnedBy(config.StarterFeature))

	store := newMemoryStore()
	svc := NewService(testCatalog(t), store, selectedConfig())
	routes.Group("/v1", func(api *router.Router) {
		api.GET("/elsewhere", func(c *gin.Context) {
			ctx := domain.WithFeatureSubject(c.Request.Context(), domain.FeatureSubject{UserID: 11})
			svc.Enabled(ctx, flagCheckout)
			svc.Enabled(ctx, flagSearch)
			svc.Enabled(ctx, flagLegacy)
			c.Status(http.StatusNoContent)
		})
	})

	for request := 1; request <= 2; request++ {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/elsewhere", nil))
		require.Equal(t, http.StatusNoContent, recorder.Code)
		assert.Equal(t, request, store.loadCount(), "one query per request, none shared between requests")
	}
}

func TestHideOperatorActorsKeepsOnlyOrganizationActors(t *testing.T) {
	operator, admin := uint(7), uint(42)
	flags := []*FeatureFlagResponse{{
		Name: "billing.new_checkout",
		Overrides: []*FeatureOverrideResponse{
			{Scope: domain.FeatureScopeApp, UpdatedBy: &operator},
			{Scope: domain.FeatureScopeUser, UpdatedBy: &operator},
			{Scope: domain.FeatureScopeOrganization, UpdatedBy: &admin},
		},
	}, nil}

	hideOperatorActors(flags)

	overrides := flags[0].Overrides
	if overrides[0].UpdatedBy != nil || overrides[1].UpdatedBy != nil {
		t.Fatal("an organization member must not see who set an app or user override")
	}
	if overrides[2].UpdatedBy == nil || *overrides[2].UpdatedBy != admin {
		t.Fatal("the organization's own override keeps its actor")
	}
}
