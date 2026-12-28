package search_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/database/search"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

var (
	docColumns  = search.MustColumns("title", "body")
	docFullText = search.MustFullText("search_vector")
	docAnyText  = search.MustFullText("search_vector", search.WithSubstringFallback(docColumns))
)

// openDocs creates a throwaway table with the SQL the migration helpers return.
func openDocs(t *testing.T) *gorm.DB {
	t.Helper()
	db := testplatform.OpenPostgres(t, nil)
	require.NoError(t, db.Exec(`CREATE TABLE search_docs (id bigserial PRIMARY KEY, title text, body text)`).Error)
	column, err := search.VectorColumnSQL("search_docs", "search_vector", search.DefaultConfig,
		search.WeightedColumn{Column: "title", Weight: 'A'}, search.WeightedColumn{Column: "body", Weight: 'B'})
	require.NoError(t, err)
	require.NoError(t, db.Exec(column).Error)
	index, err := search.VectorIndexSQL("idx_search_docs_vector", "search_docs", "search_vector")
	require.NoError(t, err)
	require.NoError(t, db.Exec(index).Error)
	return db
}

func insertDoc(t *testing.T, db *gorm.DB, title string, body any) {
	t.Helper()
	require.NoError(t, db.Exec(`INSERT INTO search_docs (title, body) VALUES (?, ?)`, title, body).Error)
}

func titles(t *testing.T, db *gorm.DB, where any, order ...any) []string {
	t.Helper()
	query := db.Table("search_docs").Where(where)
	if len(order) > 0 {
		query = query.Select("title, (?) AS search_rank", order[0]).Order("search_rank DESC, id ASC")
	} else {
		query = query.Select("title").Order("id ASC")
	}
	var rows []struct{ Title string }
	require.NoError(t, query.Scan(&rows).Error)
	found := make([]string, len(rows))
	for index, row := range rows {
		found[index] = row.Title
	}
	return found
}

