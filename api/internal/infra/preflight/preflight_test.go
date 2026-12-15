package preflight

import (
	"errors"
	"strings"
	"testing"
)

func TestSortOrdersByCodeOwnerMessage(t *testing.T) {
	problems := []Problem{
		{Code: CodeRouteDuplicate, Owner: "user", Message: "b"},
		{Code: CodeErrorCodeUnknown, Owner: "user", Message: "z"},
		{Code: CodeRouteDuplicate, Owner: "audit", Message: "c"},
		{Code: CodeRouteDuplicate, Owner: "user", Message: "a"},
	}
	Sort(problems)

	got := make([]string, 0, len(problems))
	for _, problem := range problems {
		got = append(got, problem.Code+"/"+problem.Owner+"/"+problem.Message)
	}
	want := "error.code_unknown/user/z route.duplicate/audit/c route.duplicate/user/a route.duplicate/user/b"
	if strings.Join(got, " ") != want {
		t.Fatalf("Sort() = %v, want %s", got, want)
	}
}

func TestAsErrorListsEveryProblem(t *testing.T) {
	if err := AsError(nil); err != nil {
		t.Fatalf("AsError(nil) = %v, want nil", err)
	}

	err := AsError([]Problem{
		{Code: CodeRouteDuplicate, Owner: "user", Message: "GET /v1/a is registered more than once", Hint: "remove one"},
		{Code: CodeMiddlewareUnregistered, Owner: "asset", Message: `middleware "auht" is never registered`},
	})
	var listed *Error
	if !errors.As(err, &listed) || len(listed.Problems) != 2 {
		t.Fatalf("AsError() = %#v, want *Error with two problems", err)
	}
	text := err.Error()
	for _, fragment := range []string{
		"2 problem(s)",
		"[route.duplicate] user: GET /v1/a is registered more than once (fix: remove one)",
		`[middleware.unregistered] asset: middleware "auht" is never registered`,
	} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("Error() = %q, missing %q", text, fragment)
		}
	}
}
