package config

// Loading and startup validation for rotating encryption keys.

import (
	"fmt"
	"strings"
)

const (
	// minEncryptionKeyLength is the minimum length of a current or previous encryption key.
	minEncryptionKeyLength = 32
	// MaxPreviousEncryptionKeys bounds how many retired keys one key ring may keep readable.
	MaxPreviousEncryptionKeys = 8
)

// splitKeyList parses a comma-separated key list. Entries are trimmed; an empty entry is kept so
// validation can reject a stray comma instead of silently accepting a truncated list.
func splitKeyList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	for index := range parts {
		parts[index] = strings.TrimSpace(parts[index])
	}
	return parts
}

// validatePreviousEncryptionKeys checks a previous-key list against its current key. Error messages
// name the variable and the entry position only, never a key value.
func validatePreviousEncryptionKeys(variable, currentVariable, current string, previous []string) error {
	if len(previous) == 0 {
		return nil
	}
	if strings.TrimSpace(current) == "" {
		return fmt.Errorf("%s requires %s to be set", variable, currentVariable)
	}
	if len(previous) > MaxPreviousEncryptionKeys {
		return fmt.Errorf("%s accepts at most %d keys", variable, MaxPreviousEncryptionKeys)
	}
	seen := make(map[string]int, len(previous))
	for index, key := range previous {
		position := index + 1
		if key == "" {
			return fmt.Errorf("%s entry %d is empty; remove the stray comma", variable, position)
		}
		if len(key) < minEncryptionKeyLength {
			return fmt.Errorf("%s entry %d must be at least %d characters", variable, position, minEncryptionKeyLength)
		}
		if key == current {
			return fmt.Errorf("%s entry %d repeats %s", variable, position, currentVariable)
		}
		if first, duplicate := seen[key]; duplicate {
			return fmt.Errorf("%s entry %d repeats entry %d", variable, position, first)
		}
		seen[key] = position
	}
	return nil
}
