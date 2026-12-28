package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	netmail "net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// SMTPEncryption selects how an SMTP connection is protected.
type SMTPEncryption string

const (
	// SMTPEncryptionSTARTTLS upgrades a plain connection with STARTTLS (usually port 587) and
	// fails when the server does not offer it.
	SMTPEncryptionSTARTTLS SMTPEncryption = "starttls"
	// SMTPEncryptionTLS opens the connection with TLS (usually port 465).
	SMTPEncryptionTLS SMTPEncryption = "tls"
	// SMTPEncryptionNone sends in the clear. It suits a local mail catcher only.
	SMTPEncryptionNone SMTPEncryption = "none"
)

// ErrSMTPSecurityUnavailable means the server offers no STARTTLS or no authentication although
// the configuration requires it. The transport never falls back to a weaker connection.
var ErrSMTPSecurityUnavailable = errors.New("smtp server does not offer the configured security")

// SMTPConfig configures the SMTP transport.
type SMTPConfig struct {
	// From is the sender mailbox, such as "Acme <noreply@example.com>".
	From string
	Host string
	Port int
	// Username and Password enable PLAIN authentication when Username is set. The standard
	// library refuses to send them over an unencrypted connection to anything but localhost.
	Username string
	Password string
	// Encryption defaults to SMTPEncryptionSTARTTLS.
	Encryption SMTPEncryption
	// Timeout bounds one delivery: connect, TLS, authentication, and the message. Zero means
	// DefaultTimeout.
	Timeout time.Duration
	// LocalName is the name given in EHLO. Empty means "localhost".
	LocalName string
	// TLSConfig overrides the TLS settings. Nil verifies the server certificate against the
	// system roots for Host and requires TLS 1.2.
	TLSConfig *tls.Config
}

type smtpTransport struct {
	cfg SMTPConfig
	now func() time.Time
}

// NewSMTPTransport returns a transport that sends through one SMTP server with the standard
// library client. It opens a connection per message, which is right for transactional volume.
func NewSMTPTransport(cfg SMTPConfig) Transport {
	cfg.From = strings.TrimSpace(cfg.From)
	cfg.Host = strings.TrimSpace(cfg.Host)
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Encryption == "" {
		cfg.Encryption = SMTPEncryptionSTARTTLS
	}
	if strings.TrimSpace(cfg.LocalName) == "" {
		cfg.LocalName = "localhost"
	}
	return &smtpTransport{cfg: cfg, now: time.Now}
}

func (t *smtpTransport) Name() string { return "smtp" }

// Send delivers one message over a new connection. The whole exchange shares one deadline and is
// abandoned when ctx ends.
func (t *smtpTransport) Send(ctx context.Context, message Message) error {
	if t.cfg.From == "" || t.cfg.Host == "" || t.cfg.Port <= 0 {
		return ErrNotConfigured
	}
	if ctx == nil {
		return fmt.Errorf("%w: context is required", ErrInvalidMessage)
	}
	if err := message.Validate(); err != nil {
		return err
	}
	from, err := netmail.ParseAddress(t.cfg.From)
	if err != nil {
		return ErrNotConfigured
	}
	recipients := make([]*netmail.Address, 0, len(message.To))
	for _, recipient := range message.To {
		address, parseErr := netmail.ParseAddress(strings.TrimSpace(recipient))
		if parseErr != nil {
			return fmt.Errorf("%w: recipient is invalid", ErrInvalidMessage)
		}
		recipients = append(recipients, address)
	}
	raw, err := buildMIME(from, recipients, message, t.now())
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, t.cfg.Timeout)
	defer cancel()
	if err := t.deliver(ctx, from.Address, recipients, raw); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("smtp delivery: %w", ctxErr)
		}
		return err
	}
	return nil
}

func (t *smtpTransport) deliver(ctx context.Context, sender string, recipients []*netmail.Address, raw []byte) error {
	address := net.JoinHostPort(t.cfg.Host, strconv.Itoa(t.cfg.Port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("smtp connect: %w", err)
	}
	defer conn.Close()
	// Closing the connection interrupts a blocked SMTP read or write on timeout and cancellation.
	// A socket deadline is not set as well: it could fire just before ctx ends and hide the cause.
	plainConn := conn
	stop := context.AfterFunc(ctx, func() { _ = plainConn.Close() })
	defer stop()

	if t.cfg.Encryption == SMTPEncryptionTLS {
		tlsConn := tls.Client(conn, t.tlsConfig())
		if err = tlsConn.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("smtp tls handshake: %w", err)
		}
		conn = tlsConn
	}

	client, err := smtp.NewClient(conn, t.cfg.Host)
	if err != nil {
		return smtpError("greeting", err)
	}
	defer client.Close()
	if err = client.Hello(t.cfg.LocalName); err != nil {
		return smtpError("hello", err)
	}
	if t.cfg.Encryption == SMTPEncryptionSTARTTLS {
		if offered, _ := client.Extension("STARTTLS"); !offered {
			return fmt.Errorf("%w: STARTTLS", ErrSMTPSecurityUnavailable)
		}
		if err = client.StartTLS(t.tlsConfig()); err != nil {
			return smtpError("starttls", err)
		}
	}
	if t.cfg.Username != "" {
		if offered, _ := client.Extension("AUTH"); !offered {
			return fmt.Errorf("%w: AUTH", ErrSMTPSecurityUnavailable)
		}
		if err = client.Auth(smtp.PlainAuth("", t.cfg.Username, t.cfg.Password, t.cfg.Host)); err != nil {
			return smtpError("auth", err)
		}
	}
	if err = client.Mail(sender); err != nil {
		return smtpError("mail", err)
	}
	for _, recipient := range recipients {
		if err = client.Rcpt(recipient.Address); err != nil {
			return smtpError("rcpt", err)
		}
	}
	writer, err := client.Data()
	if err != nil {
		return smtpError("data", err)
	}
	if _, err := writer.Write(raw); err != nil {
		return smtpError("data", err)
	}
	if err := writer.Close(); err != nil {
		return smtpError("data", err)
	}
	// The server accepted the message; a failed QUIT changes nothing.
	_ = client.Quit() //nolint:errcheck
	return nil
}

