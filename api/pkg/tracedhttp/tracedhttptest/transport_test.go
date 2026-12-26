package tracedhttptest_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/pkg/tracedhttp"
	"github.com/fastagi/fastbuild/api/pkg/tracedhttp/tracedhttptest"
)

type recordingTB struct {
	testing.TB
	failures []string
}

func (r *recordingTB) Helper() {}
func (r *recordingTB) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func do(t *testing.T, client *http.Client, method, target, body string) (int, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(context.Background(), method, target, strings.NewReader(body))
	require.NoError(t, err)
	response, err := client.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	content, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return response.StatusCode, string(content)
}

func TestTransportAnswersStubsByMethodAndURLPattern(t *testing.T) {
	transport := tracedhttptest.NewTransport(t)
	transport.On(http.MethodPost, "https://api.example.com/emails").RespondJSON(http.StatusAccepted, map[string]string{"id": "email_1"})
	transport.On(http.MethodGet, "https://api.example.com/users/*").Respond(http.StatusOK, "a user")
	transport.On("*", "/health").Respond(http.StatusNoContent, "")
	client := transport.Client()

	status, body := do(t, client, http.MethodPost, "https://api.example.com/emails?key=secret", `{"to":"ada@example.com"}`)
	assert.Equal(t, http.StatusAccepted, status)
	assert.JSONEq(t, `{"id":"email_1"}`, body)
	status, body = do(t, client, http.MethodGet, "https://api.example.com/users/42/profile", "")
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "a user", body)
	status, _ = do(t, client, http.MethodHead, "http://127.0.0.1:8080/health", "")
	assert.Equal(t, http.StatusNoContent, status)

	sent := transport.AssertRequested(http.MethodPost, "https://api.example.com/emails")
	require.Len(t, sent, 1)
	var payload struct {
		To string `json:"to"`
	}
	require.NoError(t, sent[0].JSON(&payload))
	assert.Equal(t, "ada@example.com", payload.To)
	assert.Equal(t, "secret", sent[0].URL.Query().Get("key"), "the query is recorded but not matched")
	transport.AssertRequestedTimes(http.MethodGet, "/users/*", 1)
	transport.AssertNotRequested(http.MethodDelete, "*")
	transport.AssertStubsCalled()
	assert.Len(t, transport.Requests(), 3)
}

func TestTransportFillsARealisticResponse(t *testing.T) {
	transport := tracedhttptest.NewTransport(t)
	transport.On("", "*").RespondWith(func(request tracedhttptest.Request) (*http.Response, error) {
		return &http.Response{Header: http.Header{"X-Echo": []string{request.Header.Get("X-Trace")}}}, nil
	})
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.example.com/", nil)
	require.NoError(t, err)
	request.Header.Set("X-Trace", "abc")

	response, err := transport.Client().Do(request)

	require.NoError(t, err)
	defer response.Body.Close()
	assert.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "200 OK", response.Status)
	assert.Equal(t, "abc", response.Header.Get("X-Echo"))
	assert.Same(t, request, response.Request)
}

func TestLimitedStubsFormASequence(t *testing.T) {
	transport := tracedhttptest.NewTransport(t)
	unavailable := transport.On(http.MethodPost, "/hooks").Respond(http.StatusServiceUnavailable, "busy").Times(2)
	transport.On(http.MethodPost, "/hooks").Respond(http.StatusOK, "ok")
	client := transport.Client()

	var statuses []int
	for range 4 {
		status, _ := do(t, client, http.MethodPost, "https://hooks.example.com/hooks", "{}")
		statuses = append(statuses, status)
	}

	assert.Equal(t, []int{503, 503, 200, 200}, statuses)
	assert.Equal(t, 2, unavailable.Calls())
	transport.AssertStubsCalled()
}

