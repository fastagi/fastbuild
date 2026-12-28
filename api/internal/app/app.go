package app

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/realtime"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
	"github.com/fastagi/fastbuild/api/internal/infra/events"
	"github.com/fastagi/fastbuild/api/internal/infra/migration"
	"github.com/fastagi/fastbuild/api/internal/infra/ratelimit"
	"github.com/fastagi/fastbuild/api/internal/starter"
)

// Application holds all application dependencies injected via Wire.
// This is the root container for the entire application.
type Application struct {
	Config          *config.Config
	DB              *gorm.DB
	EmailService    *email.Service
	EventBus        *events.EventBus
	Migrator        *migration.Migrator
	RateLimitStores *ratelimit.Stores
	// Workflows is the durable workflow engine; nil when the database is disabled.
	Workflows *durable.Engine
	// Realtime carries change hints to open event streams. The HTTP server shuts it down.
	Realtime               realtime.Broker
	Starters               *starter.Registry
	AuditRecorder          domain.AuditLogRecorder
	AuditMaintainer        domain.AuditLogMaintainer
	AuthenticationSessions domain.AuthenticationSessionMaintainer
	NotificationPublisher  domain.NotificationPublisher
	NotificationDispatcher domain.NotificationDispatcher
	AssetReader            domain.AssetReader
	AssetMaintainer        domain.AssetMaintainer
	SettingReader          domain.SettingReader
	AppSettingWriter       domain.AppSettingWriter
	UsageReader            domain.UsageReader
	UsageRecorder          domain.UsageRecorder
	UsageConsumer          domain.UsageConsumer
	UsageQuotaWriter       domain.UsageQuotaWriter
	UsageMaintainer        domain.UsageMaintainer
	WebhookPublisher       domain.WebhookPublisher
	WebhookDispatcher      domain.WebhookDispatcher
	WebhookTester          domain.WebhookTester
	WebhookMaintainer      domain.WebhookMaintainer
	OperatorGrants         domain.OperatorGrantStore
	// MFASecretReencrypter and WebhookSecretReencrypter move stored ciphertexts to the current
	// encryption key after a key rotation.
	MFASecretReencrypter     domain.MFASecretReencrypter
	WebhookSecretReencrypter domain.WebhookSecretReencrypter
}
