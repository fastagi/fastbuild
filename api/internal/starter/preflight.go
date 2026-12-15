package starter

import (
	"fmt"
	"slices"

	"github.com/fastagi/fastbuild/api/database/migrations"
	"github.com/fastagi/fastbuild/api/database/seeders"
	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
)

// assetKind names one family of starter-owned bootstrap assets in problem messages.
type assetKind struct {
	noun      string // "migration" or "seeder"
	ownerHint string
}

var (
	migrationAssets = assetKind{
		noun:      "migration",
		ownerHint: "list it in one starter manifest (WithStarterMigrationNames) or in coreMigrations",
	}
	seederAssets = assetKind{
		noun:      "seeder",
		ownerHint: "list it in one starter manifest (WithStarterSeederNames)",
	}
)

// assetClaim is one owner's list of asset names.
type assetClaim struct {
	owner string
	names []string
}

// AssetProblems checks migration and seeder ownership across the whole starter catalog, including
// optional starters that are not selected. Applying a manifest already rejects an unknown or
// doubly-owned asset, but only for the selected starters and only the first one; this pass also
// finds the asset no starter owns, which would otherwise never run anywhere.
func AssetProblems() []preflight.Problem {
	catalog, err := AvailableCatalog()
	if err != nil {
		return []preflight.Problem{{
			Code:    preflight.CodeStarterSelection,
			Owner:   preflight.OwnerCore,
			Message: err.Error(),
			Hint:    "fix the starter manifests in internal/starter/defaults.go",
		}}
	}

	migrationClaims := []assetClaim{{owner: preflight.OwnerCore, names: coreMigrations}}
	var seederClaims []assetClaim
	for _, entry := range catalog.Entries() {
		migrationClaims = append(migrationClaims, assetClaim{owner: entry.Name, names: entry.MigrationNames})
		seederClaims = append(seederClaims, assetClaim{owner: entry.Name, names: entry.SeederNames})
	}

	seederNames := make([]string, 0, len(seeders.All()))
	for _, seeder := range seeders.All() {
		if !isNilValue(seeder) {
			seederNames = append(seederNames, seeder.Name())
		}
	}

	problems := checkAssetOwnership(migrationAssets, migrationClaims, migrations.Names())
	return append(problems, checkAssetOwnership(seederAssets, seederClaims, seederNames)...)
}

// checkAssetOwnership compares what owners claim with what is registered: every claimed name must
// exist, every name must have exactly one owner, and every registered name must be claimed.
func checkAssetOwnership(kind assetKind, claims []assetClaim, registered []string) []preflight.Problem {
	known := make(map[string]struct{}, len(registered))
	for _, name := range registered {
		known[name] = struct{}{}
	}

	var problems []preflight.Problem
	owners := make(map[string]string, len(registered))
	for _, claim := range claims {
		for _, name := range claim.names {
			if _, exists := known[name]; !exists {
				problems = append(problems, preflight.Problem{
					Code:    preflight.CodeStarterAssetUnknown,
					Owner:   claim.owner,
					Message: fmt.Sprintf("%s %q is listed by %s but is not registered", kind.noun, name, claim.owner),
					Hint:    fmt.Sprintf("register the %s or remove the name from the manifest", kind.noun),
				})
				continue
			}
			if previous, owned := owners[name]; owned {
				problems = append(problems, preflight.Problem{
					Code:    preflight.CodeStarterAssetDuplicate,
					Owner:   claim.owner,
					Message: fmt.Sprintf("%s %q is owned by both %s and %s", kind.noun, name, previous, claim.owner),
					Hint:    fmt.Sprintf("keep the %s in exactly one owner", kind.noun),
				})
				continue
			}
			owners[name] = claim.owner
		}
	}

	unowned := make([]string, 0)
	for name := range known {
		if _, owned := owners[name]; !owned {
			unowned = append(unowned, name)
		}
	}
	slices.Sort(unowned)
	for _, name := range unowned {
		problems = append(problems, preflight.Problem{
			Code:    preflight.CodeStarterAssetUnowned,
			Owner:   preflight.OwnerCore,
			Message: fmt.Sprintf("%s %q is registered but no starter owns it, so it never runs", kind.noun, name),
			Hint:    kind.ownerHint,
		})
	}
	return problems
}
