package handler

import (
	"errors"
	"io"
)

// DefaultMaxJSONDepth bounds how deeply arrays and objects may nest in a request body. Request
// shapes in this API are a few levels deep; the limit only stops bodies built to make a decoder
// allocate one nested container per two bytes.
const DefaultMaxJSONDepth = 64

// ErrJSONTooDeep reports a request body whose arrays and objects nest beyond the allowed depth.
var ErrJSONTooDeep = errors.New("request body nests arrays or objects too deeply")

// jsonDepthReader passes a body through unchanged while counting open arrays and objects. It
// tracks only string and escape state, so it needs no buffering and no second pass; malformed
// JSON is left for the decoder to reject.
type jsonDepthReader struct {
	body     io.ReadCloser
	max      int
	depth    int
	inString bool
	escaped  bool
	failed   bool
}

// LimitJSONDepth wraps a request body so that reading past maxDepth nested arrays or objects
// fails with ErrJSONTooDeep. A non-positive maxDepth selects DefaultMaxJSONDepth.
func LimitJSONDepth(body io.ReadCloser, maxDepth int) io.ReadCloser {
	if maxDepth <= 0 {
		maxDepth = DefaultMaxJSONDepth
	}
	return &jsonDepthReader{body: body, max: maxDepth}
}

func (r *jsonDepthReader) Read(p []byte) (int, error) {
	if r.failed {
		return 0, ErrJSONTooDeep
	}
	n, err := r.body.Read(p)
	for _, b := range p[:n] {
		switch {
		case r.escaped:
			r.escaped = false
		case r.inString:
			switch b {
			case '\\':
				r.escaped = true
			case '"':
				r.inString = false
			}
		case b == '"':
			r.inString = true
		case b == '{' || b == '[':
			r.depth++
			if r.depth > r.max {
				r.failed = true
				return 0, ErrJSONTooDeep
			}
		case b == '}' || b == ']':
			if r.depth > 0 {
				r.depth--
			}
		}
	}
	return n, err
}

func (r *jsonDepthReader) Close() error {
	return r.body.Close()
}
