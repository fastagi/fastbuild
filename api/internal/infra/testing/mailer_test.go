package testing

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
)

// mailService is every email.Service method that starter mail seams use. Both the real service and
// the fake must satisfy it, so the fake cannot drift from the production signatures.
type mailService interface {
	IsConfigured() bool
	Deliver(ctx context.Context, message mail.Message) error
	Enqueue(ctx context.Context, message mail.Message) (email.Disposition, error)
	SendTemplate(ctx context.Context, template email.TemplateMail) (email.Disposition, error)
	DeliverTemplate(ctx context.Context, template email.TemplateMail, idempotencyKey string) error
}

var (
	_ mailService = (*email.Service)(nil)
	_ mailService = (*FakeMailer)(nil)
)

var fakeMailerCatalog = mail.MustCatalog(fstest.MapFS{
	"greeting.en.html.tmpl": {Data: []byte(`{{define "subject"}}Hello from {{.Brand.Name}}{{end}}{{define "content"}}<p>Hi {{.Data}}</p>{{end}}`)},
}, "")

func TestFakeMailerRecordsAndAsserts(t *testing.T) {
	mailer := NewFakeMailer()
	ctx := context.Background()
	template := email.TemplateMail{Catalog: fakeMailerCatalog, Name: "greeting", To: []string{"Ada@Example.test"}, Data: "Ada"}

	disposition, err := mailer.SendTemplate(ctx, template)
	if err != nil || disposition != email.DispositionSent {
		t.Fatalf("SendTemplate() = %q, %v", disposition, err)
	}
	if err := mailer.DeliverTemplate(ctx, template, "key-2"); err != nil {
		t.Fatal(err)
	}
	message := mail.Message{To: []string{"ops@example.test"}, Subject: "Hello", HTML: "<p>Hi</p>", IdempotencyKey: "key-1"}
	if err := mailer.Deliver(ctx, message); err != nil {
		t.Fatal(err)
	}

	greeting := mailer.AssertSent(t, "ada@example.test", "greeting")
	if greeting.Data != "Ada" || !greeting.Queued || greeting.Subject != "Hello from "+FakeMailerBrand.Name ||
		!strings.Contains(greeting.HTML, "Hi Ada") || !strings.Contains(greeting.Text, "Hi Ada") {
		t.Fatalf("unexpected template message: %+v", greeting)
	}
	generic := mailer.AssertSent(t, "ops@example.test", "generic")
	if generic.IdempotencyKey != "key-1" || generic.Subject != "Hello" || generic.Queued {
		t.Fatalf("unexpected message: %+v", generic)
	}
	sent := mailer.Sent()
	if len(sent) != 3 {
		t.Fatalf("sent %d messages", len(sent))
	}
	if sent[1].IdempotencyKey != "key-2" || sent[1].Queued {
		t.Fatalf("unexpected delivered template: %+v", sent[1])
	}
}

func TestFakeMailerReportsTheConfiguredDisposition(t *testing.T) {
	mailer := &FakeMailer{Disposition: email.DispositionQueued}
	message := mail.Message{To: []string{"ops@example.test"}, Subject: "Hello", Text: "Hi"}
	disposition, err := mailer.Enqueue(context.Background(), message)
	if err != nil || disposition != email.DispositionQueued {
		t.Fatalf("Enqueue() = %q, %v", disposition, err)
	}
}

func TestFakeMailerSimulatesOutagesAndMissingConfiguration(t *testing.T) {
	message := mail.Message{To: []string{"ada@example.test"}, Subject: "Hello", Text: "Hi"}
	outage := errors.New("provider down")
	failing := &FakeMailer{Err: outage}
	if disposition, err := failing.Enqueue(context.Background(), message); !errors.Is(err, outage) || disposition != "" {
		t.Fatalf("Enqueue() = %q, %v", disposition, err)
	}
	failing.AssertNothingSent(t)

	unconfigured := &FakeMailer{Unconfigured: true}
	if unconfigured.IsConfigured() {
		t.Fatal("unconfigured mailer reported configured")
	}
	if err := unconfigured.Deliver(context.Background(), message); !errors.Is(err, email.ErrNotConfigured) {
		t.Fatalf("err = %v", err)
	}
	unconfigured.AssertNothingSent(t)
}
