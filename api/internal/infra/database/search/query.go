package search

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxQueryLength is the longest normalized query, in characters, NormalizeQuery accepts.
const MaxQueryLength = 100

// ErrInvalidQuery reports a query that is too long, is not valid UTF-8, or holds control characters.
var ErrInvalidQuery = errors.New("search: invalid query")

// NormalizeQuery prepares a user-typed query: it trims the ends, turns every run of whitespace into
// one space, and rejects invalid UTF-8, control characters, and anything longer than
// MaxQueryLength characters. An empty result means "no filter" and is not an error.
func NormalizeQuery(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", ErrInvalidQuery
	}
	var normalized strings.Builder
	normalized.Grow(len(raw))
	length := 0
	pendingSpace := false
	for _, char := range raw {
		if unicode.IsSpace(char) {
			pendingSpace = length > 0
			continue
		}
		// Control characters include NUL, which PostgreSQL text cannot store.
		if unicode.IsControl(char) {
			return "", ErrInvalidQuery
		}
		if pendingSpace {
			normalized.WriteByte(' ')
			length++
			pendingSpace = false
		}
		normalized.WriteRune(char)
		length++
		if length > MaxQueryLength {
			return "", ErrInvalidQuery
		}
	}
	return normalized.String(), nil
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// EscapeLike escapes the LIKE wildcards and the escape character itself, for use with
// `LIKE ? ESCAPE '\'`.
func EscapeLike(value string) string {
	return likeEscaper.Replace(value)
}

// containsPattern returns the bound LIKE pattern that matches value anywhere, case-insensitively
// when compared with LOWER(column).
func containsPattern(value string) string {
	return "%" + EscapeLike(strings.ToLower(value)) + "%"
}
