package search

import (
	"errors"
	"fmt"
	"strings"
)

// TrigramExtensionSQL enables pg_trgm, which TrigramIndexSQL needs. It is optional: managed
// databases may forbid CREATE EXTENSION, and no core migration runs it.
const TrigramExtensionSQL = `CREATE EXTENSION IF NOT EXISTS pg_trgm`

// WeightedColumn is one text column feeding a generated tsvector, with its weight 'A' (highest)
// through 'D'.
type WeightedColumn struct {
	Column string
	Weight rune
}

// The functions below return SQL for versioned migrations. Their output is frozen: migrations are
// history, so a function here never changes what it returns for the same arguments (the unit tests
// pin the exact text). A different shape needs a new function.

// VectorColumnSQL returns the statement that adds a stored, generated, weighted tsvector column.
// PostgreSQL keeps it current on every write, so there is no index to sync.
func VectorColumnSQL(table, vectorColumn, config string, sources ...WeightedColumn) (string, error) {
	if err := validateIdentifier("table", table); err != nil {
		return "", err
	}
	if err := validateIdentifier("column", vectorColumn); err != nil {
		return "", err
	}
	if err := validateIdentifier("configuration", config); err != nil {
		return "", err
	}
	if len(sources) == 0 {
		return "", errors.New("search: at least one source column is required")
	}
	parts := make([]string, len(sources))
	for index, source := range sources {
		if err := validateIdentifier("column", source.Column); err != nil {
			return "", err
		}
		if source.Weight < 'A' || source.Weight > 'D' {
			return "", fmt.Errorf("search: invalid weight %q for column %q", source.Weight, source.Column)
		}
		parts[index] = fmt.Sprintf("setweight(to_tsvector('%s', coalesce(%s, '')), '%c')", config, source.Column, source.Weight)
	}
	return fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s tsvector GENERATED ALWAYS AS (%s) STORED",
		table, vectorColumn, strings.Join(parts, " || ")), nil
}

// VectorIndexSQL returns the statement that creates the GIN index FullText.Match uses.
func VectorIndexSQL(index, table, vectorColumn string) (string, error) {
	if err := validateIdentifiers(index, table, vectorColumn); err != nil {
		return "", err
	}
	return fmt.Sprintf("CREATE INDEX %s ON %s USING gin (%s)", index, table, vectorColumn), nil
}

// TrigramIndexSQL returns the statement that creates a pg_trgm GIN index over LOWER(column), the
// expression Columns.Contains compares, so substring matches of three or more characters can use
// an index. It needs TrigramExtensionSQL to have run.
func TrigramIndexSQL(index, table, column string) (string, error) {
	if err := validateIdentifiers(index, table, column); err != nil {
		return "", err
	}
	return fmt.Sprintf("CREATE INDEX %s ON %s USING gin (LOWER(%s) gin_trgm_ops)", index, table, column), nil
}

func validateIdentifiers(index, table, column string) error {
	if err := validateIdentifier("index", index); err != nil {
		return err
	}
	if err := validateIdentifier("table", table); err != nil {
		return err
	}
	return validateIdentifier("column", column)
}
