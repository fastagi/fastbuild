package search

import (
	"fmt"
	"regexp"
)

// PostgreSQL truncates identifiers at 63 bytes; longer names are a caller mistake.
const identifierPart = `[A-Za-z_][A-Za-z0-9_]{0,62}`

var (
	plainIdentifier = regexp.MustCompile(`^` + identifierPart + `$`)
	columnReference = regexp.MustCompile(`^` + identifierPart + `(\.` + identifierPart + `)?$`)
)

// validateIdentifier accepts one unquoted SQL identifier such as a table, index, or configuration name.
func validateIdentifier(kind, name string) error {
	if !plainIdentifier.MatchString(name) {
		return fmt.Errorf("search: invalid %s identifier %q", kind, name)
	}
	return nil
}

// validateColumn accepts a column name, optionally qualified by its table (`users.email`).
func validateColumn(name string) error {
	if !columnReference.MatchString(name) {
		return fmt.Errorf("search: invalid column identifier %q", name)
	}
	return nil
}
