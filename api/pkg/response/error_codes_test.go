package response

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestTransportErrorCodesListsEveryConstant(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "error_codes.go", nil, 0)
	if err != nil {
		t.Fatalf("parse error_codes.go: %v", err)
	}
	listed := TransportErrorCodes()
	declared := 0
	ast.Inspect(file, func(node ast.Node) bool {
		spec, ok := node.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for index, name := range spec.Names {
			if !strings.HasPrefix(name.Name, "ErrorCode") || index >= len(spec.Values) {
				continue
			}
			literal, ok := spec.Values[index].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				continue
			}
			value, _ := strconv.Unquote(literal.Value)
			declared++
			if !slices.Contains(listed, value) {
				t.Errorf("TransportErrorCodes() is missing %s (%q)", name.Name, value)
			}
		}
		return true
	})
	if declared == 0 || declared != len(listed) {
		t.Fatalf("TransportErrorCodes() has %d entries, want one per constant (%d)", len(listed), declared)
	}
}

func TestErrorMapperRecordsReplacedRegistrations(t *testing.T) {
	sentinel := errors.New("sentinel")
	mapper := &ErrorMapper{}
	mapper.Register(sentinel, http.StatusNotFound, "TEST.NOT_FOUND")
	mapper.Register(sentinel, http.StatusNotFound, "TEST.NOT_FOUND") // identical repeat
	mapper.Register(sentinel, http.StatusConflict, "TEST.CONFLICT")

	registrations := mapper.Registrations()
	if len(registrations) != 2 {
		t.Fatalf("Registrations() = %#v, want the original and the replacement", registrations)
	}
	if registrations[0].Descriptor.ErrorCode != "TEST.NOT_FOUND" || registrations[1].Descriptor.ErrorCode != "TEST.CONFLICT" {
		t.Fatalf("Registrations() = %#v, want registration order", registrations)
	}
	if got := mapper.GetErrorCode(sentinel); got != "TEST.CONFLICT" {
		t.Fatalf("GetErrorCode() = %q, want the latest registration", got)
	}
}