func TestFullTextPostgres(t *testing.T) {
	db := openDocs(t)
	insertDoc(t, db, "Release notes", "The deploy pipeline runs migrations before the rollout.")
	insertDoc(t, db, "Deploy guide", "How to ship a release to production.")
	insertDoc(t, db, "Running locally", "Start the stack with make dev.")
	insertDoc(t, db, "Billing FAQ", "Invoices are sent monthly; refunds take 5 days, 100% guaranteed.")
	insertDoc(t, db, "北京分公司手册", "报销流程与请假制度说明")
	insertDoc(t, db, "Untitled", nil)

	t.Run("finds whole words without stemming, in any case", func(t *testing.T) {
		assert.Equal(t, []string{"Release notes", "Deploy guide"}, titles(t, db, docFullText.Match("DEPLOY")))
		assert.Equal(t, []string{"Release notes"}, titles(t, db, docFullText.Match("runs")))
		assert.Empty(t, titles(t, db, docFullText.Match("run")), "simple config does not stem runs to run")
		assert.Empty(t, titles(t, db, docFullText.Match("deploying")))
		assert.Equal(t, []string{"Release notes"}, titles(t, db, docFullText.Match("the"))[:1], "no stop words")
	})

	t.Run("ranks a title hit above a body hit", func(t *testing.T) {
		assert.Equal(t, []string{"Deploy guide", "Release notes"},
			titles(t, db, docFullText.Match("deploy"), docFullText.Rank("deploy")))
		assert.Equal(t, []string{"Release notes", "Deploy guide"},
			titles(t, db, docFullText.Match("release"), docFullText.Rank("release")))
	})

	t.Run("supports websearch syntax", func(t *testing.T) {
		assert.Equal(t, []string{"Release notes"}, titles(t, db, docFullText.Match(`"deploy pipeline"`)))
		assert.Empty(t, titles(t, db, docFullText.Match(`"pipeline deploy"`)))
		assert.Equal(t, []string{"Deploy guide"}, titles(t, db, docFullText.Match("deploy -pipeline")))
		assert.Equal(t, []string{"Deploy guide", "Running locally"}, titles(t, db, docFullText.Match("ship or stack")))
		assert.Equal(t, []string{"Deploy guide"}, titles(t, db, docFullText.Match("release production")), "terms are ANDed")
	})

	t.Run("malformed input never errors", func(t *testing.T) {
		for _, query := range []string{
			`"`, `"unterminated phrase`, `-`, `--`, `- -`, `()`, `((`, `&`, `|`, `!`, `a & | b`, `:*`, `a:*`, `'`, `''`,
			`\`, `\\`, `%`, `_`, `<->`, `a <-> b`, `or`, `OR or`, `-"`, `"" ""`, `'; DROP TABLE search_docs; --`,
			`deploy & !`, `!!deploy`, `a:b:c`, strings.Repeat(`"`, 99), strings.Repeat("(", 100), "😀", "\u200d",
		} {
			for name, expr := range map[string]search.FullText{"plain": docFullText, "fallback": docAnyText} {
				var ranked []struct{ Rank float64 }
				err := db.Table("search_docs").Where(expr.Match(query)).
					Select("(?) AS rank", expr.Rank(query)).Scan(&ranked).Error
				require.NoError(t, err, "%s %q", name, query)
			}
		}
		var remaining int64
		require.NoError(t, db.Table("search_docs").Count(&remaining).Error)
		assert.EqualValues(t, 6, remaining)
	})

	t.Run("finds Chinese text only through the substring fallback", func(t *testing.T) {
		assert.Empty(t, titles(t, db, docFullText.Match("分公司")), "full-text cannot split unspaced text")
		assert.Equal(t, []string{"北京分公司手册"}, titles(t, db, docAnyText.Match("分公司")))
		assert.Equal(t, []string{"北京分公司手册"}, titles(t, db, docAnyText.Match("请假")))
		assert.Empty(t, titles(t, db, docAnyText.Match("上海")))
		assert.Equal(t, []string{"北京分公司手册"}, titles(t, db, docColumns.Contains("北京")))
	})

	t.Run("fallback keeps ranked full-text hits first", func(t *testing.T) {
		// "deploy" is a word in two rows; "loy" is only a substring, so those rows rank 0 and keep id order.
		assert.Equal(t, []string{"Deploy guide", "Release notes"},
			titles(t, db, docAnyText.Match("deploy"), docAnyText.Rank("deploy")))
		assert.Equal(t, []string{"Release notes", "Deploy guide"},
			titles(t, db, docAnyText.Match("loy"), docAnyText.Rank("loy")))
	})

	t.Run("substring matches special characters literally and ignores case", func(t *testing.T) {
		insertDoc(t, db, `C:\temp\file_1`, "path with a backslash")
		insertDoc(t, db, "C:/temp/fileX1", "path without one")
		insertDoc(t, db, "50% off", "discount")
		for query, wanted := range map[string][]string{
			"%":        {"Billing FAQ", "50% off"},
			"100%":     {"Billing FAQ"},
			"_":        {`C:\temp\file_1`},
			"file_1":   {`C:\temp\file_1`},
			`\`:        {`C:\temp\file_1`},
			`\TEMP\`:   {`C:\temp\file_1`},
			`\\`:       {},
			`\%`:       {},
			"FILEx1":   {"C:/temp/fileX1"},
			"billing ": {"Billing FAQ"},
			"billingf": {},
			"'":        {},
			"untitled": {"Untitled"},
		} {
			found := titles(t, db, docColumns.Contains(query))
			if len(wanted) == 0 {
				assert.Empty(t, found, query)
				continue
			}
			assert.Equal(t, wanted, found, query)
		}
	})

	t.Run("a NULL source column still indexes the others", func(t *testing.T) {
		assert.Equal(t, []string{"Untitled"}, titles(t, db, docFullText.Match("untitled")))
	})

	t.Run("the generated column follows updates", func(t *testing.T) {
		require.NoError(t, db.Exec(`UPDATE search_docs SET body = 'now mentions kubernetes' WHERE title = 'Untitled'`).Error)
		assert.Equal(t, []string{"Untitled"}, titles(t, db, docFullText.Match("kubernetes")))
	})

	t.Run("full-text uses the GIN index", func(t *testing.T) {
		// The table is tiny, so the planner is only asked whether the index is usable.
		plan := explainWithoutSeqScan(t, db, "SELECT id FROM search_docs WHERE (?)", docFullText.Match("deploy"))
		assert.Contains(t, plan, "idx_search_docs_vector")
	})
}

func TestTrigramIndexPostgres(t *testing.T) {
	db := openDocs(t)
	// The test schema is the whole search_path, so the extension lands in it and is dropped with it.
	if err := db.Exec(search.TrigramExtensionSQL).Error; err != nil {
		t.Skipf("pg_trgm is not available on this database (CREATE EXTENSION failed: %v); "+
			"the trigram index is optional, so the substring fallback stays unindexed here", err)
	}
	var schema, extensionSchema string
	require.NoError(t, db.Raw(`SELECT current_schema()`).Scan(&schema).Error)
	require.NoError(t, db.Raw(`SELECT n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace
		WHERE e.extname = 'pg_trgm'`).Scan(&extensionSchema).Error)

	require.NoError(t, db.Exec(`INSERT INTO search_docs (title, body)
		SELECT 'row ' || md5(n::text), md5((n * 7)::text) FROM generate_series(1, 20000) AS n`).Error)
	insertDoc(t, db, "Quarterly Needle_100% report", "x")
	insertDoc(t, db, "季度财务报告汇总", "x")

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		// An extension another schema already owns keeps its operator class there.
		if err := tx.Exec(fmt.Sprintf(`SET LOCAL search_path TO %q, %q`, schema, extensionSchema)).Error; err != nil {
			return err
		}
		for _, column := range []string{"title", "body"} {
			statement, err := search.TrigramIndexSQL("idx_search_docs_"+column+"_trgm", "search_docs", column)
			if err != nil {
				return err
			}
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		return nil
	}))
	require.NoError(t, db.Exec(`ANALYZE search_docs`).Error)

	assert.Equal(t, []string{"Quarterly Needle_100% report"}, titles(t, db, docColumns.Contains("NEEDLE_100%")))
	assert.Empty(t, titles(t, db, docColumns.Contains("needle%100")))
	assert.Equal(t, []string{"季度财务报告汇总"}, titles(t, db, docColumns.Contains("财务报告")))

	plan := explain(t, db, "SELECT id FROM search_docs WHERE (?)", docColumns.Contains("NEEDLE_100%"))
	assert.Contains(t, plan, "idx_search_docs_title_trgm")
	assert.Contains(t, plan, "idx_search_docs_body_trgm")
	assert.NotContains(t, plan, "Seq Scan")

	// Full-text OR substring needs all three indexes at once; check that such a plan exists.
	plan = explainWithoutSeqScan(t, db, "SELECT id FROM search_docs WHERE (?)", docAnyText.Match("needle_100%"))
	assert.Contains(t, plan, "idx_search_docs_vector")
	assert.Contains(t, plan, "idx_search_docs_title_trgm")
	assert.NotContains(t, plan, "Seq Scan")
}

func explain(t *testing.T, db *gorm.DB, sql string, values ...any) string {
	t.Helper()
	var lines []string
	require.NoError(t, db.Raw("EXPLAIN "+sql, values...).Scan(&lines).Error)
	return strings.Join(lines, "\n")
}

func explainWithoutSeqScan(t *testing.T, db *gorm.DB, sql string, values ...any) string {
	t.Helper()
	var plan string
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SET LOCAL enable_seqscan = off`).Error; err != nil {
			return err
		}
		plan = explain(t, tx, sql, values...)
		return nil
	}))
	return plan
}
