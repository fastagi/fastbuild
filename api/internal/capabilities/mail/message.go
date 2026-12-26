// Package mail is the provider-neutral outbound mail capability: a message with HTML and
// plain-text parts, embedded localized templates under one shared layout, and the Resend, SMTP,
// and log transports. It owns no routes, queue, or persistence; the composition root selects a
// transport and decides how delivery is made durable.
package mail

import (
	"context"
	"errors"
	"fmt"
	netmail "net/mail"
	"strings"
)

const (
	// MaxRecipients bounds the recipients of one message.
	MaxRecipients = 50
	// MaxIdempotencyKeyLength bounds a caller-supplied idempotency key.
	MaxIdempotencyKeyLength = 256
)

var (
	// ErrNotConfigured means no transport is configured, so nothing can be delivered.
	ErrNotConfigured = errors.New("mail capability is not configured")
	// ErrInvalidMessage means the caller supplied an incomplete or unsafe message.
	ErrInvalidMessage = errors.New("mail message is invalid")
	// ErrProviderResponseTooLarge prevents unbounded reads from an external provider.
	ErrProviderResponseTooLarge = errors.New("mail provider response exceeds limit")
	// ErrInvalidProviderResponse means a successful provider response did not identify the message.
	ErrInvalidProviderResponse = errors.New("mail provider returned an invalid response")
)

// ProviderError reports a provider's rejection by status only. The provider's response text is
// never kept because it can repeat recipient addresses.
type ProviderError struct {
	// StatusCode is the HTTP status of an API provider or the reply code of an SMTP server.
	StatusCode int
	// Temporary reports whether the same message may succeed later.
	Temporary bool
}

func (e *ProviderError) Error() string {
	if e == nil {
		return "mail provider request failed"
	}
	return fmt.Sprintf("mail provider returned status %d", e.StatusCode)
}

// IsTemporary reports whether a failed delivery is worth repeating. Configuration and message
// errors and permanent provider rejections are not; network failures and everything unknown are.
func IsTemporary(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNotConfigured) || errors.Is(err, ErrInvalidMessage) {
		return false
	}
	var providerError *ProviderError
	if errors.As(err, &providerError) {
		return providerError.Temporary
	}
	return true
}

// Message is one outbound mail. A transport sends both parts when both are set, so a reader
// without HTML support still gets the text.
type Message struct {
	// To holds 1 to MaxRecipients addresses.
	To []string `json:"to"`
	// ReplyTo is an optional address replies go to instead of the sender.
	ReplyTo string `json:"reply_to,omitempty"`
	Subject string `json:"subject"`
	// HTML and Text are the two alternative bodies. At least one is required.
	HTML string `json:"html,omitempty"`
	Text string `json:"text,omitempty"`
	// IdempotencyKey lets a provider that supports it drop a repeated delivery of this message.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// Validate rejects a message a transport must not attempt. Header values with line breaks are
// refused so no caller input can add headers.
func (m Message) Validate() error {
	if len(m.To) == 0 {
		return fmt.Errorf("%w: at least one recipient is required", ErrInvalidMessage)
	}
	if len(m.To) > MaxRecipients {
		return fmt.Errorf("%w: at most %d recipients are allowed", ErrInvalidMessage, MaxRecipients)
	}
	for index, recipient := range m.To {
		if !validAddress(recipient) {
			return fmt.Errorf("%w: recipient %d is invalid", ErrInvalidMessage, index)
		}
	}
	if m.ReplyTo != "" && !validAddress(m.ReplyTo) {
		return fmt.Errorf("%w: reply-to address is invalid", ErrInvalidMessage)
	}
	if strings.TrimSpace(m.Subject) == "" {
		return fmt.Errorf("%w: subject is required", ErrInvalidMessage)
	}
	if containsControl(m.Subject) {
		return fmt.Errorf("%w: subject contains control characters", ErrInvalidMessage)
	}
	if strings.TrimSpace(m.HTML) == "" && strings.TrimSpace(m.Text) == "" {
		return fmt.Errorf("%w: an HTML or text body is required", ErrInvalidMessage)
	}
	if m.IdempotencyKey != "" &&
		(strings.TrimSpace(m.IdempotencyKey) != m.IdempotencyKey ||
			len(m.IdempotencyKey) > MaxIdempotencyKeyLength || containsControl(m.IdempotencyKey)) {
		return fmt.Errorf("%w: idempotency key is invalid", ErrInvalidMessage)
	}
	return nil
}

// Transport delivers one message through one provider. An implementation bounds its own network
// time, honors ctx cancellation, and never returns or logs a provider's response text.
type Transport interface {
	// Name is the stable driver name, such as "resend" or "smtp".
	Name() string
	Send(ctx context.Context, message Message) error
}

func validAddress(value string) bool {
	if containsControl(value) {
		return false
	}
	_, err := netmail.ParseAddress(strings.TrimSpace(value))
	return err == nil
}

func containsControl(value string) bool {
	for _, char := range value {
		if char < 0x20 || char == 0x7f {
			return true
		}
	}
	return false
}
