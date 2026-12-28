package realtime

import (
	"fmt"

	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/realtime"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/database"
)

// ProvideBroker resolves the configured realtime transport. Without a database there is nothing to
// stream, so the postgres driver becomes the disabled broker.
func ProvideBroker(cfg *config.Config, db *gorm.DB) (realtime.Broker, error) {
	switch cfg.Realtime.Driver {
	case config.RealtimeDriverDisabled:
		return realtime.Disabled{}, nil
	case config.RealtimeDriverMemory:
		return realtime.NewMemory(realtime.WithAfterCommit(database.AfterCommit)), nil
	case "", config.RealtimeDriverPostgres:
	default:
		return nil, fmt.Errorf("REALTIME_DRIVER must be postgres, memory, or disabled")
	}
	if db == nil {
		return realtime.Disabled{}, nil
	}
	dsn := cfg.Realtime.ListenDSN
	if dsn == "" {
		derived, err := database.PostgresDSN(cfg)
		if err != nil {
			return nil, fmt.Errorf("realtime: %w", err)
		}
		dsn = derived
	}
	return NewPostgres(PostgresOptions{DB: db, ListenDSN: dsn, ConnectTimeout: cfg.Database.ConnectTimeout})
}
