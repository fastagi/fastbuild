package mail

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func resendTransportFor(server *httptest.Server, timeout time.Duration) Transport {
	return NewResendTransport(ResendConfig{
		From:     "Acme <noreply@example.com>",
		APIKey:   "resend-test-key",
		Endpoint: server.URL + "/emails",
		Timeout:  timeout,
		Client:   server.Client(),
	})
}

func validMessage() Message {
	return Message{To: []string{"alice@example.com"}, Subject: "Subject", HTML: "<p>Hello</p>", Text: "Hello"}
}

func acceptingResendServer(t *testing.T, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls != nil {
			calls.Add(1)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"email_123"}`)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestResendTransportUsesDocumentedProviderContract(t *testing.T) {
	type capturedRequest struct {
		authorization  string
		contentType    string
		idempotencyKey string
		method         string
		path           string
		payload        resendSendRequest
	}
	captured := make(chan capturedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload resendSendRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		captured <- capturedRequest{
			authorization:  r.Header.Get("Authorization"),
			contentType:    r.Header.Get("Content-Type"),
			idempotencyKey: r.Header.Get("Idempotency-Key"),
			method:         r.Method,
			path:           r.URL.Path,
			payload:        payload,
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"email_123"}`)
	}))
	t.Cleanup(server.Close)

	message := validMessage()
	message.ReplyTo = "support@example.com"
	message.IdempotencyKey = "notification-email-42"
	if err := resendTransportFor(server, time.Second).Send(context.Background(), message); err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	request := <-captured
	if request.authorization != "Bearer resend-test-key" || request.contentType != "application/json" {
		t.Fatalf("headers = %q, %q", request.authorization, request.contentType)
	}
	if request.method != http.MethodPost || request.path != "/emails" {
		t.Fatalf("request target = %s %s, want POST /emails", request.method, request.path)
	}
	if request.idempotencyKey != "notification-email-42" {
		t.Fatalf("Idempotency-Key = %q", request.idempotencyKey)
	}
	payload := request.payload
	if payload.From != "Acme <noreply@example.com>" || len(payload.To) != 1 || payload.To[0] != "alice@example.com" {
		t.Fatalf("envelope = %q -> %v", payload.From, payload.To)
	}
	if payload.Subject != "Subject" || payload.HTML != "<p>Hello</p>" || payload.Text != "Hello" {
		t.Fatalf("message = %+v", payload)
	}
	if payload.ReplyTo != "support@example.com" {
		t.Fatalf("ReplyTo = %q", payload.ReplyTo)
	}
}

