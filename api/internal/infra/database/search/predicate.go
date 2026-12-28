package search

import (
	"errors"
	"strings"

	"gorm.io/gorm/clause"
)

// DefaultConfig is the language-neutral text search configuration: it lowercases and splits on
// word boundaries, with no stemming and no stop words.
const DefaultConfig = "simple"

// Columns is a validated list of text columns to match a substring against.
type Columns struct {
	names []string
}

// NewColumns validates column names, each optionally qualified by its table. Names must come from
// code, never from a request.
func NewColumns(names ...string) (Columns, error) {
	if len(names) == 0 {
		return Columns{}, errors.New("search: at least one column is required")
	}
	for _, name := range names {
		if err := validateColumn(name); err != nil {
			return Columns{}, err
		}
	}
	return Columns{names: append([]string(nil), names...)}, nil
}

// MustColumns is NewColumns for package-level declarations; it panics on an invalid name.
func MustColumns(names ...string) Columns {
	columns, err := NewColumns(names...)
	if err != nil {
		panic(err)
	}
	return columns
}

// Contains matches rows where any column holds query as a case-insensitive substring. LIKE
// wildcards in query match literally. Pass it to gorm's Where, or bind it to a `?` in raw SQL.
// The zero Columns matches nothing.
func (c Columns) Contains(query string) clause.Expr {
	if len(c.names) == 0 {
		return clause.Expr{SQL: "FALSE"}
	}
	pattern := containsPattern(query)
	var sql strings.Builder
	vars := make([]any, 0, len(c.names))
	sql.WriteByte('(')
	for index, name := range c.names {
		if index > 0 {
			sql.WriteString(" OR ")
		}
		sql.WriteString("LOWER(" + name + `) LIKE ? ESCAPE '\'`)
		vars = append(vars, pattern)
	}
	sql.WriteByte(')')
	return clause.Expr{SQL: sql.String(), Vars: vars}
}

// FullText matches a tsvector column with websearch_to_tsquery, which accepts quoted phrases,
// `or`, and `-exclude`, and never fails on malformed input.
type FullText struct {
	vector   string
	config   string
	fallback Columns
}

// FullTextOption adjusts a FullText.
type FullTextOption func(*FullText)

// WithConfig selects a text search configuration other than DefaultConfig. It must be the one the
// tsvector column was generated with.
func WithConfig(config string) FullTextOption {
	return func(f *FullText) { f.config = config }
}

// WithSubstringFallback also matches rows where one of columns holds the query as a substring.
// Word-based full-text search cannot split Chinese or Japanese text, so those languages need it.
func WithSubstringFallback(columns Columns) FullTextOption {
	return func(f *FullText) { f.fallback = columns }
}

// NewFullText validates the tsvector column and the configuration name.
func NewFullText(vectorColumn string, options ...FullTextOption) (FullText, error) {
	fullText := FullText{vector: vectorColumn, config: DefaultConfig}
	for _, option := range options {
		option(&fullText)
	}
	if err := validateColumn(fullText.vector); err != nil {
		return FullText{}, err
	}
	if err := validateIdentifier("configuration", fullText.config); err != nil {
		return FullText{}, err
	}
	return fullText, nil
}

// MustFullText is NewFullText for package-level declarations; it panics on an invalid name.
func MustFullText(vectorColumn string, options ...FullTextOption) FullText {
	fullText, err := NewFullText(vectorColumn, options...)
	if err != nil {
		panic(err)
	}
	return fullText
}

func (f FullText) tsquery() string {
	return "websearch_to_tsquery('" + f.config + "', ?)"
}

// Match matches rows whose tsvector satisfies query, or, with a fallback, whose fallback columns
// hold query as a substring. The zero FullText matches nothing.
func (f FullText) Match(query string) clause.Expr {
	if f.vector == "" {
		return clause.Expr{SQL: "FALSE"}
	}
	match := f.vector + " @@ " + f.tsquery()
	if len(f.fallback.names) == 0 {
		return clause.Expr{SQL: match, Vars: []any{query}}
	}
	fallback := f.fallback.Contains(query)
	return clause.Expr{
		SQL:  "(" + match + " OR " + fallback.SQL + ")",
		Vars: append([]any{query}, fallback.Vars...),
	}
}

// Rank is the ts_rank_cd relevance of a row for query; higher is better. A row matched only by the
// substring fallback ranks 0, so order by rank first and a stable column second.
func (f FullText) Rank(query string) clause.Expr {
	if f.vector == "" {
		return clause.Expr{SQL: "0"}
	}
	return clause.Expr{SQL: "ts_rank_cd(" + f.vector + ", " + f.tsquery() + ")", Vars: []any{query}}
}
