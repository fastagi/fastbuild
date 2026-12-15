// Package secret owns credentials: names in the database, values in the
// operating system's credential store.
package secret

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
)

// Service manages secrets.
type Service struct {
	repo  repository
	store domain.SecretStore
}

// NewService returns a service that keeps values in store.
func NewService(db *sql.DB, store domain.SecretStore) *Service {
	return &Service{repo: repository{db: db}, store: store}
}

// List describes every secret without reading its value.
func (s *Service) List(ctx context.Context) ([]domain.SecretInfo, error) { return s.repo.list(ctx) }

// Save creates or replaces a secret. If the name cannot be recorded, the store
// goes back to what it held, so no value is left that the app cannot list.
func (s *Service) Save(ctx context.Context, name, value string) error {
	if err := domain.ValidateSecretName(name); err != nil {
		return err
	}
	if value == "" {
		return domain.ErrSecretEmptyValue
	}
	previous, err := s.store.Get(name)
	existed := err == nil
	if err != nil && !errors.Is(err, domain.ErrSecretAbsent) {
		return fmt.Errorf("read the credential store: %w", err)
	}
	if err := s.store.Set(name, value); err != nil {
		return fmt.Errorf("write the credential store: %w", err)
	}
	if err := s.repo.upsert(ctx, domain.SecretInfo{Name: name, UpdatedAt: time.Now()}); err != nil {
		if existed {
			return errors.Join(err, s.store.Set(name, previous))
		}
		return errors.Join(err, s.store.Delete(name))
	}
	return nil
}

// Delete removes a secret. Deleting one that is already gone succeeds.
func (s *Service) Delete(ctx context.Context, name string) error {
	if err := s.store.Delete(name); err != nil && !errors.Is(err, domain.ErrSecretAbsent) {
		return fmt.Errorf("delete from the credential store: %w", err)
	}
	return s.repo.delete(ctx, name)
}

// Value returns a secret for use inside Go. The handler deliberately does not
// expose it: the interface never receives a stored value.
func (s *Service) Value(name string) (string, error) {
	value, err := s.store.Get(name)
	if errors.Is(err, domain.ErrSecretAbsent) {
		return "", domain.ErrSecretNotFound
	}
	return value, err
}
