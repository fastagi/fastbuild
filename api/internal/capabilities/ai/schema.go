package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxSchemaDepth bounds nesting in a schema and in a checked value, including a $ref that leads
// back to itself.
const maxSchemaDepth = 64

// maxSchemaSteps bounds how many schema nodes one check may visit.
const maxSchemaSteps = 1_000_000

var errUnsupportedSchema = errors.New("unsupported JSON Schema")

// schemaAnnotations are the keywords that describe a value without constraining it. "format" is
// one of them: JSON Schema does not assert it by default, and neither does this package.
var schemaAnnotations = []string{
	"$schema", "$id", "$comment", "title", "description", "default", "examples", "deprecated",
	"readOnly", "writeOnly", "format",
}

// valueSchema is a compiled JSON Schema. It supports the keywords tool arguments and structured
// answers use, and compiling rejects every other keyword: a constraint that would be ignored
// must not look enforced.
type valueSchema struct {
	reject     bool // the boolean schema false
	ref        *valueSchema
	types      []string
	enum       []any
	properties map[string]*valueSchema
	required   []string
	additional *valueSchema // nil allows any additional property
	items      *valueSchema
	allOf      []*valueSchema
	anyOf      []*valueSchema
	oneOf      []*valueSchema
	pattern    *regexp.Regexp
	minimum    *float64
	maximum    *float64
	aboveMin   *float64
	belowMax   *float64
	multipleOf *float64
	minLength  *int
	maxLength  *int
	minItems   *int
	maxItems   *int
	unique     bool
}

type schemaCompiler struct {
	definitions map[string]*valueSchema
}

// compileSchema parses a JSON Schema object. Its errors name keywords and are meant for the
// developer who wrote the schema.
func compileSchema(raw json.RawMessage) (*valueSchema, error) {
	decoded, err := decodeJSONValue(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: not valid JSON", errUnsupportedSchema)
	}
	object, ok := decoded.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: must be an object", errUnsupportedSchema)
	}

	root := &valueSchema{}
	compiler := &schemaCompiler{definitions: map[string]*valueSchema{"#": root}}
	bodies := make(map[string]any)
	for _, keyword := range []string{"$defs", "definitions"} {
		definitions, present := object[keyword]
		if !present {
			continue
		}
		named, isObject := definitions.(map[string]any)
		if !isObject {
			return nil, fmt.Errorf("%w: %s must be an object", errUnsupportedSchema, keyword)
		}
		for name, body := range named {
			pointer := "#/" + keyword + "/" + name
			compiler.definitions[pointer] = &valueSchema{}
			bodies[pointer] = body
		}
	}
	for pointer, body := range bodies {
		if err = compiler.compileInto(compiler.definitions[pointer], body, 1); err != nil {
			return nil, err
		}
	}
	if err = compiler.compileInto(root, object, 0); err != nil {
		return nil, err
	}
	return root, nil
}

func (c *schemaCompiler) compile(raw any, depth int) (*valueSchema, error) {
	schema := &valueSchema{}
	if err := c.compileInto(schema, raw, depth); err != nil {
		return nil, err
	}
	return schema, nil
}

func (c *schemaCompiler) compileInto(schema *valueSchema, raw any, depth int) error {
	if depth > maxSchemaDepth {
		return fmt.Errorf("%w: nested deeper than %d levels", errUnsupportedSchema, maxSchemaDepth)
	}
	if allowed, isBool := raw.(bool); isBool {
		schema.reject = !allowed
		return nil
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("%w: a schema must be an object or a boolean", errUnsupportedSchema)
	}
	for keyword, value := range object {
		if slices.Contains(schemaAnnotations, keyword) {
			continue
		}
		if err := c.compileKeyword(schema, keyword, value, depth); err != nil {
			return err
		}
	}
	return nil
}

