// Package keychain stores secrets in the operating system's credential store:
// Keychain on macOS, Credential Manager on Windows, Secret Service on Linux.
package keychain

import (
	"errors"

	"github.com/zalando/go-keyring"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
)

// Store implements domain.SecretStore for one service name.
type Store struct{ service string }

// New returns a store whose entries are grouped under service.
func New(service string) Store { return Store{service: service} }

var _ domain.SecretStore = Store{}

// Get returns the value, or domain.ErrSecretAbsent.
func (s Store) Get(name string) (string, error) {
	value, err := keyring.Get(s.service, name)
	return value, translate(err)
}

// Set creates or replaces the value.
func (s Store) Set(name, value string) error { return translate(keyring.Set(s.service, name, value)) }

// Delete removes the value, or returns domain.ErrSecretAbsent.
func (s Store) Delete(name string) error { return translate(keyring.Delete(s.service, name)) }

func translate(err error) error {
	if errors.Is(err, keyring.ErrNotFound) {
		return domain.ErrSecretAbsent
	}
	return err
}
