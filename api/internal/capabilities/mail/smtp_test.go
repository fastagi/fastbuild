package mail

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	netmail "net/mail"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTPServer is an in-process SMTP server that speaks just enough of the protocol for the
// standard library client: EHLO, STARTTLS, AUTH PLAIN, MAIL, RCPT, DATA, QUIT.
type fakeSMTPServer struct {
	listener net.Listener
	tls      *tls.Config

	implicitTLS   bool
	offerSTARTTLS bool
	username      string
	password      string
	// rcptReply and dataReply replace the success reply of that command when set.
	rcptReply string
	dataReply string
	// silent makes the server accept the connection and never greet.
	silent bool

	mu       sync.Mutex
	messages []fakeSMTPMessage
	commands []string
	done     chan struct{}
	wg       sync.WaitGroup
}

type fakeSMTPMessage struct {
	from          string
	recipients    []string
	data          []byte
	encrypted     bool
	authenticated bool
}

func newFakeSMTPServer(t *testing.T, configure func(*fakeSMTPServer)) *fakeSMTPServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &fakeSMTPServer{listener: listener, done: make(chan struct{})}
	server.tls = &tls.Config{Certificates: []tls.Certificate{testCertificate(t)}, MinVersion: tls.VersionTLS12}
	if configure != nil {
		configure(server)
	}
	server.wg.Add(1)
	go server.serve()
	t.Cleanup(func() {
		close(server.done)
		_ = listener.Close()
		server.wg.Wait()
	})
	return server
}

func (s *fakeSMTPServer) port() int {
	return s.listener.Addr().(*net.TCPAddr).Port
}

// clientTLS trusts the server's self-signed certificate.
func (s *fakeSMTPServer) clientTLS(t *testing.T) *tls.Config {
	t.Helper()
	roots := x509.NewCertPool()
	certificate, err := x509.ParseCertificate(s.tls.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	roots.AddCert(certificate)
	return &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
}

func (s *fakeSMTPServer) received() []fakeSMTPMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]fakeSMTPMessage(nil), s.messages...)
}

func (s *fakeSMTPServer) sawCommand(prefix string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, command := range s.commands {
		if strings.HasPrefix(command, prefix) {
			return true
		}
	}
	return false
}

func (s *fakeSMTPServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer conn.Close()
			s.session(conn)
		}()
	}
}

func (s *fakeSMTPServer) session(conn net.Conn) {
	if s.silent {
		<-s.done
		return
	}
	encrypted := false
	if s.implicitTLS {
		tlsConn := tls.Server(conn, s.tls)
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		conn, encrypted = tlsConn, true
	}
	reader := textproto.NewReader(bufio.NewReader(conn))
	reply := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
	reply("220 fake.test ESMTP")

	var message fakeSMTPMessage
	authenticated := false
	for {
		line, err := reader.ReadLine()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.commands = append(s.commands, line)
		s.mu.Unlock()
		verb := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(verb, "EHLO"), strings.HasPrefix(verb, "HELO"):
			extensions := []string{"fake.test"}
			if s.offerSTARTTLS && !encrypted {
				extensions = append(extensions, "STARTTLS")
			}
			if s.username != "" {
				extensions = append(extensions, "AUTH PLAIN")
			}
			extensions = append(extensions, "8BITMIME")
			for index, extension := range extensions {
				separator := "-"
				if index == len(extensions)-1 {
					separator = " "
				}
				reply("250" + separator + extension)
			}
		case verb == "STARTTLS":
			reply("220 ready")
			tlsConn := tls.Server(conn, s.tls)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn, encrypted = tlsConn, true
			reader = textproto.NewReader(bufio.NewReader(conn))
		case strings.HasPrefix(verb, "AUTH PLAIN "):
			decoded, _ := base64.StdEncoding.DecodeString(line[len("AUTH PLAIN "):])
			if string(decoded) == "\x00"+s.username+"\x00"+s.password {
				authenticated = true
				reply("235 authenticated")
			} else {
				reply("535 authentication failed")
			}
		case strings.HasPrefix(verb, "MAIL FROM:"):
			if s.username != "" && !authenticated {
				reply("530 authentication required")
				continue
			}
			message = fakeSMTPMessage{from: smtpPath(line), encrypted: encrypted, authenticated: authenticated}
			reply("250 ok")
		case strings.HasPrefix(verb, "RCPT TO:"):
			if s.rcptReply != "" {
				reply(s.rcptReply)
				continue
			}
			message.recipients = append(message.recipients, smtpPath(line))
			reply("250 ok")
		case verb == "DATA":
			reply("354 send the message")
			data, err := reader.ReadDotBytes()
			if err != nil {
				return
			}
			if s.dataReply != "" {
				reply(s.dataReply)
				continue
			}
			message.data = data
			s.mu.Lock()
			s.messages = append(s.messages, message)
			s.mu.Unlock()
			reply("250 queued")
		case verb == "QUIT":
			reply("221 bye")
			return
		default:
			reply("502 command not implemented")
		}
	}
}

