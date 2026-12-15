package permission

import (
	"strings"
	"testing"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
)

func TestHandlerPreflightReportsRequiredKeysOutsideCatalog(t *testing.T) {
	catalog, err := NewDefaultCatalog()
	if err != nil {
		t.Fatalf("NewDefaultCatalog() error = %v", err)
	}
	service := NewService(nil, catalog)
	guard := NewGuard(service, catalog)
	handler := NewHandler(service, guard)

	guard.Require(PermissionRolesRead)
	guard.Require("projects.read")
	guard.Require("projects.read") // the same key on a second route is one reference
	guard.Require("invoices.manage")

	problems := handler.Preflight()
	if len(problems) != 2 {
		t.Fatalf("Preflight() = %#v, want one problem per unknown key", problems)
	}
	for index, key := range []domain.PermissionKey{"invoices.manage", "projects.read"} {
		problem := problems[index]
		if problem.Code != preflight.CodePermissionKeyUnknown || problem.Owner != "permission" ||
			!strings.Contains(problem.Message, string(key)) || problem.Hint == "" {
			t.Fatalf("problem %d = %#v, want unknown key %s", index, problem, key)
		}
	}
}

func TestHandlerPreflightAcceptsCatalogKeys(t *testing.T) {
	catalog, err := NewDefaultCatalog()
	if err != nil {
		t.Fatalf("NewDefaultCatalog() error = %v", err)
	}
	service := NewService(nil, catalog)
	guard := NewGuard(service, catalog)
	for _, key := range DefaultPermissionKeys() {
		guard.Require(key)
	}

	if problems := NewHandler(service, guard).Preflight(); len(problems) != 0 {
		t.Fatalf("Preflight() = %#v, want none", problems)
	}
}