func TestStubCanFailTheRoundTrip(t *testing.T) {
	transport := tracedhttptest.NewTransport(t)
	refused := errors.New("connection refused")
	transport.On(http.MethodGet, "*").Fail(refused).Once()
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://down.example.com/", nil)
	require.NoError(t, err)

	response, err := transport.Client().Do(request)
	if response != nil {
		response.Body.Close()
	}

	assert.ErrorIs(t, err, refused)
	assert.Len(t, transport.Requests(), 1, "a failed round trip is still recorded")
}

func TestUnexpectedRequestFailsTheTestUnlessAFallbackIsSet(t *testing.T) {
	recorder := &recordingTB{TB: t}
	transport := tracedhttptest.NewTransport(recorder)
	transport.On(http.MethodGet, "/known").Respond(http.StatusOK, "")
	request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://api.example.com/unknown?token=secret", strings.NewReader("x"))
	require.NoError(t, err)

	response, err := transport.Client().Do(request)
	if response != nil {
		response.Body.Close()
	}

	assert.ErrorIs(t, err, tracedhttptest.ErrUnexpectedRequest)
	require.Len(t, recorder.failures, 1)
	assert.Contains(t, recorder.failures[0], "unexpected request POST https://api.example.com/unknown; stubs: GET /known")
	assert.NotContains(t, recorder.failures[0], "secret", "a failure never prints the query string")
	assert.Len(t, transport.Requests(), 1, "an unexpected request is still recorded")

	lenient := tracedhttptest.NewTransport(t).Fallback(http.StatusNotFound, "nothing here")
	status, body := do(t, lenient.Client(), http.MethodGet, "https://api.example.com/anything", "")
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "nothing here", body)
}

func TestTransportHonorsAnEndedContextAndWorksUnderTracing(t *testing.T) {
	transport := tracedhttptest.NewTransport(t)
	transport.On(http.MethodGet, "*").Respond(http.StatusOK, "traced")
	client := &http.Client{Transport: tracedhttp.NewTransport(transport, "test")}

	status, body := do(t, client, http.MethodGet, "https://api.example.com/", "")
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "traced", body)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/", nil)
	require.NoError(t, err)
	response, err := client.Do(request)
	if response != nil {
		response.Body.Close()
	}
	assert.ErrorIs(t, err, context.Canceled)
}

func TestAssertionsReportFailures(t *testing.T) {
	recorder := &recordingTB{TB: t}
	transport := tracedhttptest.NewTransport(recorder)
	transport.On(http.MethodGet, "/used").Respond(http.StatusOK, "")
	transport.On(http.MethodGet, "/never").Respond(http.StatusOK, "")
	transport.On(http.MethodGet, "/twice").Times(2)
	do(t, transport.Client(), http.MethodGet, "https://api.example.com/used", "")
	do(t, transport.Client(), http.MethodGet, "https://api.example.com/twice", "")

	transport.AssertRequested(http.MethodPost, "/used")
	transport.AssertRequestedTimes(http.MethodGet, "/used", 2)
	transport.AssertNotRequested(http.MethodGet, "/used")
	transport.AssertNoRequests()
	transport.AssertStubsCalled()

	require.Len(t, recorder.failures, 5)
	assert.Contains(t, recorder.failures[0], "expected a request POST /used; received: GET https://api.example.com/used")
	assert.Contains(t, recorder.failures[4], "GET /never (0 call(s)), GET /twice (1 call(s))")

	untouched := tracedhttptest.NewTransport(t)
	untouched.AssertNoRequests()
	untouched.AssertStubsCalled()
}

func TestTransportIsSafeForConcurrentUse(t *testing.T) {
	transport := tracedhttptest.NewTransport(t)
	limited := transport.On(http.MethodGet, "/limited").Respond(http.StatusOK, "limited").Times(10)
	transport.On(http.MethodGet, "*").Respond(http.StatusOK, "rest")
	client := transport.Client()
	var wg sync.WaitGroup
	for range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			do(t, client, http.MethodGet, "https://api.example.com/limited", "")
			_ = transport.Requests()
		}()
	}
	wg.Wait()

	assert.Equal(t, 10, limited.Calls())
	transport.AssertRequestedTimes(http.MethodGet, "/limited", 40)
}