func smtpPath(line string) string {
	start, end := strings.IndexByte(line, '<'), strings.IndexByte(line, '>')
	if start < 0 || end < start {
		return ""
	}
	return line[start+1 : end]
}

func testCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "fake smtp"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// parsedMail is a received message decoded back into its headers and alternative parts.
type parsedMail struct {
	header netmail.Header
	parts  map[string]string
}

func parseMail(t *testing.T, raw []byte) parsedMail {
	t.Helper()
	message, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("read message: %v\n%s", err, raw)
	}
	parsed := parsedMail{header: message.Header, parts: map[string]string{}}
	mediaType, parameters, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("parse content type: %v", err)
	}
	if !strings.HasPrefix(mediaType, "multipart/") {
		body, readErr := io.ReadAll(quotedprintable.NewReader(message.Body))
		if readErr != nil {
			t.Fatalf("read body: %v", readErr)
		}
		parsed.parts[mediaType] = string(body)
		return parsed
	}
	reader := multipart.NewReader(message.Body, parameters["boundary"])
	for {
		part, partErr := reader.NextPart()
		if errors.Is(partErr, io.EOF) {
			return parsed
		}
		if partErr != nil {
			t.Fatalf("read part: %v", partErr)
		}
		partType, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		// multipart.Part decodes quoted-printable transparently.
		body, readErr := io.ReadAll(part)
		if readErr != nil {
			t.Fatalf("read part body: %v", readErr)
		}
		parsed.parts[partType] = string(body)
	}
}

func smtpTransportFor(t *testing.T, server *fakeSMTPServer, edit func(*SMTPConfig)) Transport {
	t.Helper()
	cfg := SMTPConfig{
		From:       "Acme 邮件 <noreply@acme.test>",
		Host:       "127.0.0.1",
		Port:       server.port(),
		Encryption: SMTPEncryptionSTARTTLS,
		Timeout:    2 * time.Second,
		TLSConfig:  server.clientTLS(t),
	}
	if edit != nil {
		edit(&cfg)
	}
	return NewSMTPTransport(cfg)
}

func localizedMessage() Message {
	return Message{
		To:             []string{"Alice <alice@example.com>", "bob@example.com"},
		ReplyTo:        "support@acme.test",
		Subject:        "重置密码 — reset your password",
		HTML:           "<p>你好 Alice,</p>\n<p>Token: <code>tok_123</code></p>\n<p>.leading dot line</p>",
		Text:           "你好 Alice,\n\nToken: tok_123\n.leading dot line\n" + strings.Repeat("long line ", 20),
		IdempotencyKey: "mail-1",
	}
}