func TestResendTransportRejectsInvalidMessageBeforeNetwork(t *testing.T) {
	var calls atomic.Int32
	transport := resendTransportFor(acceptingResendServer(t, &calls), time.Second)

	recipients := make([]string, MaxRecipients+1)
	for index := range recipients {
		recipients[index] = "alice@example.com"
	}
	tests := map[string]Message{
		"no recipients":        {Subject: "Subject", HTML: "<p>Hello</p>"},
		"too many recipients":  {To: recipients, Subject: "Subject", HTML: "<p>Hello</p>"},
		"invalid recipient":    {To: []string{"not-an-email"}, Subject: "Subject", HTML: "<p>Hello</p>"},
		"empty subject":        {To: []string{"alice@example.com"}, HTML: "<p>Hello</p>"},
		"no body":              {To: []string{"alice@example.com"}, Subject: "Subject"},
		"subject line break":   {To: []string{"alice@example.com"}, Subject: "Hi\r\nBcc: eve@example.com", Text: "x"},
		"recipient line break": {To: []string{"alice@example.com\r\nBcc: eve@example.com"}, Subject: "Hi", Text: "x"},
		"invalid reply-to":     {To: []string{"alice@example.com"}, ReplyTo: "nope", Subject: "Hi", Text: "x"},
		"unsafe key":           {To: []string{"alice@example.com"}, Subject: "Hi", Text: "x", IdempotencyKey: "bad\nkey"},
		"oversized key": {
			To: []string{"alice@example.com"}, Subject: "Hi", Text: "x",
			IdempotencyKey: strings.Repeat("k", MaxIdempotencyKeyLength+1),
		},
	}
	for name, message := range tests {
		t.Run(name, func(t *testing.T) {
			if err := transport.Send(context.Background(), message); !errors.Is(err, ErrInvalidMessage) {
				t.Fatalf("Send() error = %v, want ErrInvalidMessage", err)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("provider calls = %d, want 0", calls.Load())
	}
}

func TestResendTransportRequiresConfiguration(t *testing.T) {
	err := NewResendTransport(ResendConfig{}).Send(context.Background(), validMessage())
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Send() error = %v, want ErrNotConfigured", err)
	}
}

func TestResendTransportHonorsCallerCancellation(t *testing.T) {
	var calls atomic.Int32
	transport := resendTransportFor(acceptingResendServer(t, &calls), time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := transport.Send(ctx, validMessage()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Send() error = %v, want context.Canceled", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("provider calls = %d, want 0 for pre-canceled context", calls.Load())
	}
}

func TestResendTransportEnforcesRequestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"email_123"}`)
	}))
	t.Cleanup(server.Close)

	startedAt := time.Now()
	err := resendTransportFor(server, 20*time.Millisecond).Send(context.Background(), validMessage())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Send() error = %v, want context deadline", err)
	}
	if elapsed := time.Since(startedAt); elapsed > 500*time.Millisecond {
		t.Fatalf("Send() elapsed = %s, want bounded cancellation", elapsed)
	}
	if !IsTemporary(err) {
		t.Fatal("a timeout must be retryable")
	}
}

func TestResendTransportReportsStatusWithoutProviderBody(t *testing.T) {
	tests := map[int]bool{
		http.StatusInternalServerError: true,
		http.StatusTooManyRequests:     true,
		http.StatusUnprocessableEntity: false,
		http.StatusForbidden:           false,
	}
	for status, temporary := range tests {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "alice@example.com provider-secret")
		}))
		err := resendTransportFor(server, time.Second).Send(context.Background(), validMessage())
		server.Close()

		var providerErr *ProviderError
		if !errors.As(err, &providerErr) || providerErr.StatusCode != status {
			t.Fatalf("Send() error = %v, want ProviderError(%d)", err, status)
		}
		if IsTemporary(err) != temporary {
			t.Fatalf("IsTemporary(%d) = %t, want %t", status, IsTemporary(err), temporary)
		}
		if strings.Contains(err.Error(), "alice@example.com") || strings.Contains(err.Error(), "provider-secret") {
			t.Fatalf("Send() leaked provider response: %v", err)
		}
	}
}

func TestResendTransportBoundsProviderResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, strings.Repeat("x", maxProviderResponseBytes+1))
	}))
	t.Cleanup(server.Close)

	err := resendTransportFor(server, time.Second).Send(context.Background(), validMessage())
	if !errors.Is(err, ErrProviderResponseTooLarge) {
		t.Fatalf("Send() error = %v, want ErrProviderResponseTooLarge", err)
	}
}

func TestResendTransportRejectsSuccessWithoutMessageID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(server.Close)

	err := resendTransportFor(server, time.Second).Send(context.Background(), validMessage())
	if !errors.Is(err, ErrInvalidProviderResponse) {
		t.Fatalf("Send() error = %v, want ErrInvalidProviderResponse", err)
	}
}

func TestIsTemporaryClassifiesConfigurationAndMessageErrors(t *testing.T) {
	if IsTemporary(nil) || IsTemporary(ErrNotConfigured) || IsTemporary(ErrInvalidMessage) {
		t.Fatal("nil, configuration, and message errors are not retryable")
	}
	if !IsTemporary(errors.New("connection reset")) || !IsTemporary(ErrInvalidProviderResponse) {
		t.Fatal("unknown and provider-response errors are retryable")
	}
}
