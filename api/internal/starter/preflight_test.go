package starter

import (
	"strings"
	"testing"

	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
)

func TestCheckAssetOwnershipReportsEveryInconsistency(t *testing.T) {
	claims := []assetClaim{
		{owner: preflight.OwnerCore, names: []string{"create_queue"}},
		{owner: "user", names: []string{"create_users", "create_ghosts"}},
		{owner: "billing", names: []string{"create_users", "create_invoices"}},
	}
	registered := []string{"create_queue", "create_users", "create_invoices", "create_orphans"}

	problems := checkAssetOwnership(migrationAssets, claims, registered)

	want := map[string]string{
		preflight.CodeStarterAssetUnknown:   `migration "create_ghosts" is listed by user but is not registered`,
		preflight.CodeStarterAssetDuplicate: `migration "create_users" is owned by both user and billing`,
		preflight.CodeStarterAssetUnowned:   `migration "create_orphans" is registered but no starter owns it`,
	}
	if len(problems) != len(want) {
		t.Fatalf("checkAssetOwnership() = %#v, want %d problems", problems, len(want))
	}
	for _, problem := range problems {
		fragment, expected := want[problem.Code]
		if !expected || !strings.Contains(problem.Message, fragment) || problem.Hint == "" || problem.Owner == "" {
			t.Fatalf("unexpected problem %#v", problem)
		}
	}
}

func TestCheckAssetOwnershipAcceptsOneOwnerPerAsset(t *testing.T) {
	claims := []assetClaim{{owner: "user", names: []string{"create_users"}}, {owner: "audit", names: []string{"create_audit"}}}

	if problems := checkAssetOwnership(seederAssets, claims, []string{"create_users", "create_audit"}); len(problems) != 0 {
		t.Fatalf("checkAssetOwnership() = %#v, want none", problems)
	}
}

func TestScaffoldStarterAssetsAreConsistentlyOwned(t *testing.T) {
	if problems := AssetProblems(); len(problems) != 0 {
		t.Fatalf("AssetProblems() = %#v, want none for the scaffold catalog", problems)
	}
}