func TestSMTPTransportDeliversBothPartsOverSTARTTLSWithAuth(t *testing.T) {
	server := newFakeSMTPServer(t, func(s *fakeSMTPServer) {
		s.offerSTARTTLS, s.username, s.password = true, "mailer", "s3cret"
	})
	transport := smtpTransportFor(t, server, func(cfg *SMTPConfig) {
		cfg.Username, cfg.Password = "mailer", "s3cret"
	})
	if transport.Name() != "smtp" {
		t.Fatalf("Name() = %q", transport.Name())
	}
	message := localizedMessage()
	if err := transport.Send(context.Background(), message); err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	received := server.received()
	if len(received) != 1 {
		t.Fatalf("received %d messages", len(received))
	}
	got := received[0]
	if !got.encrypted || !got.authenticated {
		t.Fatalf("encrypted = %t, authenticated = %t", got.encrypted, got.authenticated)
	}
	if got.from != "noreply@acme.test" {
		t.Fatalf("envelope sender = %q", got.from)
	}
	if len(got.recipients) != 2 || got.recipients[0] != "alice@example.com" || got.recipients[1] != "bob@example.com" {
		t.Fatalf("envelope recipients = %v", got.recipients)
	}

	parsed := parseMail(t, got.data)
	decoder := new(mime.WordDecoder)
	subject, err := decoder.DecodeHeader(parsed.header.Get("Subject"))
	if err != nil || subject != message.Subject {
		t.Fatalf("Subject = %q (%v)", subject, err)
	}
	from, err := parsed.header.AddressList("From")
	if err != nil || len(from) != 1 || from[0].Name != "Acme 邮件" || from[0].Address != "noreply@acme.test" {
		t.Fatalf("From = %v (%v)", from, err)
	}
	to, err := parsed.header.AddressList("To")
	if err != nil || len(to) != 2 || to[0].Name != "Alice" || to[1].Address != "bob@example.com" {
		t.Fatalf("To = %v (%v)", to, err)
	}
	if replyTo := parsed.header.Get("Reply-To"); replyTo != "<support@acme.test>" {
		t.Fatalf("Reply-To = %q", replyTo)
	}
	if parsed.header.Get("Mime-Version") != "1.0" {
		t.Fatalf("MIME-Version = %q", parsed.header.Get("Mime-Version"))
	}
	if _, err := parsed.header.Date(); err != nil {
		t.Fatalf("Date header: %v", err)
	}
	if id := parsed.header.Get("Message-Id"); !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@acme.test>") {
		t.Fatalf("Message-ID = %q", id)
	}
	if text := strings.ReplaceAll(parsed.parts["text/plain"], "\r\n", "\n"); text != message.Text {
		t.Fatalf("text part = %q, want %q", text, message.Text)
	}
	if html := strings.ReplaceAll(parsed.parts["text/html"], "\r\n", "\n"); html != message.HTML {
		t.Fatalf("HTML part = %q, want %q", html, message.HTML)
	}
	for _, line := range strings.Split(string(got.data), "\n") {
		if len(strings.TrimRight(line, "\r")) > 998 {
			t.Fatalf("line exceeds the SMTP limit: %d bytes", len(line))
		}
	}
}

func TestSMTPTransportKeepsMessageIDStableAcrossRetries(t *testing.T) {
	server := newFakeSMTPServer(t, func(s *fakeSMTPServer) { s.offerSTARTTLS = true })
	transport := smtpTransportFor(t, server, nil)
	keyed := localizedMessage()
	for range 2 {
		if err := transport.Send(context.Background(), keyed); err != nil {
			t.Fatalf("Send() error = %v", err)
		}
	}
	unkeyed := localizedMessage()
	unkeyed.IdempotencyKey = ""
	for range 2 {
		if err := transport.Send(context.Background(), unkeyed); err != nil {
			t.Fatalf("Send() error = %v", err)
		}
	}
	ids := make([]string, 0, 4)
	for _, received := range server.received() {
		ids = append(ids, parseMail(t, received.data).header.Get("Message-Id"))
	}
	if len(ids) != 4 || ids[0] != ids[1] {
		t.Fatalf("keyed Message-IDs differ: %v", ids)
	}
	if ids[2] == ids[3] || ids[2] == ids[0] {
		t.Fatalf("unkeyed Message-IDs repeat: %v", ids)
	}
}

