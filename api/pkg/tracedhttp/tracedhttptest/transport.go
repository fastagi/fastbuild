// Package tracedhttptest provides an http.RoundTripper for tests of code that makes outbound HTTP
// calls. A test stubs responses by method and URL pattern, hands the transport or its client to
// the code under test, and then reads the requests that were made. No request leaves the process.
//
// This package is test support: production code must not import it.
package tracedhttptest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// ErrUnexpectedRequest is returned, and reported as a test failure, for a request that no stub
// matches while the transport has no fallback.
var ErrUnexpectedRequest = errors.New("tracedhttptest: unexpected request")

// Request is one outbound request the transport received.
type Request struct {
	Method string
	URL    *url.URL
	Header http.Header
	// Body is the complete request body.
	Body []byte
}

// JSON decodes the request body into target.
func (r Request) JSON(target any) error {
	return json.Unmarshal(r.Body, target)
}

// Responder builds the response to one request. The request body has been read into request.Body.
type Responder func(request Request) (*http.Response, error)

// Transport is a stubbed http.RoundTripper. By default a request that matches no stub fails the
// test; Fallback turns that off. It is safe for concurrent use.
type Transport struct {
	tb testing.TB

	mu       sync.Mutex
	stubs    []*Stub
	fallback Responder
	requests []Request
}

var _ http.RoundTripper = (*Transport)(nil)

// NewTransport returns a transport with no stubs. Every request is unexpected until one is added.
func NewTransport(tb testing.TB) *Transport {
	return &Transport{tb: tb}
}

// Client returns an http.Client that sends through the transport.
func (t *Transport) Client() *http.Client {
	return &http.Client{Transport: t}
}

// On adds a stub for requests with the given method and URL pattern, and returns it so the test
// can set its response. An empty method or "*" matches every method.
//
// A pattern that starts with "/" is compared with the request path on any host; any other
// pattern is compared with scheme://host/path. The query string is never part of the match.
// In both forms "*" matches any run of characters, so "https://api.example.com/v1/*" covers a
// whole API and "/emails" covers one path.
//
// Stubs are tried in the order they were added, and one limited with Once or Times steps aside
// when it is used up, so a sequence of answers is a sequence of stubs. A stub without a response
// answers 200 with an empty body.
func (t *Transport) On(method, pattern string) *Stub {
	stub := &Stub{transport: t, method: strings.ToUpper(strings.TrimSpace(method)), pattern: pattern, limit: -1}
	stub.respond = Respond(http.StatusOK, "")
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stubs = append(t.stubs, stub)
	return stub
}

