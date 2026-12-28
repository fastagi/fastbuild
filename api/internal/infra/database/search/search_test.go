package search

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeQuery(t *testing.T) {
	for name, test := range map[string]struct {
		raw    string
		wanted string
	}{
		"empty":                   {"", ""},
		"only whitespace":         {" \t\n ", ""},
		"trims":                   {"  acme  ", "acme"},
		"collapses inner runs":    {"acme \t\n  corp", "acme corp"},
		"unicode spaces":          {"acme\u00a0\u3000corp", "acme corp"},
		"keeps case and symbols":  {`AcMe 100%_\ "x" -y`, `AcMe 100%_\ "x" -y`},
		"keeps non-ASCII":         {" 北京 分公司 ", "北京 分公司"},
		"keeps zero-width joiner": {"a\u200db", "a\u200db"},
		"exactly at the limit":    {strings.Repeat("好", MaxQueryLength), strings.Repeat("好", MaxQueryLength)},
		"limit counts after trim": {" " + strings.Repeat("a", MaxQueryLength) + " ", strings.Repeat("a", MaxQueryLength)},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := NormalizeQuery(test.raw)
			require.NoError(t, err)
			assert.Equal(t, test.wanted, got)
		})
	}

	for name, raw := range map[string]string{
		"too long":          strings.Repeat("a", MaxQueryLength+1),
		"too long in words": strings.Repeat("a ", MaxQueryLength),
		"NUL":               "ac\x00me",
		"escape":            "ac\x1bme",
		"delete":            "ac\x7fme",
		"C1 control":        "ac\u0085me x\u009fy",
		"invalid UTF-8":     "ac\xffme",
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			got, err := NormalizeQuery(raw)
			require.ErrorIs(t, err, ErrInvalidQuery)
			assert.Empty(t, got)
		})
	}
}

func TestEscapeLike(t *testing.T) {
	assert.Equal(t, "plain", EscapeLike("plain"))
	assert.Equal(t, `100\%`, EscapeLike("100%"))
	assert.Equal(t, `a\_b`, EscapeLike("a_b"))
	assert.Equal(t, `a\\b`, EscapeLike(`a\b`))
	assert.Equal(t, `\\\%\_`, EscapeLike(`\%_`))
	assert.Equal(t, `\\\\\%`, EscapeLike(`\\%`))
	assert.Equal(t, "北京", EscapeLike("北京"))
}

func TestColumnsContainsBindsEveryValue(t *testing.T) {
	expr := MustColumns("users.username", "email").Contains(`Ab%_\'; DROP TABLE users; --`)
	assert.Equal(t, `(LOWER(users.username) LIKE ? ESCAPE '\' OR LOWER(email) LIKE ? ESCAPE '\')`, expr.SQL)
	pattern := `%ab\%\_\\'; drop table users; --%`
	assert.Equal(t, []any{pattern, pattern}, expr.Vars)

	assert.Equal(t, "FALSE", Columns{}.Contains("x").SQL)
}

func TestIdentifierValidation(t *testing.T) {
	for _, name := range []string{"title", "Title", "_x", "a1", "users.email", "search_vector", strings.Repeat("a", 63)} {
		_, err := NewColumns(name)
		assert.NoError(t, err, name)
	}
	for _, name := range []string{
		"", " ", "1a", "a b", "a-b", `"a"`, "a;b", "a)", "a.b.c", ".a", "a.", "a,b", "a--", "a/*", "a'",
		"lower(a)", "a\n", "é", "名", strings.Repeat("a", 64),
	} {
		_, err := NewColumns(name)
		assert.Error(t, err, "%q", name)
		_, err = NewFullText(name)
		assert.Error(t, err, "%q", name)
	}

	_, err := NewColumns()
	require.Error(t, err)
	_, err = NewColumns("ok", "not ok")
	require.Error(t, err)
	assert.Panics(t, func() { MustColumns("a; DROP TABLE users") })
	assert.Panics(t, func() { MustFullText("search_vector", WithConfig("simple'); --")) })

	for _, config := range []string{"", "simple'", "pg_catalog.simple", "a b"} {
		_, err := NewFullText("search_vector", WithConfig(config))
		assert.Error(t, err, "%q", config)
	}
}

func TestColumnsAreCopied(t *testing.T) {
	names := []string{"title", "body"}
	columns := MustColumns(names...)
	names[0] = "x; DROP"
	assert.Contains(t, columns.Contains("q").SQL, "LOWER(title)")
}