func TestSMTPTransportDeliversOverImplicitTLS(t *testing.T) {
	server := newFakeSMTPServer(t, func(s *fakeSMTPServer) {
		s.implicitTLS, s.username, s.password = true, "mailer", "s3cret"
	})
	transport := smtpTransportFor(t, server, func(cfg *SMTPConfig) {
		cfg.Encryption, cfg.Username, cfg.Password = SMTPEncryptionTLS, "mailer", "s3cret"
	})
	if err := transport.Send(context.Background(), Message{To: []string{"alice@example.com"}, Subject: "Hi", HTML: "<p>Hi</p>"}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	received := server.received()
	if len(received) != 1 || !received[0].encrypted || !received[0].authenticated {
		t.Fatalf("received = %+v", received)
	}
	parsed := parseMail(t, received[0].data)
	if strings.TrimSpace(parsed.parts["text/html"]) != "<p>Hi</p>" || len(parsed.parts) != 1 {
		t.Fatalf("parts = %v", parsed.parts)
	}
}

func TestSMTPTransportDeliversTextOnlyWithoutEncryption(t *testing.T) {
	server := newFakeSMTPServer(t, nil)
	transport := smtpTransportFor(t, server, func(cfg *SMTPConfig) {
		cfg.Encryption, cfg.TLSConfig = SMTPEncryptionNone, nil
	})
	if err := transport.Send(context.Background(), Message{To: []string{"alice@example.com"}, Subject: "Plain", Text: "Just text"}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	received := server.received()
	if len(received) != 1 || received[0].encrypted {
		t.Fatalf("received = %+v", received)
	}
	if parsed := parseMail(t, received[0].data); strings.TrimSpace(parsed.parts["text/plain"]) != "Just text" {
		t.Fatalf("parts = %v", parsed.parts)
	}
}

func TestSMTPTransportRefusesToDowngradeWhenSTARTTLSIsMissing(t *testing.T) {
	server := newFakeSMTPServer(t, func(s *fakeSMTPServer) { s.username, s.password = "mailer", "s3cret" })
	transport := smtpTransportFor(t, server, func(cfg *SMTPConfig) {
		cfg.Username, cfg.Password = "mailer", "s3cret"
	})
	err := transport.Send(context.Background(), localizedMessage())
	if !errors.Is(err, ErrSMTPSecurityUnavailable) {
		t.Fatalf("Send() error = %v, want ErrSMTPSecurityUnavailable", err)
	}
	if server.sawCommand("AUTH") || server.sawCommand("MAIL") {
		t.Fatal("credentials or mail were sent over an unencrypted connection")
	}
}

func TestSMTPTransportRefusesUntrustedCertificate(t *testing.T) {
	server := newFakeSMTPServer(t, func(s *fakeSMTPServer) { s.offerSTARTTLS = true })
	transport := smtpTransportFor(t, server, func(cfg *SMTPConfig) { cfg.TLSConfig = nil })
	if err := transport.Send(context.Background(), localizedMessage()); err == nil {
		t.Fatal("Send() accepted a certificate the system does not trust")
	}
	if len(server.received()) != 0 {
		t.Fatal("a message was delivered to an unverified server")
	}
}

func TestSMTPTransportRequiresAuthSupportWhenCredentialsAreConfigured(t *testing.T) {
	server := newFakeSMTPServer(t, func(s *fakeSMTPServer) { s.offerSTARTTLS = true })
	transport := smtpTransportFor(t, server, func(cfg *SMTPConfig) { cfg.Username, cfg.Password = "mailer", "s3cret" })
	if err := transport.Send(context.Background(), localizedMessage()); !errors.Is(err, ErrSMTPSecurityUnavailable) {
		t.Fatalf("Send() error = %v, want ErrSMTPSecurityUnavailable", err)
	}
}

func TestSMTPTransportClassifiesServerRepliesWithoutTheirText(t *testing.T) {
	tests := []struct {
		name      string
		configure func(*fakeSMTPServer)
		edit      func(*SMTPConfig)
		status    int
		temporary bool
	}{
		{
			name:      "unknown recipient is permanent",
			configure: func(s *fakeSMTPServer) { s.rcptReply = "550 5.1.1 alice@example.com does not exist" },
			status:    550,
		},
		{
			name:      "greylisting is temporary",
			configure: func(s *fakeSMTPServer) { s.rcptReply = "451 4.7.1 alice@example.com try again later" },
			status:    451, temporary: true,
		},
		{
			name:      "content rejection is permanent",
			configure: func(s *fakeSMTPServer) { s.dataReply = "554 5.7.1 message for alice@example.com rejected" },
			status:    554,
		},
		{
			name:      "wrong password is permanent",
			configure: func(s *fakeSMTPServer) { s.username, s.password = "mailer", "right" },
			edit:      func(cfg *SMTPConfig) { cfg.Username, cfg.Password = "mailer", "wrong-password" },
			status:    535,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newFakeSMTPServer(t, func(s *fakeSMTPServer) {
				s.offerSTARTTLS = true
				tt.configure(s)
			})
			err := smtpTransportFor(t, server, tt.edit).Send(context.Background(), localizedMessage())
			var providerErr *ProviderError
			if !errors.As(err, &providerErr) || providerErr.StatusCode != tt.status {
				t.Fatalf("Send() error = %v, want ProviderError(%d)", err, tt.status)
			}
			if IsTemporary(err) != tt.temporary {
				t.Fatalf("IsTemporary() = %t, want %t", IsTemporary(err), tt.temporary)
			}
			for _, secret := range []string{"alice@example.com", "wrong-password"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("error leaks %q: %v", secret, err)
				}
			}
			if len(server.received()) != 0 {
				t.Fatal("a rejected message was recorded as delivered")
			}
		})
	}
}

