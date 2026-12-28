# Mail

FastBuild has an optional outbound mail capability. It renders localized templates, sends through
Resend or SMTP, and hands messages to the workflow queue so a provider outage does not lose them.
It is not a notification starter: user preferences, in-app state, and delivery history belong to
[`NOTIFICATIONS.md`](NOTIFICATIONS.md).

| Package | Owns |
|---|---|
| `internal/capabilities/mail` | Messages, templates, locales, and the Resend, SMTP, and log transports |
| `internal/infra/email` | Transport selection from configuration, the brand, and the durable queue |
| Each starter | Its own copy: `mail_<name>.<locale>.html.tmpl` and `.txt.tmpl` files |

## Configure

| Key | Default | Meaning |
|---|---|---|
| `MAIL_DRIVER` | empty | `resend`, `smtp`, or `log`. Empty selects `resend` when `RESEND_API_KEY` is set and disables mail otherwise |
| `MAIL_FROM` | empty | Sender mailbox. Required by `resend` and `smtp` |
| `MAIL_REPLY_TO` | empty | Default Reply-To address |
| `MAIL_REQUEST_TIMEOUT` | `10s` | Limit for one delivery attempt |
| `MAIL_SUPPORT_ADDRESS` | empty | Help contact in the footer |
| `MAIL_BASE_URL` | `APP_URL` | Address messages link to. Point it at the web app |
| `MAIL_DEFAULT_LOCALE` | `en` | Language when the reader's is unknown |
| `MAIL_QUEUE_ENCRYPTION_KEY` | empty | Seals queued mail. At least 32 characters |
| `RESEND_API_KEY` | empty | Resend credential |
| `SMTP_HOST`, `SMTP_PORT` | empty, `587` | SMTP server |
| `SMTP_USERNAME`, `SMTP_PASSWORD` | empty | Set both or neither |
| `SMTP_ENCRYPTION` | `starttls` | `starttls`, `tls` (port 465), or `none` |

The product name in every message is `APP_NAME`. An incomplete or unsafe combination stops startup:

- `MAIL_QUEUE_ENCRYPTION_KEY` is required in production when `QUEUE_DRIVER=postgres` and mail is
  configured, because queued mail holds one-time tokens.
- `MAIL_DRIVER=log` writes message bodies to the log, so production rejects it.
- `SMTP_ENCRYPTION=none` is rejected in production, and with credentials unless the host is local.

For local work, use `MAIL_DRIVER=log` to read messages in the API log, or point `smtp` at a mail
catcher with `SMTP_ENCRYPTION=none`. `make dev` uses the `postgres` queue and starts no worker, so run
`QUEUE_DRIVER=sync MAIL_DRIVER=log make dev` to have mail sent by the API itself.

## Send A Message

1. Add templates next to the module. English HTML is required; other files are optional, and
   without a text file the text part is derived from the HTML.

   ```text
   internal/modules/billing/mail_receipt.en.html.tmpl
   internal/modules/billing/mail_receipt.en.txt.tmpl
   internal/modules/billing/mail_receipt.zh-Hans.html.tmpl
   ```

   ```html
   {{define "subject"}}Your {{.Brand.Name}} receipt{{end}}
   {{define "content"}}
   <p>Hello {{.Data.Name}}, <a href="{{.Brand.URL "/billing"}}">view your receipt</a>.</p>
   {{end}}
   ```

   The shared layout adds the header and footer. A text template defines only `content`. Values are
   HTML-escaped in the HTML part. Read the brand from `.Brand`; do not write the product name.

2. Parse them once. A broken template stops the process at startup.

   ```go
   //go:embed mail_*.tmpl
   var mailTemplateFiles embed.FS

   var mailTemplates = mail.MustCatalog(mailTemplateFiles, "mail_")
   ```

3. Send through a narrow interface that the module owns and `*email.Service` satisfies:

   ```go
   _, err := mailer.SendTemplate(ctx, email.TemplateMail{
       Catalog: mailTemplates,
       Name:    "receipt",
       To:      []string{user.Email},
       Data:    receiptMailData{Name: user.Name},
   })
   ```

The language comes from `Locales`, then the preferences in the context, then
`MAIL_DEFAULT_LOCALE`, then English. A handler records the request's preferences with
`email.ContextWithAcceptLanguage(ctx, c.GetHeader("Accept-Language"))`; they survive
`context.WithoutCancel`.

In tests, use `testing.FakeMailer`. It renders the real templates and records the result.

## Delivery

| Call | Behavior |
|---|---|
| `SendTemplate`, `Enqueue` | Durable when `QUEUE_DRIVER=postgres`; sent before returning on `sync` and `memory` |
| `DeliverTemplate`, `Deliver` | Sent before returning. For callers with their own ledger and retries |

With the `postgres` queue the call returns `queued`, and `fastbuild work` or `workflow:work`
delivers the message. **No worker means no mail.** Workers need the same `MAIL_*`, `SMTP_*`, and
`RESEND_API_KEY` values as the API. A message gets five attempts, one minute apart, and then stays
as a failed task; see [`WORKFLOW.md`](WORKFLOW.md). Inside `database.RunInTransaction` the message
commits or rolls back with the transaction.

On the `sync` and `memory` queues nothing retries: the call returns `sent` or the provider's error.
Do not send inside a transaction there; use `database.AfterCommit`.

Every attempt carries the same idempotency key. Resend drops a repeat; an SMTP reader can receive
one if the connection fails after the server accepted the message. Delivery is at least once.

### Rotate The Queue Key

Mail sealed with the old key cannot be opened with a new one and fails after its attempts. Let the
queue drain before you change the key, then restart the API and the workers together. Plain mail
queued before the first key was set is still delivered.

## Limits And Privacy

- A message has 1 to 50 recipients, a subject, and a body. Line breaks in a header are rejected.
- The Resend transport reads at most 64 KiB of a response and requires a message ID.
- SMTP never falls back to a weaker connection: without the configured STARTTLS or authentication
  the send fails with `ErrSMTPSecurityUnavailable`.
- Errors carry a provider's status code, never its text, which can repeat addresses.
- Logs carry a message key, the transport, and an error class. Only the `log` driver writes content.

## Starter Behavior

- **Password reset** always answers with the same generic success, whatever happens to the mail.
- **Welcome mail** is sent after registration and never fails it.
- **Organization invitations** persist their business state before sending mail, and report
  `email_send_status`. See [`ORGANIZATIONS.md`](../../packages/contracts/ORGANIZATIONS.md).
- The **notification starter keeps its own delivery ledger** and retries, so it uses `Deliver`.

## Add A Transport

Implement `mail.Transport`, bound its network time, return `mail.ProviderError` with `Temporary` set
for failures that may clear, and select it in `transportFromConfig`. Provider types must not leave
the capability.

## Verify

```bash
cd api
go test ./internal/capabilities/mail ./internal/infra/email ./internal/infra/config
go test ./internal/modules/user ./internal/modules/organization ./internal/modules/notification
```

The queue tests in `internal/infra/email` need `FASTBUILD_TEST_POSTGRES_DSN`.
