package feature

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

func TestPermissionRoutesAreAbsentByDefault(t *testing.T) {
	NewTestCase(t).
		Get("/v1/permissions").
		Call().
		AssertNotFound()
}

// TestPermissionRoutesEnforceDeclaredPermissions drives the production assembly: real
// authentication, real organization context, and the route-declared keys enforced by the guard.
func TestPermissionRoutesEnforceDeclaredPermissions(t *testing.T) {
	invitationTokens := make(chan string, 4)
	previousTransport := http.DefaultTransport
	http.DefaultTransport = &organizationEmailTransport{invitationTokens: invitationTokens}
	t.Cleanup(func() { http.DefaultTransport = previousTransport })
	engine := setupApp(t, func(cfg *config.Config) {
		cfg.Email.From = "FastBuild <noreply@example.com>"
		cfg.Email.ResendAPIKey = "feature-test-key"
		cfg.Email.RequestTimeout = time.Second
	}, "organization", "permission")
	tc := testplatform.NewTestCase(t, engine)
	owner := registerOrganizationTestUser(t, tc, "permission-owner", "permission-owner@example.com")
	member := registerOrganizationTestUser(t, tc, "permission-member", "permission-member@example.com")
	outsider := registerOrganizationTestUser(t, tc, "permission-outsider", "permission-outsider@example.com")

	created := tc.Post("/v1/organizations").
		WithToken(owner.Token).
		WithJSON(map[string]any{"name": "Permission Org", "slug": "permission-org"}).
		Call().
		AssertCreated().
		JSON()["data"].(map[string]interface{})
	organizationID := fmt.Sprintf("%.0f", created["id"].(float64))
	inviteAndAcceptOrganizationMember(t, tc, owner.Token, member, organizationID, "member", invitationTokens)

	membersJSON := tc.Get("/v1/organizations/" + organizationID + "/members").
		WithToken(owner.Token).
		Call().
		AssertOk().
		JSON()
	var memberID string
	for _, item := range membersJSON["data"].([]interface{}) {
		entry := item.(map[string]interface{})
		if uint(entry["user_id"].(float64)) == member.ID {
			memberID = fmt.Sprintf("%.0f", entry["id"].(float64))
		}
	}
	require.NotEmpty(t, memberID)
	assignmentsPath := "/v1/organization-members/" + memberID + "/access-roles"

	call := func(tc *testplatform.TestCase, token string) *testplatform.TestCase {
		return tc.WithToken(token).WithHeader("Organization-Id", organizationID)
	}
	assertDenied := func(response *testplatform.TestResponse) {
		t.Helper()
		response.AssertForbidden().
			AssertJSONPath("error_code", "PERMISSION.DENIED").
			AssertJSONPath("message", "Permission denied")
	}

	// The owner holds every registered permission.
	call(tc.Get("/v1/permissions"), owner.Token).Call().AssertOk()
	readerRole := call(tc.Post("/v1/access-roles"), owner.Token).
		WithJSON(map[string]any{
			"name":        "Role reader",
			"slug":        "role-reader",
			"permissions": []string{"permission.roles.read"},
		}).
		Call().
		AssertCreated().
		JSON()["data"].(map[string]interface{})
	readerRoleID := readerRole["id"].(float64)
	rolePath := fmt.Sprintf("/v1/access-roles/%.0f", readerRoleID)

	// A member without access roles keeps the membership-only route and is denied every route
	// that declares a key.
	call(tc.Get("/v1/permission-context"), member.Token).Call().AssertOk().
		AssertJSONPath("data.is_owner", false)
	assertDenied(call(tc.Get("/v1/permissions"), member.Token).
		WithHeader("X-Request-ID", "req-permission-denied").
		Call().
		AssertJSONPath("request_id", "req-permission-denied"))
	assertDenied(call(tc.Get("/v1/access-roles"), member.Token).Call())
	assertDenied(call(tc.Get(rolePath), member.Token).Call())
	assertDenied(call(tc.Delete(rolePath), member.Token).Call())
	assertDenied(call(tc.Get(assignmentsPath), member.Token).Call())
	// The guard answers before the handler binds the body: an invalid payload is still 403, not a
	// validation error that would reveal the request reached the handler.
	assertDenied(call(tc.Post("/v1/access-roles"), member.Token).WithJSON(map[string]any{"slug": 7}).Call())
	assertDenied(call(tc.Patch(rolePath), member.Token).WithJSON(map[string]any{"permissions": "all"}).Call())
	assertDenied(call(tc.Put(assignmentsPath), member.Token).WithJSON(map[string]any{"access_role_ids": "all"}).Call())

	// Granting exactly permission.roles.read opens the read routes and nothing else.
	call(tc.Put(assignmentsPath), owner.Token).
		WithJSON(map[string]any{"access_role_ids": []float64{readerRoleID}}).
		Call().
		AssertOk()
	call(tc.Get("/v1/permissions"), member.Token).Call().AssertOk()
	call(tc.Get("/v1/access-roles"), member.Token).Call().AssertOk()
	call(tc.Get(rolePath), member.Token).Call().AssertOk()
	assertDenied(call(tc.Post("/v1/access-roles"), member.Token).
		WithJSON(map[string]any{"name": "Escalation", "slug": "escalation", "permissions": []string{}}).
		Call())
	assertDenied(call(tc.Get(assignmentsPath), member.Token).Call())
	assertDenied(call(tc.Put(assignmentsPath), member.Token).
		WithJSON(map[string]any{"access_role_ids": []float64{}}).
		Call())

	// Declared routes still require authentication and a verified membership first.
	// A test case keeps headers between calls, so these two start from a clean one.
	testplatform.NewTestCase(t, engine).Get("/v1/permissions").
		WithHeader("Organization-Id", organizationID).
		Call().
		AssertUnauthorized()
	testplatform.NewTestCase(t, engine).Get("/v1/permissions").
		WithToken(member.Token).
		Call().
		AssertStatus(http.StatusBadRequest).
		AssertJSONPath("error_code", "ORGANIZATION.CONTEXT_REQUIRED")
	call(tc.Get("/v1/permissions"), outsider.Token).Call().
		AssertNotFound().
		AssertJSONPath("error_code", "ORGANIZATION.NOT_FOUND")

	// Revocation takes effect on the next request without a new credential.
	call(tc.Put(assignmentsPath), owner.Token).
		WithJSON(map[string]any{"access_role_ids": []float64{}}).
		Call().
		AssertOk()
	assertDenied(call(tc.Get("/v1/permissions"), member.Token).Call())
}