// Fallback answers every request that matches no stub with the given status and body instead of
// failing the test.
func (t *Transport) Fallback(status int, body string) *Transport {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fallback = Respond(status, body)
	return t
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(request *http.Request) (*http.Response, error) {
	recorded, err := record(request)
	if err != nil {
		return nil, err
	}
	if err = request.Context().Err(); err != nil {
		return nil, err
	}

	t.mu.Lock()
	t.requests = append(t.requests, recorded)
	responder := t.fallback
	for _, stub := range t.stubs {
		if stub.matches(recorded) && (stub.limit < 0 || stub.calls < stub.limit) {
			stub.calls++
			responder = stub.respond
			break
		}
	}
	t.mu.Unlock()

	if responder == nil {
		t.tb.Helper()
		t.tb.Errorf("tracedhttptest: unexpected request %s %s; %s", recorded.Method, display(recorded.URL), t.describeStubs())
		return nil, fmt.Errorf("%w: %s %s", ErrUnexpectedRequest, recorded.Method, display(recorded.URL))
	}
	response, err := responder(recorded)
	if err != nil || response == nil {
		if err == nil {
			err = errors.New("tracedhttptest: responder returned no response")
		}
		return nil, err
	}
	finish(response, request)
	return response, nil
}

// record copies what the transport keeps of a request and consumes its body, which a
// RoundTripper must close.
func record(request *http.Request) (Request, error) {
	recorded := Request{Method: request.Method, Header: request.Header.Clone()}
	if recorded.Method == "" {
		recorded.Method = http.MethodGet
	}
	if request.URL != nil {
		copied := *request.URL
		recorded.URL = &copied
	} else {
		recorded.URL = &url.URL{}
	}
	if request.Body != nil {
		body, err := io.ReadAll(request.Body)
		closeErr := request.Body.Close()
		if err != nil {
			return Request{}, fmt.Errorf("tracedhttptest: read request body: %w", err)
		}
		if closeErr != nil {
			return Request{}, fmt.Errorf("tracedhttptest: close request body: %w", closeErr)
		}
		recorded.Body = body
	}
	return recorded, nil
}

// finish fills the fields net/http sets on a real response, so a hand-built one behaves.
func finish(response *http.Response, request *http.Request) {
	if response.StatusCode == 0 {
		response.StatusCode = http.StatusOK
	}
	if response.Status == "" {
		response.Status = fmt.Sprintf("%d %s", response.StatusCode, http.StatusText(response.StatusCode))
	}
	if response.Header == nil {
		response.Header = make(http.Header)
	}
	if response.Body == nil {
		response.Body = http.NoBody
	}
	if response.Proto == "" {
		response.Proto, response.ProtoMajor, response.ProtoMinor = "HTTP/1.1", 1, 1
	}
	response.Request = request
}

// Requests returns every request received so far, in order, including unexpected ones.
func (t *Transport) Requests() []Request {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Request(nil), t.requests...)
}

// RequestsTo returns the received requests that match a method and URL pattern, as On does.
func (t *Transport) RequestsTo(method, pattern string) []Request {
	probe := &Stub{method: strings.ToUpper(strings.TrimSpace(method)), pattern: pattern}
	var matching []Request
	for _, request := range t.Requests() {
		if probe.matches(request) {
			matching = append(matching, request)
		}
	}
	return matching
}

// AssertRequested fails the test unless a request matching method and pattern was made. It
// returns the matching requests so the test can inspect headers and bodies.
func (t *Transport) AssertRequested(method, pattern string) []Request {
	t.tb.Helper()
	matching := t.RequestsTo(method, pattern)
	if len(matching) == 0 {
		t.tb.Errorf("tracedhttptest: expected a request %s %s; %s", method, pattern, t.describeRequests())
	}
	return matching
}

// AssertRequestedTimes fails the test unless exactly times requests matched method and pattern.
func (t *Transport) AssertRequestedTimes(method, pattern string, times int) []Request {
	t.tb.Helper()
	matching := t.RequestsTo(method, pattern)
	if len(matching) != times {
		t.tb.Errorf("tracedhttptest: expected %d request(s) %s %s, received %d; %s", times, method, pattern, len(matching), t.describeRequests())
	}
	return matching
}

// AssertNotRequested fails the test if a request matching method and pattern was made.
func (t *Transport) AssertNotRequested(method, pattern string) {
	t.tb.Helper()
	if matching := t.RequestsTo(method, pattern); len(matching) > 0 {
		t.tb.Errorf("tracedhttptest: expected no request %s %s, received %d", method, pattern, len(matching))
	}
}

// AssertNoRequests fails the test if any request was made.
func (t *Transport) AssertNoRequests() {
	t.tb.Helper()
	if requests := t.Requests(); len(requests) > 0 {
		t.tb.Errorf("tracedhttptest: expected no requests; %s", t.describeRequests())
	}
}

// AssertStubsCalled fails the test if a stub was never used, or a stub limited with Once or Times
// was used fewer times than its limit.
func (t *Transport) AssertStubsCalled() {
	t.tb.Helper()
	t.mu.Lock()
	var unused []string
	for _, stub := range t.stubs {
		if stub.calls == 0 || (stub.limit > 0 && stub.calls < stub.limit) {
			unused = append(unused, fmt.Sprintf("%s (%d call(s))", stub.name(), stub.calls))
		}
	}
	t.mu.Unlock()
	if len(unused) > 0 {
		t.tb.Errorf("tracedhttptest: stubs not fully used: %s", strings.Join(unused, ", "))
	}
}

