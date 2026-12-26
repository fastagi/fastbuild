// Package search builds PostgreSQL text-search predicates for GORM queries.
//
// It covers two cases: an escaped, case-insensitive substring match over a few columns, and a
// full-text match over a generated tsvector column with an optional substring fallback for
// languages written without spaces between words. Every user value is a bound parameter. Column
// and configuration names come from calling code and are checked against a strict identifier
// pattern when the value is built, so a mistake fails at startup instead of reaching SQL.
//
// The package is not a search engine: it does no relevance tuning, talks to no external service,
// and syncs no index. Each module keeps owning its columns, indexes, and migrations. See
// docs/SEARCH.md.
package search