func (c *schemaCompiler) compileKeyword(schema *valueSchema, keyword string, value any, depth int) error {
	invalid := func() error { return fmt.Errorf("%w: invalid value for %q", errUnsupportedSchema, keyword) }
	var err error
	ok := true
	switch keyword {
	case "$defs", "definitions":
		if depth != 0 {
			return fmt.Errorf("%w: %q is only supported at the root", errUnsupportedSchema, keyword)
		}
	case "$ref":
		var pointer string
		if pointer, ok = value.(string); ok {
			if schema.ref, ok = c.definitions[pointer]; !ok {
				return fmt.Errorf("%w: $ref must name a schema in the root $defs", errUnsupportedSchema)
			}
		}
	case "type":
		if name, isString := value.(string); isString {
			schema.types = []string{name}
		} else {
			schema.types, ok = stringList(value)
		}
		for _, name := range schema.types {
			ok = ok && slices.Contains([]string{"object", "array", "string", "number", "integer", "boolean", "null"}, name)
		}
		ok = ok && len(schema.types) > 0
	case "enum":
		schema.enum, ok = value.([]any)
		ok = ok && len(schema.enum) > 0
	case "const":
		// const and enum may both be present; an extra allOf member keeps them independent.
		schema.allOf = append(schema.allOf, &valueSchema{enum: []any{value}})
	case "properties":
		var named map[string]any
		if named, ok = value.(map[string]any); ok {
			schema.properties = make(map[string]*valueSchema, len(named))
			for name, body := range named {
				if schema.properties[name], err = c.compile(body, depth+1); err != nil {
					return err
				}
			}
		}
	case "required":
		schema.required, ok = stringList(value)
	case "additionalProperties":
		schema.additional, err = c.compile(value, depth+1)
	case "items":
		schema.items, err = c.compile(value, depth+1)
	case "allOf", "anyOf", "oneOf":
		var members []any
		if members, ok = value.([]any); !ok || len(members) == 0 {
			return invalid()
		}
		compiled := make([]*valueSchema, 0, len(members))
		for _, member := range members {
			next, compileErr := c.compile(member, depth+1)
			if compileErr != nil {
				return compileErr
			}
			compiled = append(compiled, next)
		}
		switch keyword {
		case "allOf":
			schema.allOf = append(schema.allOf, compiled...)
		case "anyOf":
			schema.anyOf = compiled
		default:
			schema.oneOf = compiled
		}
	case "pattern":
		var expression string
		if expression, ok = value.(string); ok {
			schema.pattern, err = regexp.Compile(expression)
			ok = err == nil
		}
	case "minimum":
		schema.minimum, ok = numberValue(value)
	case "maximum":
		schema.maximum, ok = numberValue(value)
	case "exclusiveMinimum":
		schema.aboveMin, ok = numberValue(value)
	case "exclusiveMaximum":
		schema.belowMax, ok = numberValue(value)
	case "multipleOf":
		schema.multipleOf, ok = numberValue(value)
		ok = ok && *schema.multipleOf > 0
	case "minLength":
		schema.minLength, ok = countValue(value)
	case "maxLength":
		schema.maxLength, ok = countValue(value)
	case "minItems":
		schema.minItems, ok = countValue(value)
	case "maxItems":
		schema.maxItems, ok = countValue(value)
	case "uniqueItems":
		schema.unique, ok = value.(bool)
	default:
		return fmt.Errorf("%w: keyword %q", errUnsupportedSchema, keyword)
	}
	if !ok {
		return invalid()
	}
	return err
}

// check reports the first way value breaks the schema. Its errors name only paths from the
// schema, never content of the value, so they are safe to return and to log.
func (s *valueSchema) check(value any, path string) error {
	work := &schemaWork{}
	err := s.match(value, path, 0, work)
	// oneOf could read an abandoned branch as one that does not match, so this always decides.
	if work.exceeded {
		return fmt.Errorf("%s is nested too deeply or too complex to check", path)
	}
	return err
}

