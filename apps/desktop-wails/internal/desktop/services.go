package desktop

import (
	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/bootstrap"
)

// services lists what TypeScript can call. The binding generator reads these
// calls statically, so each handler needs its own line. Options go on every
// service because Wails 3.1 ignores the application-wide MarshalError for them.
func services(core *bootstrap.App) []application.Service {
	options := application.ServiceOptions{MarshalError: marshalError(core.Log)}
	return []application.Service{
		application.NewServiceWithOptions(core.Handlers.Secret, options),
		application.NewServiceWithOptions(core.Handlers.Setting, options),
		application.NewServiceWithOptions(core.Handlers.System, options),
		// scaffold:service
	}
}