func TestSMTPTransportBoundsAStalledServer(t *testing.T) {
	server := newFakeSMTPServer(t, func(s *fakeSMTPServer) { s.silent = true })
	transport := smtpTransportFor(t, server, func(cfg *SMTPConfig) { cfg.Timeout = 50 * time.Millisecond })

	startedAt := time.Now()
	err := transport.Send(context.Background(), localizedMessage())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Send() error = %v, want context deadline", err)
	}
	if elapsed := time.Since(startedAt); elapsed > time.Second {
		t.Fatalf("Send() elapsed = %s, want bounded by the timeout", elapsed)
	}
	if !IsTemporary(err) {
		t.Fatal("a timeout must be retryable")
	}
}

func TestSMTPTransportHonorsCallerCancellation(t *testing.T) {
	server := newFakeSMTPServer(t, func(s *fakeSMTPServer) { s.silent = true })
	transport := smtpTransportFor(t, server, func(cfg *SMTPConfig) { cfg.Timeout = 30 * time.Second })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)

	startedAt := time.Now()
	err := transport.Send(ctx, localizedMessage())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Send() error = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(startedAt); elapsed > time.Second {
		t.Fatalf("Send() elapsed = %s, want prompt cancellation", elapsed)
	}
}

func TestSMTPTransportReportsAnUnreachableServerAsTemporary(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	transport := NewSMTPTransport(SMTPConfig{From: "noreply@acme.test", Host: "127.0.0.1", Port: port, Timeout: time.Second})
	sendErr := transport.Send(context.Background(), localizedMessage())
	if sendErr == nil || !IsTemporary(sendErr) {
		t.Fatalf("Send() error = %v, want a retryable connection error", sendErr)
	}
}

func TestSMTPTransportRejectsInvalidInputBeforeConnecting(t *testing.T) {
	server := newFakeSMTPServer(t, func(s *fakeSMTPServer) { s.offerSTARTTLS = true })
	transport := smtpTransportFor(t, server, nil)

	injected := localizedMessage()
	injected.Subject = "Hello\r\nBcc: eve@example.com"
	if err := transport.Send(context.Background(), injected); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("Send() error = %v, want ErrInvalidMessage", err)
	}
	unconfigured := NewSMTPTransport(SMTPConfig{From: "noreply@acme.test"})
	if err := unconfigured.Send(context.Background(), localizedMessage()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Send() error = %v, want ErrNotConfigured", err)
	}
	if server.sawCommand("EHLO") {
		t.Fatal("an invalid message reached the server")
	}
}

func TestLogTransportWritesTheMessageWithoutSending(t *testing.T) {
	var output bytes.Buffer
	transport := NewLogTransport("noreply@acme.test", slog.New(slog.NewJSONHandler(&output, nil)))
	if transport.Name() != "log" {
		t.Fatalf("Name() = %q", transport.Name())
	}
	err := transport.Send(context.Background(), Message{To: []string{"alice@example.com"}, Subject: "Hi", HTML: "<p>Token <b>tok_1</b></p>"})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	logged := output.String()
	for _, want := range []string{`"msg":"mail.logged"`, "alice@example.com", `"subject":"Hi"`, "Token tok_1"} {
		if !strings.Contains(logged, want) {
			t.Errorf("log does not contain %q: %s", want, logged)
		}
	}
	if err := transport.Send(context.Background(), Message{}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("Send() error = %v, want ErrInvalidMessage", err)
	}
}