// schemaWork bounds one check. Alternatives of a recursive schema each walk the whole value below
// them, so the work can double with every level of a value the model wrote.
type schemaWork struct {
	steps    int
	exceeded bool
}

func (s *valueSchema) match(value any, path string, depth int, work *schemaWork) error {
	work.steps++
	if work.exceeded || depth > maxSchemaDepth || work.steps > maxSchemaSteps {
		work.exceeded = true
		return errors.New("check abandoned")
	}
	if s.reject {
		return fmt.Errorf("%s is not allowed", path)
	}
	if s.ref != nil {
		if err := s.ref.match(value, path, depth+1, work); err != nil {
			return err
		}
	}
	if len(s.types) > 0 && !slices.ContainsFunc(s.types, func(name string) bool { return hasJSONType(value, name) }) {
		return fmt.Errorf("%s must be of type %s", path, strings.Join(s.types, " or "))
	}
	if len(s.enum) > 0 && !slices.ContainsFunc(s.enum, func(allowed any) bool { return equalJSON(allowed, value) }) {
		return fmt.Errorf("%s must be one of the allowed values", path)
	}
	if err := s.checkCombinations(value, path, depth, work); err != nil {
		return err
	}
	switch typed := value.(type) {
	case map[string]any:
		return s.checkObject(typed, path, depth, work)
	case []any:
		return s.checkArray(typed, path, depth, work)
	case string:
		return s.checkString(typed, path)
	case json.Number:
		return s.checkNumber(typed, path)
	}
	return nil
}

func (s *valueSchema) checkCombinations(value any, path string, depth int, work *schemaWork) error {
	for _, member := range s.allOf {
		if err := member.match(value, path, depth+1, work); err != nil {
			return err
		}
	}
	matches := func(members []*valueSchema) int {
		count := 0
		for _, member := range members {
			if member.match(value, path, depth+1, work) == nil {
				count++
			}
		}
		return count
	}
	if len(s.anyOf) > 0 && matches(s.anyOf) == 0 {
		return fmt.Errorf("%s does not match any allowed form", path)
	}
	if len(s.oneOf) > 0 && matches(s.oneOf) != 1 {
		return fmt.Errorf("%s must match exactly one allowed form", path)
	}
	return nil
}

func (s *valueSchema) checkObject(object map[string]any, path string, depth int, work *schemaWork) error {
	for _, name := range s.required {
		if _, present := object[name]; !present {
			return fmt.Errorf("%s.%s is required", path, name)
		}
	}
	for name, child := range object {
		if property, declared := s.properties[name]; declared {
			if err := property.match(child, path+"."+name, depth+1, work); err != nil {
				return err
			}
			continue
		}
		// encoding/json matches struct fields without regard to case, so "Amount" next to a
		// declared "amount" would silently replace the value that was checked and approved.
		for declared := range s.properties {
			if strings.EqualFold(declared, name) {
				return fmt.Errorf("%s has a property that differs from %q only by case", path, declared)
			}
		}
		if s.additional == nil {
			continue
		}
		if s.additional.reject {
			return fmt.Errorf("%s has a property the schema does not allow", path)
		}
		if err := s.additional.match(child, path+".*", depth+1, work); err != nil {
			return err
		}
	}
	return nil
}

func (s *valueSchema) checkArray(array []any, path string, depth int, work *schemaWork) error {
	if s.minItems != nil && len(array) < *s.minItems {
		return fmt.Errorf("%s must have at least %d items", path, *s.minItems)
	}
	if s.maxItems != nil && len(array) > *s.maxItems {
		return fmt.Errorf("%s must have at most %d items", path, *s.maxItems)
	}
	if s.unique {
		seen := make(map[string]struct{}, len(array))
		for _, item := range array {
			encoded, err := json.Marshal(item)
			if err != nil {
				return fmt.Errorf("%s is not valid JSON", path)
			}
			if _, repeated := seen[string(encoded)]; repeated {
				return fmt.Errorf("%s must not repeat an item", path)
			}
			seen[string(encoded)] = struct{}{}
		}
	}
	if s.items == nil {
		return nil
	}
	for index, item := range array {
		if err := s.items.match(item, path+"["+strconv.Itoa(index)+"]", depth+1, work); err != nil {
			return err
		}
	}
	return nil
}

