package ai

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fastagi/fastbuild/api/pkg/tracedhttp"
)

const (
	maxProviderResponseHeaderBytes = 64 * 1024
	maxProviderErrorDrainBytes     = 64 * 1024
)

var errProviderRedirectBlocked = fmt.Errorf("%w: redirect blocked", ErrProviderRequestFailed)

// providerClient is the bounded HTTP path every built-in provider uses: one traced client, one
// timeout for a whole call or stream, capped reads, and errors that never carry a provider body.
type providerClient struct {
	name    string
	timeout time.Duration
	limits  RequestLimits
	client  *http.Client
	// authorize adds the provider's credential and protocol headers.
	authorize func(header http.Header)
}

func newProviderClient(name string, timeout time.Duration, limits RequestLimits, authorize func(http.Header)) providerClient {
	timeout = normalizeRequestTimeout(timeout)
	return providerClient{
		name:      name,
		timeout:   timeout,
		limits:    normalizeRequestLimits(limits),
		client:    newProviderHTTPClient(name, timeout),
		authorize: authorize,
	}
}

func providerEndpoint(baseURL, path string) string {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || !parsed.IsAbs() || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return ""
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return ""
	}
	return strings.TrimRight(parsed.String(), "/") + path
}

func newProviderHTTPClient(name string, timeout time.Duration) *http.Client {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   min(timeout, 10*time.Second),
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           100,
		MaxIdleConnsPerHost:    10,
		IdleConnTimeout:        90 * time.Second,
		TLSHandshakeTimeout:    min(timeout, 10*time.Second),
		ResponseHeaderTimeout:  timeout,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: maxProviderResponseHeaderBytes,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
	return &http.Client{
		Transport: tracedhttp.NewTransport(transport, name),
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errProviderRedirectBlocked
		},
	}
}

func (c *providerClient) newRequest(ctx context.Context, endpoint, accept string, payload []byte) (*http.Request, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("%w: build request: %v", ErrProviderRequestFailed, err)
	}
	c.authorize(httpReq.Header)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", accept)
	return httpReq, nil
}

// postJSON sends one bounded JSON request and returns the bounded response body.
func (c *providerClient) postJSON(ctx context.Context, endpoint string, payload []byte) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	httpReq, err := c.newRequest(reqCtx, endpoint, "application/json", payload)
	if err != nil {
		return nil, err
	}
	httpResp, err := c.client.Do(httpReq)
	if err != nil {
		if reqCtx.Err() != nil {
			return nil, providerRequestError(reqCtx.Err())
		}
		return nil, connectionError(err)
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode < http.StatusOK || httpResp.StatusCode >= http.StatusMultipleChoices {
		drainProviderErrorBody(httpResp.Body)
		return nil, newProviderStatusError(c.name, httpResp.StatusCode, httpResp.Header)
	}
	body, err := readProviderBody(httpResp.Body, c.limits.MaxResponseBytes)
	if err != nil && reqCtx.Err() != nil {
		return nil, providerRequestError(reqCtx.Err())
	}
	return body, err
}

// streamDecoder turns the data of one server-sent event into a chunk. It returns false for an
// event that produces none. A chunk that is not a delta ends the stream.
type streamDecoder func(data []byte) (StreamChunk, bool)

// openStream sends one bounded streaming request. The returned channel is closed when the stream
// ends or fails; the timeout covers the whole stream.
func (c *providerClient) openStream(ctx context.Context, endpoint string, payload []byte, decode streamDecoder) (<-chan StreamChunk, error) {
	streamCtx, cancel := context.WithTimeout(ctx, c.timeout)
	httpReq, err := c.newRequest(streamCtx, endpoint, "text/event-stream", payload)
	if err != nil {
		cancel()
		return nil, err
	}

	// bodyclose cannot track this ownership transfer: successful response
	// bodies are closed by the stream goroutine; early-return paths close here.
	httpResp, err := c.client.Do(httpReq) //nolint:bodyclose // closed in goroutine or in error paths above
	if err != nil {
		ctxErr := streamCtx.Err()
		cancel()
		if ctxErr != nil {
			return nil, providerRequestError(ctxErr)
		}
		return nil, connectionError(err)
	}

	if httpResp.StatusCode < http.StatusOK || httpResp.StatusCode >= http.StatusMultipleChoices {
		defer cancel()
		defer httpResp.Body.Close()
		drainProviderErrorBody(httpResp.Body)
		return nil, newProviderStatusError(c.name, httpResp.StatusCode, httpResp.Header)
	}

	out := make(chan StreamChunk, 16)
	go func() {
		defer httpResp.Body.Close()
		defer cancel()
		defer close(out)
		c.readStream(streamCtx, httpResp.Body, out, decode)
	}()

	return out, nil
}

