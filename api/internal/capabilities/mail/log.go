package mail

import (
	"context"
	"log/slog"
)

type logTransport struct {
	from   string
	logger *slog.Logger
}

// NewLogTransport returns a development transport that writes each message to the log instead of
// sending it. It logs recipients and the full text body, which usually holds the one-time token a
// developer needs, so it must never be selected in production.
func NewLogTransport(from string, logger *slog.Logger) Transport {
	return &logTransport{from: from, logger: logger}
}

func (t *logTransport) Name() string { return "log" }

func (t *logTransport) Send(ctx context.Context, message Message) error {
	if err := message.Validate(); err != nil {
		return err
	}
	logger := t.logger
	if logger == nil {
		logger = slog.Default()
	}
	body := message.Text
	if body == "" {
		body = HTMLToText(message.HTML)
	}
	logger.InfoContext(ctx, "mail.logged",
		"from", t.from,
		"to", message.To,
		"reply_to", message.ReplyTo,
		"subject", message.Subject,
		"text", body,
	)
	return nil
}
