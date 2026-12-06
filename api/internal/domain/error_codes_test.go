package domain

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestErrorCodesListsEveryDeclaredCodeOnce keeps ErrorCodes in step with the constants and rejects
// two constants that share one public value.
func TestErrorCodesListsEveryDeclaredCodeOnce(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "error_codes.go", nil, 0)
	if err != nil {
		t.Fatalf("parse error_codes.go: %v", err)
	}

	declared := make(map[string]string)
	ast.Inspect(file, func(node ast.Node) bool {
		spec, ok := node.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for index, name := range spec.Names {
			if !strings.HasPrefix(name.Name, "Code") || index >= len(spec.Values) {
				continue
			}
			literal, ok := spec.Values[index].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				continue
			}
			value, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatalf("unquote %s: %v", name.Name, err)
			}
			if previous, duplicate := declared[value]; duplicate {
				t.Errorf("error code %q is declared by both %s and %s", value, previous, name.Name)
			}
			declared[value] = name.Name
		}
		return true
	})
	if len(declared) == 0 {
		t.Fatal("no error code constants found in error_codes.go")
	}

	listed := ErrorCodes()
	for value, name := range declared {
		if !slices.Contains(listed, value) {
			t.Errorf("ErrorCodes() is missing %s (%q)", name, value)
		}
	}
	if len(listed) != len(declared) {
		t.Errorf("ErrorCodes() has %d entries, want one per declared constant (%d)", len(listed), len(declared))
	}
}