func TestFullTextExpressions(t *testing.T) {
	plain := MustFullText("search_vector")
	match := plain.Match(`"a b" -c`)
	assert.Equal(t, "search_vector @@ websearch_to_tsquery('simple', ?)", match.SQL)
	assert.Equal(t, []any{`"a b" -c`}, match.Vars)

	rank := plain.Rank("q")
	assert.Equal(t, "ts_rank_cd(search_vector, websearch_to_tsquery('simple', ?))", rank.SQL)
	assert.Equal(t, []any{"q"}, rank.Vars)

	withFallback := MustFullText("a.search_vector", WithConfig("english"),
		WithSubstringFallback(MustColumns("a.title", "a.body")))
	match = withFallback.Match("50%")
	assert.Equal(t,
		`(a.search_vector @@ websearch_to_tsquery('english', ?) OR `+
			`(LOWER(a.title) LIKE ? ESCAPE '\' OR LOWER(a.body) LIKE ? ESCAPE '\'))`, match.SQL)
	assert.Equal(t, []any{"50%", `%50\%%`, `%50\%%`}, match.Vars)

	assert.Equal(t, "FALSE", FullText{}.Match("q").SQL)
	assert.Equal(t, "0", FullText{}.Rank("q").SQL)
}

// The migration SQL is frozen history: these strings must never change.
func TestMigrationSQLIsFrozen(t *testing.T) {
	column, err := VectorColumnSQL("articles", "search_vector", DefaultConfig,
		WeightedColumn{Column: "title", Weight: 'A'}, WeightedColumn{Column: "body", Weight: 'B'})
	require.NoError(t, err)
	assert.Equal(t, "ALTER TABLE articles ADD COLUMN search_vector tsvector GENERATED ALWAYS AS ("+
		"setweight(to_tsvector('simple', coalesce(title, '')), 'A') || "+
		"setweight(to_tsvector('simple', coalesce(body, '')), 'B')) STORED", column)

	index, err := VectorIndexSQL("idx_articles_search", "articles", "search_vector")
	require.NoError(t, err)
	assert.Equal(t, "CREATE INDEX idx_articles_search ON articles USING gin (search_vector)", index)

	trigram, err := TrigramIndexSQL("idx_articles_title_trgm", "articles", "title")
	require.NoError(t, err)
	assert.Equal(t, "CREATE INDEX idx_articles_title_trgm ON articles USING gin (LOWER(title) gin_trgm_ops)", trigram)

	assert.Equal(t, "CREATE EXTENSION IF NOT EXISTS pg_trgm", TrigramExtensionSQL)
}

func TestMigrationSQLRejectsBadInput(t *testing.T) {
	title := WeightedColumn{Column: "title", Weight: 'A'}
	for name, build := range map[string]func() (string, error){
		"table":          func() (string, error) { return VectorColumnSQL("a; DROP", "v", "simple", title) },
		"qualified":      func() (string, error) { return VectorColumnSQL("public.a", "v", "simple", title) },
		"vector":         func() (string, error) { return VectorColumnSQL("a", "v v", "simple", title) },
		"config":         func() (string, error) { return VectorColumnSQL("a", "v", "simple'", title) },
		"no sources":     func() (string, error) { return VectorColumnSQL("a", "v", "simple") },
		"source column":  func() (string, error) { return VectorColumnSQL("a", "v", "simple", WeightedColumn{"t)", 'A'}) },
		"weight":         func() (string, error) { return VectorColumnSQL("a", "v", "simple", WeightedColumn{"t", 'E'}) },
		"lower weight":   func() (string, error) { return VectorColumnSQL("a", "v", "simple", WeightedColumn{"t", 'a'}) },
		"zero weight":    func() (string, error) { return VectorColumnSQL("a", "v", "simple", WeightedColumn{Column: "t"}) },
		"index name":     func() (string, error) { return VectorIndexSQL("i-x", "a", "v") },
		"index table":    func() (string, error) { return VectorIndexSQL("i", "a b", "v") },
		"index column":   func() (string, error) { return VectorIndexSQL("i", "a", "v)") },
		"trigram index":  func() (string, error) { return TrigramIndexSQL("", "a", "c") },
		"trigram column": func() (string, error) { return TrigramIndexSQL("i", "a", "lower(c)") },
	} {
		sql, err := build()
		require.Error(t, err, name)
		assert.Empty(t, sql, name)
		assert.False(t, errors.Is(err, ErrInvalidQuery), name)
	}
}