func (t *Transport) describeStubs() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.stubs) == 0 {
		return "no stubs are registered"
	}
	names := make([]string, 0, len(t.stubs))
	for _, stub := range t.stubs {
		names = append(names, stub.name())
	}
	return "stubs: " + strings.Join(names, ", ")
}

func (t *Transport) describeRequests() string {
	requests := t.Requests()
	if len(requests) == 0 {
		return "no requests were received"
	}
	lines := make([]string, 0, len(requests))
	for _, request := range requests {
		lines = append(lines, request.Method+" "+display(request.URL))
	}
	return "received: " + strings.Join(lines, ", ")
}

// display prints a URL without its query, which can carry credentials.
func display(target *url.URL) string {
	return target.Scheme + "://" + target.Host + target.Path
}

// Stub is one canned answer. Its methods return the stub so a test can chain them.
type Stub struct {
	transport *Transport
	method    string
	pattern   string

	// Guarded by transport.mu.
	respond Responder
	limit   int
	calls   int
}

// Respond answers with a status and a body.
func (s *Stub) Respond(status int, body string) *Stub {
	return s.RespondWith(Respond(status, body))
}

// RespondJSON answers with a status and value encoded as JSON.
func (s *Stub) RespondJSON(status int, value any) *Stub {
	encoded, err := json.Marshal(value)
	if err != nil {
		s.transport.tb.Fatalf("tracedhttptest: encode JSON response for %s: %v", s.name(), err)
	}
	return s.RespondWith(func(Request) (*http.Response, error) {
		response := newResponse(status, encoded)
		response.Header.Set("Content-Type", "application/json")
		return response, nil
	})
}

// RespondWith answers with whatever the responder builds from the request.
func (s *Stub) RespondWith(responder Responder) *Stub {
	s.transport.mu.Lock()
	defer s.transport.mu.Unlock()
	s.respond = responder
	return s
}

// Fail makes the round trip fail with err, as a refused connection or a timeout does.
func (s *Stub) Fail(err error) *Stub {
	return s.RespondWith(func(Request) (*http.Response, error) { return nil, err })
}

// Once limits the stub to one request; later matching requests go to the next stub.
func (s *Stub) Once() *Stub { return s.Times(1) }

// Times limits the stub to a number of requests; later matching requests go to the next stub.
func (s *Stub) Times(times int) *Stub {
	s.transport.mu.Lock()
	defer s.transport.mu.Unlock()
	s.limit = max(times, 0)
	return s
}

// Calls returns how many requests the stub answered.
func (s *Stub) Calls() int {
	s.transport.mu.Lock()
	defer s.transport.mu.Unlock()
	return s.calls
}

func (s *Stub) name() string {
	method := s.method
	if method == "" {
		method = "*"
	}
	return method + " " + s.pattern
}

func (s *Stub) matches(request Request) bool {
	if s.method != "" && s.method != "*" && s.method != request.Method {
		return false
	}
	if strings.HasPrefix(s.pattern, "/") {
		return wildcardMatch(s.pattern, request.URL.Path)
	}
	return wildcardMatch(s.pattern, display(request.URL))
}

// Respond returns a responder that answers with a status and a body.
func Respond(status int, body string) Responder {
	return func(Request) (*http.Response, error) {
		return newResponse(status, []byte(body)), nil
	}
}

func newResponse(status int, body []byte) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Header:        make(http.Header),
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
	}
}

// wildcardMatch reports whether value matches pattern, where "*" matches any run of characters.
func wildcardMatch(pattern, value string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == value
	}
	if !strings.HasPrefix(value, parts[0]) {
		return false
	}
	value = value[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, part := range parts[1 : len(parts)-1] {
		index := strings.Index(value, part)
		if index < 0 {
			return false
		}
		value = value[index+len(part):]
	}
	return strings.HasSuffix(value, last)
}
