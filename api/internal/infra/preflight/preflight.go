// Package preflight defines the shared shape of an assembly problem: a defect in how routes,
// middleware, starters, error mappings, or permissions are put together that is knowable before the
// process serves a request. Checks return every problem they find so startup and `fastbuild doctor`
// can list them together instead of stopping at the first one.
package preflight

import (
	"fmt"
	"slices"
	"strings"
)

// Stable problem codes. A code names one kind of defect and never changes meaning; tools and tests
// branch on it instead of on message text.
const (
	CodeRouteDuplicate         = "route.duplicate"
	CodeRouteAmbiguous         = "route.ambiguous"
	CodeRouteConflict          = "route.conflict"
	CodeRouteDuplicateName     = "route.duplicate_name"
	CodeMiddlewareUnregistered = "middleware.unregistered"
	CodeMiddlewareDuplicate    = "middleware.duplicate"
	CodeErrorMappingConflict   = "error.mapping_conflict"
	CodeErrorCodeUnknown       = "error.code_unknown"
	CodeErrorCodeDuplicate     = "error.code_duplicate"
	CodeErrorCodeMalformed     = "error.code_malformed"
	CodeErrorStatusInvalid     = "error.status_invalid"
	CodePermissionKeyUnknown   = "permission.key_unknown"
	CodePermissionDeclaration  = "permission.declaration_invalid"
	CodeStarterAssetUnknown    = "starter.asset_unknown"
	CodeStarterAssetDuplicate  = "starter.asset_duplicate_owner"
	CodeStarterAssetUnowned    = "starter.asset_unowned"
	CodeStarterSelection       = "starter.selection_invalid"
	CodeAssemblyUnavailable    = "assembly.unavailable"
)

// OwnerCore names problems owned by the HTTP kernel or shared infrastructure rather than a starter.
const OwnerCore = "core"

// Problem is one assembly defect.
type Problem struct {
	// Code is the stable machine-readable kind of defect.
	Code string `json:"code"`
	// Owner is the starter (or "core") whose code must change.
	Owner string `json:"owner"`
	// Message states what is wrong, naming the route, key, or code involved.
	Message string `json:"message"`
	// Hint states how to fix it.
	Hint string `json:"hint"`
}

// String renders the problem on one line for terminals and logs.
func (p Problem) String() string {
	line := fmt.Sprintf("[%s] %s: %s", p.Code, p.Owner, p.Message)
	if p.Hint != "" {
		line += " (fix: " + p.Hint + ")"
	}
	return line
}

// Sort orders problems by code, owner, and message so every report is deterministic.
func Sort(problems []Problem) {
	slices.SortStableFunc(problems, func(a, b Problem) int {
		if order := strings.Compare(a.Code, b.Code); order != 0 {
			return order
		}
		if order := strings.Compare(a.Owner, b.Owner); order != 0 {
			return order
		}
		return strings.Compare(a.Message, b.Message)
	})
}

// Error carries a complete problem list through an error return or a panic.
type Error struct {
	Problems []Problem
}

// Error lists every problem, one per line.
func (e *Error) Error() string {
	if e == nil || len(e.Problems) == 0 {
		return "assembly validation failed"
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "assembly validation found %d problem(s):", len(e.Problems))
	for _, problem := range e.Problems {
		builder.WriteString("\n  - ")
		builder.WriteString(problem.String())
	}
	return builder.String()
}

// AsError returns nil for an empty list and an *Error otherwise.
func AsError(problems []Problem) error {
	if len(problems) == 0 {
		return nil
	}
	return &Error{Problems: problems}
}