// readStream forwards provider events until the stream reaches a terminal chunk or its context
// ends. It never blocks on a consumer that stopped reading once the context is done.
func (c *providerClient) readStream(ctx context.Context, body io.Reader, out chan<- StreamChunk, decode streamDecoder) {
	scanner := bufio.NewScanner(body)
	initialBuffer := min(64*1024, c.limits.MaxStreamEventBytes)
	scanner.Buffer(make([]byte, 0, initialBuffer), c.limits.MaxStreamEventBytes)

	for scanner.Scan() {
		data, isData := bytes.CutPrefix(scanner.Bytes(), []byte("data:"))
		data = bytes.TrimSpace(data)
		if !isData || len(data) == 0 {
			continue
		}
		chunk, emit := decode(data)
		if !emit {
			continue
		}
		if !sendOrAbort(ctx, out, chunk) {
			sendTerminal(out, providerRequestError(ctx.Err()))
			return
		}
		if chunk.Kind != StreamEventDelta {
			return
		}
	}

	if ctx.Err() != nil {
		sendTerminal(out, providerRequestError(ctx.Err()))
		return
	}
	// http.Client.Timeout can end the body read just before the context reports its deadline.
	if isTimeout(scanner.Err()) {
		sendTerminal(out, providerRequestError(context.DeadlineExceeded))
		return
	}
	// A read error, an oversized event, and a body that ends before a terminal event all leave
	// the response unfinished. Only the first is a broken connection.
	if err := scanner.Err(); err != nil && !errors.Is(err, bufio.ErrTooLong) {
		sendOrAbort(ctx, out, streamFailure(fmt.Errorf("%w: %w", ErrInvalidProviderResponse, connectionError(err))))
		return
	}
	sendOrAbort(ctx, out, streamFailure(ErrInvalidProviderResponse))
}

func streamFailure(err error) StreamChunk {
	return StreamChunk{Kind: StreamEventError, Err: err}
}

func readProviderBody(body io.Reader, maxBytes int64) ([]byte, error) {
	responseBody, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return nil, connectionError(fmt.Errorf("read response: %w", err))
	}
	if int64(len(responseBody)) > maxBytes {
		return nil, ErrProviderResponseTooLarge
	}
	return responseBody, nil
}

func drainProviderErrorBody(body io.Reader) {
	_, err := io.Copy(io.Discard, io.LimitReader(body, maxProviderErrorDrainBytes))
	if err != nil {
		return
	}
}

func providerRequestError(cause error) error {
	if cause == nil {
		return ErrProviderRequestFailed
	}
	return fmt.Errorf("%w: %w", ErrProviderRequestFailed, cause)
}

func newProviderStatusError(provider string, statusCode int, header http.Header) *ProviderError {
	return &ProviderError{
		Provider:   provider,
		StatusCode: statusCode,
		Retryable:  statusCode == http.StatusRequestTimeout || statusCode == http.StatusTooEarly || statusCode == http.StatusTooManyRequests || statusCode >= http.StatusInternalServerError,
		RetryAfter: retryAfter(header, time.Now()),
	}
}

// retryAfter reads the wait a provider asked for: OpenAI's Retry-After-Ms, or Retry-After in
// seconds or as an HTTP date. It returns zero for a missing, malformed, or past value.
func retryAfter(header http.Header, now time.Time) time.Duration {
	if ms, err := strconv.ParseInt(strings.TrimSpace(header.Get("Retry-After-Ms")), 10, 32); err == nil && ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	value := strings.TrimSpace(header.Get("Retry-After"))
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil {
		return max(0, time.Duration(seconds)*time.Second)
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(0, at.Sub(now))
	}
	return 0
}

func sendOrAbort(ctx context.Context, out chan<- StreamChunk, chunk StreamChunk) bool {
	select {
	case out <- chunk:
		return true
	case <-ctx.Done():
		return false
	}
}

func sendTerminal(out chan<- StreamChunk, err error) {
	if err == nil {
		return
	}
	select {
	case out <- StreamChunk{Kind: StreamEventError, Err: err}:
	default:
	}
}
