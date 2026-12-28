package ai

import (
	"errors"
	"strings"
	"testing"
)

func TestSchemaChecksValues(t *testing.T) {
	const object = `{"type":"object","properties":{"amount":{"type":"integer","minimum":1,"maximum":100},"to":{"type":["string","null"],"minLength":2,"maxLength":4,"pattern":"^[a-z]+$"},"kind":{"enum":["a","b"]}},"required":["amount"],"additionalProperties":false}`
	const tree = `{"$ref":"#/$defs/node","$defs":{"node":{"type":"object","properties":{"next":{"anyOf":[{"$ref":"#/$defs/node"},{"type":"null"}]}},"required":["next"]}}}`
	tests := []struct {
		schema, value, want string // want is part of the error, empty when valid
	}{
		{object, `{"amount":5,"to":"abc","kind":"a"}`, ""},
		{object, `{"amount":5.0,"to":null}`, ""},
		{object, `{}`, "v.amount is required"},
		{object, `{"amount":"5"}`, "v.amount must be of type integer"},
		{object, `{"amount":1.5}`, "v.amount must be of type integer"},
		{object, `{"amount":0}`, "too small"},
		{object, `{"amount":101}`, "too large"},
		{object, `{"amount":1e999}`, "v.amount"},
		{object, `{"amount":1,"to":"a"}`, "at least 2"},
		{object, `{"amount":1,"to":"abcde"}`, "at most 4"},
		{object, `{"amount":1,"to":"ABC"}`, "pattern"},
		{object, `{"amount":1,"kind":"c"}`, "allowed values"},
		{object, `{"amount":1,"secret-name":1}`, "v has a property the schema does not allow"},
		{`{"type":"object","properties":{"amount":{"type":"integer"}}}`, `{"amount":1,"AMOUNT":1000}`, "differs"},
		{`{"type":"object","additionalProperties":{"type":"number"}}`, `{"a":"x"}`, "v.* must be of type number"},
		{`{"type":"array","items":{"type":"boolean"},"minItems":1,"maxItems":2,"uniqueItems":true}`, `[true,false]`, ""},
		{`{"type":"array","items":{"type":"boolean"}}`, `[true,1]`, "v[1] must be"},
		{`{"minItems":1}`, `[]`, "at least 1"},
		{`{"maxItems":1}`, `[1,2]`, "at most 1"},
		{`{"uniqueItems":true}`, `[{"a":1,"b":2},{"b":2,"a":1}]`, "repeat"},
		{`{"exclusiveMinimum":0,"exclusiveMaximum":1}`, `0`, "too small"},
		{`{"exclusiveMaximum":1}`, `1`, "too large"},
		{`{"multipleOf":0.01}`, `19.99`, ""},
		{`{"multipleOf":0.01}`, `19.999`, "multiple"},
		{`{"const":{"a":[1]}}`, `{"a":[1.0]}`, ""},
		{`{"const":1,"enum":[1,2]}`, `2`, "allowed values"},
		{`{"enum":[9007199254740993]}`, `9007199254740992`, "allowed values"},
		{`{"oneOf":[{"type":"number"},{"type":"integer"}]}`, `1`, "exactly one"},
		{`{"allOf":[{"type":"number"},{"minimum":2}]}`, `1`, "too small"},
		{`{"properties":{"a":false}}`, `{"a":1}`, "v.a is not allowed"},
		{tree, `{"next":{"next":null}}`, ""},
		{tree, `{"next":{"next":1}}`, "any allowed form"},
		{`{"$ref":"#"}`, `1`, "nested too deeply"},
	}
	for _, tt := range tests {
		schema, err := compileSchema([]byte(tt.schema))
		if err != nil {
			t.Fatalf("compile %s: %v", tt.schema, err)
		}
		value, err := decodeJSONValue([]byte(tt.value))
		if err != nil {
			t.Fatalf("decode %s: %v", tt.value, err)
		}
		err = schema.check(value, "v")
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s against %s: error = %v, want %q", tt.value, tt.schema, err, tt.want)
		}
		if err != nil && strings.Contains(err.Error(), "secret-name") {
			t.Errorf("error repeats content of the value: %v", err)
		}
	}
}

func TestSchemaRejectsWhatItCannotEnforce(t *testing.T) {
	deep := strings.Repeat(`{"items":`, 70) + `{}` + strings.Repeat(`}`, 70)
	for _, schema := range []string{
		`[]`, `nope`, `{"nullable":true}`, `{"not":{}}`, `{"if":{}}`, `{"patternProperties":{}}`, `{"type":"text"}`,
		`{"type":[]}`, `{"required":"a"}`, `{"required":[1]}`, `{"enum":[]}`, `{"anyOf":[]}`, `{"minLength":-1}`,
		`{"minimum":"1"}`, `{"multipleOf":0}`, `{"pattern":"(?=x)"}`, `{"properties":[]}`, `{"items":1}`,
		`{"$ref":"https://example.com/s"}`, `{"$ref":"#/$defs/missing"}`, `{"properties":{"a":{"$defs":{}}}}`, `{"$defs":1}`, deep,
	} {
		if _, err := compileSchema([]byte(schema)); !errors.Is(err, errUnsupportedSchema) {
			t.Errorf("compile %.60s: error = %v, want errUnsupportedSchema", schema, err)
		}
	}
}

func TestSchemaCheckIsBoundedForRecursiveAlternatives(t *testing.T) {
	schema, err := compileSchema([]byte(`{"$ref":"#/$defs/n","$defs":{"n":{"oneOf":[{"type":"null"},{"type":"object","properties":{"a":{"$ref":"#/$defs/n"}}},{"type":"object","properties":{"a":{"$ref":"#/$defs/n"}},"required":["b"]}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	value, err := decodeJSONValue([]byte(strings.Repeat(`{"a":`, 20) + `null` + strings.Repeat(`}`, 20)))
	if err != nil {
		t.Fatal(err)
	}
	if err = schema.check(value, "v"); err != nil {
		t.Fatalf("a moderately nested value failed: %v", err)
	}
	flat, err := compileSchema([]byte(`{"anyOf":[{"$ref":"#"},{"$ref":"#"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err = flat.check(value, "v"); err == nil || !strings.Contains(err.Error(), "too complex") {
		t.Fatalf("error = %v, want the work limit", err)
	}
}
