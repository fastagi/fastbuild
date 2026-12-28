package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	// DefaultResendEndpoint is the Resend send-email API.
	DefaultResendEndpoint = "https://api.resend.com/emails"
	// DefaultTimeout bounds one delivery attempt when a transport is given no timeout.
	DefaultTimeout = 10 * time.Second

	maxProviderResponseBytes = 64 * 1024
)

// HTTPDoer is the part of http.Client the Resend transport uses.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// ResendConfig configures the Resend transport.
type ResendConfig struct {
	// From is the sender mailbox, such as "Acme <noreply@example.com>".
	From   string
	APIKey string
	// Endpoint overrides DefaultResendEndpoint; tests point it at a local server.
	Endpoint string
	// Timeout bounds one request. Zero means DefaultTimeout.
	Timeout time.Duration
	// Client overrides the HTTP client. Nil builds one with Timeout.
	Client HTTPDoer
}

type resendTransport struct {
	from     string
	apiKey   string
	endpoint string
	timeout  time.Duration
	client   HTTPDoer
}

type resendSendRequest struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	ReplyTo string   `json:"reply_to,omitempty"`
	Subject string   `json:"subject"`
	HTML    string   `json:"html,omitempty"`
	Text    string   `json:"text,omitempty"`
}

type resendSendResponse struct {
	ID string `json:"id"`
}

// NewResendTransport returns a transport that sends through the Resend HTTP API with one reused
// client.
func NewResendTransport(cfg ResendConfig) Transport {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = DefaultResendEndpoint
	}
	return &resendTransport{
		from:     strings.TrimSpace(cfg.From),
		apiKey:   strings.TrimSpace(cfg.APIKey),
		endpoint: endpoint,
		timeout:  timeout,
		client:   client,
	}
}

func (t *resendTransport) Name() string { return "resend" }

// Send makes one bounded, context-aware provider request.
func (t *resendTransport) Send(ctx context.Context, message Message) error {
	if t.from == "" || t.apiKey == "" {
		return ErrNotConfigured
	}
	if ctx == nil {
		return fmt.Errorf("%w: context is required", ErrInvalidMessage)
	}
	if err := message.Validate(); err != nil {
		return err
	}

	payload, err := json.Marshal(resendSendRequest{
		From:    t.from,
		To:      message.To,
		ReplyTo: message.ReplyTo,
		Subject: message.Subject,
		HTML:    message.HTML,
		Text:    message.Text,
	})
	if err != nil {
		return fmt.Errorf("encode mail request: %w", err)
	}

	requestContext, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestContext, http.MethodPost, t.endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build mail request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+t.apiKey)
	if message.IdempotencyKey != "" {
		request.Header.Set("Idempotency-Key", message.IdempotencyKey)
	}

	response, err := t.client.Do(request)
	if err != nil {
		return fmt.Errorf("send mail request: %w", err)
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, maxProviderResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read mail provider response: %w", err)
	}
	if len(body) > maxProviderResponseBytes {
		return ErrProviderResponseTooLarge
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return &ProviderError{StatusCode: response.StatusCode, Temporary: temporaryHTTPStatus(response.StatusCode)}
	}

	var providerResponse resendSendResponse
	if err := json.Unmarshal(body, &providerResponse); err != nil || strings.TrimSpace(providerResponse.ID) == "" {
		return ErrInvalidProviderResponse
	}
	return nil
}

func temporaryHTTPStatus(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusConflict, http.StatusTooEarly, http.StatusTooManyRequests:
		return true
	}
	return status >= http.StatusInternalServerError
}
