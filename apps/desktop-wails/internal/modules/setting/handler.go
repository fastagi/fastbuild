package setting

import (
	"context"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
)

// Settings is the interface's view of the preferences.
type Settings struct {
	Theme       string `json:"theme"`
	KeepRunning bool   `json:"keep_running"`
}

// Handler exposes preferences to the interface. Every exported method is
// callable from TypeScript.
type Handler struct{ service *Service }

// NewHandler returns a handler for service.
func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// Get returns the current preferences.
func (h *Handler) Get(ctx context.Context) (Settings, error) {
	settings, err := h.service.Get(ctx)
	return Settings{Theme: string(settings.Theme), KeepRunning: settings.KeepRunning}, err
}

// Update replaces the preferences.
func (h *Handler) Update(ctx context.Context, settings Settings) error {
	return h.service.Update(ctx, domain.Settings{
		Theme: domain.Theme(settings.Theme), KeepRunning: settings.KeepRunning,
	})
}
