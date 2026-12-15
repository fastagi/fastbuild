// Package setting owns the user's preferences.
package setting

import (
	"context"
	"database/sql"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
)

// Service reads and changes preferences.
type Service struct{ repo repository }

// NewService returns a service backed by db.
func NewService(db *sql.DB) *Service { return &Service{repo: repository{db: db}} }

// Get returns the current preferences.
func (s *Service) Get(ctx context.Context) (domain.Settings, error) { return s.repo.load(ctx) }

// Update replaces the preferences.
func (s *Service) Update(ctx context.Context, settings domain.Settings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	return s.repo.save(ctx, settings)
}