func (s *valueSchema) checkString(text, path string) error {
	length := utf8.RuneCountInString(text)
	if s.minLength != nil && length < *s.minLength {
		return fmt.Errorf("%s must have at least %d characters", path, *s.minLength)
	}
	if s.maxLength != nil && length > *s.maxLength {
		return fmt.Errorf("%s must have at most %d characters", path, *s.maxLength)
	}
	if s.pattern != nil && !s.pattern.MatchString(text) {
		return fmt.Errorf("%s does not match the required pattern", path)
	}
	return nil
}

func (s *valueSchema) checkNumber(number json.Number, path string) error {
	value, err := number.Float64()
	if err != nil {
		return fmt.Errorf("%s is out of range", path)
	}
	switch {
	case s.minimum != nil && value < *s.minimum,
		s.aboveMin != nil && value <= *s.aboveMin:
		return fmt.Errorf("%s is too small", path)
	case s.maximum != nil && value > *s.maximum,
		s.belowMax != nil && value >= *s.belowMax:
		return fmt.Errorf("%s is too large", path)
	case s.multipleOf != nil:
		// Decimal steps such as 0.01 have no exact binary form, so allow rounding error.
		steps := value / *s.multipleOf
		if math.Abs(steps-math.Round(steps)) > 1e-9*math.Max(1, math.Abs(steps)) {
			return fmt.Errorf("%s is not a multiple of the required step", path)
		}
	}
	return nil
}

func hasJSONType(value any, name string) bool {
	switch typed := value.(type) {
	case nil:
		return name == "null"
	case bool:
		return name == "boolean"
	case string:
		return name == "string"
	case []any:
		return name == "array"
	case map[string]any:
		return name == "object"
	case json.Number:
		if name == "number" {
			return true
		}
		if name != "integer" {
			return false
		}
		if _, err := strconv.ParseInt(typed.String(), 10, 64); err == nil {
			return true
		}
		// JSON Schema counts 1.0 as an integer.
		number, err := typed.Float64()
		return err == nil && math.Trunc(number) == number
	}
	return false
}

func equalJSON(left, right any) bool {
	switch typed := left.(type) {
	case json.Number:
		other, ok := right.(json.Number)
		if !ok {
			return false
		}
		if typed == other {
			return true
		}
		a, errA := typed.Float64()
		b, errB := other.Float64()
		// Integers this large lose precision as floats; only equal text counts for them.
		return errA == nil && errB == nil && a == b && math.Abs(a) < 1<<53
	case []any:
		other, ok := right.([]any)
		return ok && slices.EqualFunc(typed, other, equalJSON)
	case map[string]any:
		other, ok := right.(map[string]any)
		if !ok || len(typed) != len(other) {
			return false
		}
		for name, value := range typed {
			counterpart, present := other[name]
			if !present || !equalJSON(value, counterpart) {
				return false
			}
		}
		return true
	default:
		return left == right
	}
}

// decodeJSONValue decodes exactly one JSON value and keeps numbers as written.
func decodeJSONValue(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one JSON value")
	}
	return value, nil
}

func stringList(value any) ([]string, bool) {
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	names := make([]string, 0, len(items))
	for _, item := range items {
		name, isString := item.(string)
		if !isString {
			return nil, false
		}
		names = append(names, name)
	}
	return names, true
}

func numberValue(value any) (*float64, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return nil, false
	}
	parsed, err := number.Float64()
	return &parsed, err == nil
}

func countValue(value any) (*int, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return nil, false
	}
	parsed, err := strconv.Atoi(number.String())
	return &parsed, err == nil && parsed >= 0
}
