package handler

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func decodeLimited(body string, maxDepth int, oneByte bool) error {
	var reader io.Reader = strings.NewReader(body)
	if oneByte {
		reader = iotest.OneByteReader(reader)
	}
	var out any
	return json.NewDecoder(LimitJSONDepth(io.NopCloser(reader), maxDepth)).Decode(&out)
}

func TestLimitJSONDepth(t *testing.T) {
	t.Parallel()

	nested := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	cases := map[string]struct {
		body    string
		max     int
		tooDeep bool
	}{
		"at the limit":                      {nested(3), 3, false},
		"one past the limit":                {nested(4), 3, true},
		"objects count":                     {`{"a":{"b":{"c":{"d":1}}}}`, 3, true},
		"siblings do not accumulate":        {`[[1],[2],[3],[4],[5]]`, 2, false},
		"brackets inside strings":           {`{"a":"[[[[[[{{{{"}`, 1, false},
		"escaped quote keeps string open":   {`{"a":"\"[[[[[["}`, 1, false},
		"escaped backslash closes string":   {`{"a":"\\","b":[[1]]}`, 2, true},
		"default limit allows normal depth": {nested(DefaultMaxJSONDepth), 0, false},
		"default limit rejects beyond":      {nested(DefaultMaxJSONDepth + 1), 0, true},
	}
	for name, tc := range cases {
		for _, oneByte := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				err := decodeLimited(tc.body, tc.max, oneByte)
				if got := errors.Is(err, ErrJSONTooDeep); got != tc.tooDeep {
					t.Fatalf("oneByte=%v: err = %v, tooDeep = %v, want %v", oneByte, err, got, tc.tooDeep)
				}
				if !tc.tooDeep && err != nil {
					t.Fatalf("oneByte=%v: unexpected error %v", oneByte, err)
				}
			})
		}
	}
}

func TestLimitJSONDepthStaysFailed(t *testing.T) {
	t.Parallel()
	reader := LimitJSONDepth(io.NopCloser(strings.NewReader("[[[]]]")), 1)
	buf := make([]byte, 16)
	if _, err := reader.Read(buf); !errors.Is(err, ErrJSONTooDeep) {
		t.Fatalf("first read err = %v, want ErrJSONTooDeep", err)
	}
	if n, err := reader.Read(buf); n != 0 || !errors.Is(err, ErrJSONTooDeep) {
		t.Fatalf("second read = %d, %v; want 0, ErrJSONTooDeep", n, err)
	}
}
