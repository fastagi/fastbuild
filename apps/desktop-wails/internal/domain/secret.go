package domain

import (
	"errors"
	"regexp"
	"time"
)

// SecretInfo describes a stored secret. It never carries the value.
type SecretInfo struct {
	Name      string
	UpdatedAt time.Time
}

// SecretStore keeps secret values in the operating system's credential store.
type SecretStore interface {
	Get(name string) (string, error)
	Set(name, value string) error
	Delete(name string) error
}

// ErrSecretAbsent is what a SecretStore returns for a name it does not hold.
var ErrSecretAbsent = errors.New("secret is not in the store")

// Secret errors shown to the user.
var (
	ErrSecretNotFound    = &Error{Code: "SECRET.NOT_FOUND", Message: "This secret no longer exists."}
	ErrSecretInvalidName = &Error{Code: "SECRET.INVALID_NAME", Message: "Use 1-64 letters, digits, dots, dashes, or underscores."}
	ErrSecretEmptyValue  = &Error{Code: "SECRET.EMPTY_VALUE", Message: "Enter a value."}
)

var secretName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidateSecretName rejects names that are not portable across credential stores.
func ValidateSecretName(name string) error {
	if !secretName.MatchString(name) {
		return ErrSecretInvalidName
	}
	return nil
}
