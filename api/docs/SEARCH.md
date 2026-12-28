# Search

`internal/infra/database/search` builds PostgreSQL text-search predicates for GORM queries, so a
module does not hand-write `LIKE` escaping or `tsquery` SQL. It is a helper, not a subsystem: each
module still owns its columns, indexes, migrations, ordering, and pagination.

## What It Is Not

- **Not a search engine.** There is no Elasticsearch, Meilisearch, or other external service, and
  no engine abstraction to plug one in.
- **No relevance tuning.** Ranking is `ts_rank_cd` over the weights stored in the column. There are
  no synonyms, typo tolerance, stemming profiles, or boosts.
- **No index sync.** The `tsvector` is a generated column, so PostgreSQL updates it in the same
  statement that writes the row. There is no indexing job, queue, or reindex command.

## Choosing A Mode

| Need | Use | Index |
|---|---|---|
| Filter a list by a short field (name, email, slug) | `Columns.Contains` | None by default; optional trigram index |
| Rank documents by words in longer text | `FullText.Match` + `FullText.Rank` | GIN on the `tsvector` column |
| Ranked search that must also find Chinese or Japanese text | `FullText` with `WithSubstringFallback` | GIN on the `tsvector`; optional trigram index for the fallback |

Substring search finds the query anywhere in a column, case-insensitively, and treats `%`, `_`, and
`\` as ordinary characters. Without a trigram index it scans the rows the other filters leave, which
is fine for an operator list of a few thousand rows and wrong for a large table.

Full-text search matches whole words. The default `simple` configuration lowercases and splits on
word boundaries only: no stemming (`run` does not find `runs`) and no stop words. Queries use
`websearch_to_tsquery`, so users can type `"quoted phrase"`, `a or b`, and `-exclude`; malformed
input never raises an error, it just matches less.

## Query Input

Normalize what the user typed before searching:

```go
query, err := search.NormalizeQuery(raw) // trims, collapses whitespace, rejects control characters
if err != nil {                          // search.ErrInvalidQuery: map it to the module's 400 error
    return domain.ErrInvalidInput
}
if query == "" {
    // no filter
}
```

`NormalizeQuery` caps the result at `search.MaxQueryLength` (100) characters. Every user value the
package emits is a bound parameter. Column, index, table, and configuration names are checked
against a strict identifier pattern (`name` or `table.name`, ASCII letters, digits, underscore);
they must be constants in code and never come from a request.

## Substring Search

```go
var userSearchColumns = search.MustColumns("users.username", "users.email")

query = query.Where(userSearchColumns.Contains(filter.Query))
```

`MustColumns` panics on an invalid name, so declare it at package level and a typo fails at startup.
`Contains` renders `(LOWER(col) LIKE ? ESCAPE '\' OR ...)` and binds the lowercased, escaped
pattern. The operator user list and the operator organization list use it.

## Full-Text Search

Declare the search once, then filter and rank:

```go
var articleSearch = search.MustFullText("search_vector",
    search.WithSubstringFallback(search.MustColumns("title", "body")))

err := db.Table("articles").
    Select("id, title, (?) AS search_rank", articleSearch.Rank(query)).
    Where("organization_id = ?", organizationID).
    Where(articleSearch.Match(query)).
    Order("search_rank DESC, id DESC").
    Limit(limit).
    Scan(&rows).Error
```

Both expressions also bind to a `?` in `db.Raw`. A row matched only by the substring fallback ranks
0, so it sorts after every full-text hit; always add a stable second sort column.

### Languages Without Spaces

PostgreSQL's built-in parsers split text on spaces and punctuation, so a run of Chinese or Japanese
characters becomes one long token and a query for part of it finds nothing. `WithSubstringFallback`
ORs a substring match over the given columns into `Match`, which finds such text. Leave it out when
the content is known to be space-delimited: the fallback cannot use the `tsvector` index.

## Migrations

The helper never creates schema. A module adds the column and index in its own versioned migration,
either with the plain SQL below or with the functions that return exactly this SQL
(`VectorColumnSQL`, `VectorIndexSQL`, `TrigramIndexSQL`). Their output is frozen and pinned by unit
tests, so calling them from a migration keeps the migration stable history.

```sql
ALTER TABLE articles ADD COLUMN search_vector tsvector GENERATED ALWAYS AS (
    setweight(to_tsvector('simple', coalesce(title, '')), 'A') ||
    setweight(to_tsvector('simple', coalesce(body, '')), 'B')
) STORED;

CREATE INDEX idx_articles_search ON articles USING gin (search_vector);
```

Weights run from `A` (highest) to `D`. Exclude the generated column from `SELECT *`-style reads and
from inserts: list the real columns explicitly. Adding a stored generated column rewrites the table
under an exclusive lock; on a large live table, plan it like any other rewrite. Build the index with
`CREATE INDEX CONCURRENTLY` in a non-transactional migration when the table is already large.

### Optional Trigram Index

`pg_trgm` lets the substring predicate use an index:

```sql
CREATE EXTENSION IF NOT EXISTS pg_trgm;  -- search.TrigramExtensionSQL
CREATE INDEX idx_articles_title_trgm ON articles USING gin (LOWER(title) gin_trgm_ops);
```

The index is over `LOWER(column)` because that is the expression `Contains` compares. Create one
per searched column.

This is optional and **no core migration requires it**:

- `CREATE EXTENSION` needs a privilege that some managed PostgreSQL services withhold or limit to
  an allow-list. A migration that runs it fails there, so only a project that controls its database
  should add it, in its own migration.
- A trigram index is large (often larger than the column) and slows writes to that column.
- It helps queries of three or more characters. Shorter queries still scan.
- Trigram extraction follows the database's character classification. In a database created with
  the `C` locale, non-ASCII characters are not treated as letters, so the index stays correct but
  does not narrow Chinese or Japanese queries. Check `EXPLAIN` on real data before relying on it.

Without the extension everything still works; the substring predicate is just unindexed.

## Testing

Unit tests in the package cover normalization, escaping, identifier validation, and the frozen
migration SQL. `search_postgres_test.go` runs the predicates against a throwaway table in an
isolated schema (`FASTBUILD_TEST_POSTGRES_DSN`, see [DATABASE.md](DATABASE.md)); the trigram test
skips with a message when the database refuses `CREATE EXTENSION pg_trgm`.
