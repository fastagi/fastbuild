package secret

import (
	"context"
	"time"
)

// Info describes a secret to the interface.
type Info struct {
	Name      string `json:"name"`
	UpdatedAt string `json:"updated_at"` // RFC 3339
}

// Handler exposes secrets to the interface. Values go in and never come out.
type Handler struct{ service *Service }

// NewHandler returns a handler for service.
func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// List describes every secret.
func (h *Handler) List(ctx context.Context) ([]Info, error) {
	secrets, err := h.service.List(ctx)
	infos := make([]Info, 0, len(secrets))
	for _, secret := range secrets {
		infos = append(infos, Info{Name: secret.Name, UpdatedAt: secret.UpdatedAt.UTC().Format(time.RFC3339)})
	}
	return infos, err
}

// Save creates or replaces a secret.
func (h *Handler) Save(ctx context.Context, name, value string) error {
	return h.service.Save(ctx, name, value)
}

// Delete removes a secret.
func (h *Handler) Delete(ctx context.Context, name string) error { return h.service.Delete(ctx, name) }
