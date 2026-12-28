package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

var outputSchemaNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

var (
	// ErrInvalidOutputSchema reports an output schema that is not a usable JSON Schema object.
	ErrInvalidOutputSchema = errors.New("ai: output schema is invalid")
	// ErrOutputMismatch reports an answer that is not JSON, breaks the output schema, or does not
	// fit the Go type it is decoded into.
	ErrOutputMismatch = errors.New("ai: provider output does not match the schema")
)

// OutputSchema describes the JSON value the model must answer with. Each provider enforces it with
// its own structured output mechanism, and each supports only part of JSON Schema. A schema that
// works with both built-in providers sets "additionalProperties": false on every object and lists
// every property in "required", using a null type for optional values.
type OutputSchema struct {
	// Name labels the schema for the provider: 1 to 64 letters, digits, underscores, or dashes.
	Name        string
	Description string
	Schema      json.RawMessage
}

func (s *OutputSchema) validate() error {
	switch {
	case s == nil:
		return nil
	case !outputSchemaNamePattern.MatchString(s.Name):
		return fmt.Errorf("%w: name must match %s", ErrInvalidOutputSchema, outputSchemaNamePattern)
	case !utf8.ValidString(s.Description):
		return fmt.Errorf("%w: description is not valid UTF-8", ErrInvalidOutputSchema)
	case !isJSONObject(s.Schema):
		return fmt.Errorf("%w: schema must be a JSON Schema object", ErrInvalidOutputSchema)
	}
	return nil
}

// GenerateStructured asks for an answer matching req.OutputSchema and decodes it into T. It does
// not trust the provider's enforcement: the answer is checked against the schema here, and a field
// that T does not declare is an error rather than being dropped.
//
// It fails with [ErrRefused] when the model declined, [ErrOutputTruncated] when the answer was cut
// short, and [ErrOutputMismatch] when it is not the promised value. None of these errors contains
// generated text. The response is returned beside the last two, so a caller can account for its
// usage.
func GenerateStructured[T any](ctx context.Context, manager *Manager, req *TextRequest) (T, *TextResponse, error) {
	var zero T
	if req == nil {
		return zero, nil, ErrInputRequired
	}
	if req.OutputSchema == nil {
		return zero, nil, fmt.Errorf("%w: a schema is required", ErrInvalidOutputSchema)
	}
	if err := req.OutputSchema.validate(); err != nil {
		return zero, nil, err
	}
	schema, err := compileSchema(req.OutputSchema.Schema)
	if err != nil {
		return zero, nil, fmt.Errorf("%w: %w", ErrInvalidOutputSchema, err)
	}

	resp, err := manager.GenerateText(ctx, req)
	if err != nil {
		return zero, nil, err
	}
	switch resp.FinishReason {
	case FinishReasonCompleted, "":
	case FinishReasonRefusal, "content_filter":
		return zero, resp, ErrRefused
	default:
		return zero, resp, fmt.Errorf("%w: %s", ErrOutputTruncated, resp.FinishReason)
	}

	value, err := decodeJSONValue([]byte(strings.TrimSpace(resp.Text)))
	if err != nil {
		return zero, resp, fmt.Errorf("%w: answer is not one JSON value", ErrOutputMismatch)
	}
	if err = schema.check(value, "answer"); err != nil {
		return zero, resp, fmt.Errorf("%w: %w", ErrOutputMismatch, err)
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(resp.Text)))
	decoder.DisallowUnknownFields()
	var out T
	if err = decoder.Decode(&out); err != nil {
		// The decoder's own message can quote the answer.
		return zero, resp, fmt.Errorf("%w: answer does not fit %T", ErrOutputMismatch, zero)
	}
	return out, resp, nil
}