func (t *smtpTransport) tlsConfig() *tls.Config {
	if t.cfg.TLSConfig != nil {
		cfg := t.cfg.TLSConfig.Clone()
		if cfg.ServerName == "" {
			cfg.ServerName = t.cfg.Host
		}
		return cfg
	}
	return &tls.Config{ServerName: t.cfg.Host, MinVersion: tls.VersionTLS12}
}

// smtpError keeps the reply code of a server rejection and drops its text, which can repeat
// addresses. A 4yz reply is temporary; a 5yz reply is permanent.
func smtpError(step string, err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return &ProviderError{StatusCode: reply.Code, Temporary: reply.Code >= 400 && reply.Code < 500}
	}
	return fmt.Errorf("smtp %s: %w", step, err)
}

// buildMIME renders the message as an RFC 5322 document. Both bodies become a
// multipart/alternative with the text part first, so a client shows the richest part it supports.
func buildMIME(from *netmail.Address, recipients []*netmail.Address, message Message, now time.Time) ([]byte, error) {
	var buffer bytes.Buffer
	header := func(name, value string) {
		buffer.WriteString(name + ": " + value + "\r\n")
	}
	to := make([]string, 0, len(recipients))
	for _, recipient := range recipients {
		to = append(to, recipient.String())
	}
	header("From", from.String())
	header("To", strings.Join(to, ", "))
	if message.ReplyTo != "" {
		replyTo, err := netmail.ParseAddress(strings.TrimSpace(message.ReplyTo))
		if err != nil {
			return nil, fmt.Errorf("%w: reply-to address is invalid", ErrInvalidMessage)
		}
		header("Reply-To", replyTo.String())
	}
	header("Subject", mime.QEncoding.Encode("utf-8", message.Subject))
	header("Date", now.UTC().Format(time.RFC1123Z))
	messageID, err := newMessageID(message.IdempotencyKey, from.Address)
	if err != nil {
		return nil, err
	}
	header("Message-ID", messageID)
	header("MIME-Version", "1.0")

	hasText, hasHTML := strings.TrimSpace(message.Text) != "", strings.TrimSpace(message.HTML) != ""
	if hasText && hasHTML {
		parts := multipart.NewWriter(&buffer)
		header("Content-Type", `multipart/alternative; boundary="`+parts.Boundary()+`"`)
		buffer.WriteString("\r\n")
		for _, part := range []struct{ contentType, body string }{
			{"text/plain; charset=utf-8", message.Text},
			{"text/html; charset=utf-8", message.HTML},
		} {
			partHeader := textproto.MIMEHeader{}
			partHeader.Set("Content-Type", part.contentType)
			partHeader.Set("Content-Transfer-Encoding", "quoted-printable")
			writer, err := parts.CreatePart(partHeader)
			if err != nil {
				return nil, fmt.Errorf("encode mail part: %w", err)
			}
			if err := writeQuotedPrintable(writer, part.body); err != nil {
				return nil, err
			}
		}
		if err := parts.Close(); err != nil {
			return nil, fmt.Errorf("encode mail parts: %w", err)
		}
		return buffer.Bytes(), nil
	}

	contentType, body := "text/plain; charset=utf-8", message.Text
	if hasHTML {
		contentType, body = "text/html; charset=utf-8", message.HTML
	}
	header("Content-Type", contentType)
	header("Content-Transfer-Encoding", "quoted-printable")
	buffer.WriteString("\r\n")
	if err := writeQuotedPrintable(&buffer, body); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func writeQuotedPrintable(destination io.Writer, body string) error {
	writer := quotedprintable.NewWriter(destination)
	if _, err := writer.Write([]byte(body)); err != nil {
		return fmt.Errorf("encode mail body: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("encode mail body: %w", err)
	}
	return nil
}

// newMessageID derives a stable Message-ID from the idempotency key, so a repeated delivery of
// one message is recognizable, and a random one otherwise.
func newMessageID(idempotencyKey, sender string) (string, error) {
	var local string
	if idempotencyKey != "" {
		sum := sha256.Sum256([]byte(idempotencyKey))
		local = hex.EncodeToString(sum[:16])
	} else {
		random := make([]byte, 16)
		if _, err := rand.Read(random); err != nil {
			return "", fmt.Errorf("generate message id: %w", err)
		}
		local = hex.EncodeToString(random)
	}
	domain := "localhost"
	if at := strings.LastIndexByte(sender, '@'); at >= 0 && at < len(sender)-1 {
		domain = sender[at+1:]
	}
	return "<" + local + "@" + domain + ">", nil
}
