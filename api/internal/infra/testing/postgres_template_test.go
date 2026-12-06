package testing

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/url"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

// TestMain releases the templates and maintenance pools these tests create through
// the package-level helpers, the same way a consuming test package does.
func TestMain(m *testing.M) {
	os.Exit(RunWithPostgresCleanup(m))
}

func openTemplateTestDatabase(tb testing.TB, parsed *url.URL, name string) *gorm.DB {
	tb.Helper()
	target := *parsed
	target.Path = "/" + name
	db := openPostgres(tb, target.String(), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	tb.Cleanup(func() { closePostgres(tb, db) })
	return db
}

// seededTemplateBuilder creates one table with one seeded row and closes its pool.
func seededTemplateBuilder(parsed *url.URL, builds *atomic.Int64) PostgresTemplateBuilder {
	return func(database config.DatabaseConfig) error {
		builds.Add(1)
		target := *parsed
		target.Path = "/" + database.Name
		db, err := openPostgresPool(target.String(), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		if err != nil {
			return err
		}
		sqlDB, err := db.DB()
		if err != nil {
			return err
		}
		buildErr := db.Exec(`CREATE TABLE items (name text PRIMARY KEY); INSERT INTO items VALUES ('seeded')`).Error
		return errors.Join(buildErr, sqlDB.Close())
	}
}

func postgresDatabaseExists(tb testing.TB, admin *gorm.DB, name string) bool {
	tb.Helper()
	var count int64
	if err := admin.Raw(`SELECT count(*) FROM pg_database WHERE datname = ?`, name).Scan(&count).Error; err != nil {
		tb.Fatalf("look up database %s: %v", name, err)
	}
	return count > 0
}

func postgresSchemaExists(tb testing.TB, admin *gorm.DB, name string) bool {
	tb.Helper()
	var count int64
	if err := admin.Raw(`SELECT count(*) FROM pg_namespace WHERE nspname = ?`, name).Scan(&count).Error; err != nil {
		tb.Fatalf("look up schema %s: %v", name, err)
	}
	return count > 0
}

func itemNames(tb testing.TB, db *gorm.DB) []string {
	tb.Helper()
	var names []string
	if err := db.Raw(`SELECT name FROM items ORDER BY name`).Scan(&names).Error; err != nil {
		tb.Fatalf("read items: %v", err)
	}
	return names
}

func TestPostgresTemplateKeyIgnoresOrderAndDuplicates(t *testing.T) {
	if got := PostgresTemplateKey("webhook", "organization", "webhook"); got != "organization,webhook" {
		t.Fatalf("unexpected key %q", got)
	}
	if PostgresTemplateKey() != "" {
		t.Fatalf("an empty selection must produce the empty key")
	}
	parts := []string{"b", "a"}
	_ = PostgresTemplateKey(parts...)
	if !slices.Equal(parts, []string{"b", "a"}) {
		t.Fatalf("the caller's slice must not be reordered")
	}
}

func TestPostgresTemplateIsBuiltOnceUnderConcurrentFirstUse(t *testing.T) {
	parsed := testPostgresURL(t)
	registry := newPostgresTemplates()
	t.Cleanup(func() {
		if err := registry.cleanup(); err != nil {
			t.Errorf("clean up templates: %v", err)
		}
	})

	var builds atomic.Int64
	slowBuilder := func(database config.DatabaseConfig) error {
		time.Sleep(100 * time.Millisecond)
		return seededTemplateBuilder(parsed, &builds)(database)
	}

	const callers = 16
	names := make([]string, callers)
	failures := make([]error, callers)
	var group sync.WaitGroup
	for i := range callers {
		group.Add(1)
		go func() {
			defer group.Done()
			names[i], failures[i] = registry.resolve(parsed, "shared", slowBuilder)
		}()
	}
	group.Wait()

	for i := range callers {
		if failures[i] != nil {
			t.Fatalf("caller %d: %v", i, failures[i])
		}
		if names[i] != names[0] || names[i] == "" {
			t.Fatalf("caller %d got template %q, want %q", i, names[i], names[0])
		}
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("template was built %d times, want exactly once", got)
	}

	other, err := registry.resolve(parsed, "other", seededTemplateBuilder(parsed, &builds))
	if err != nil {
		t.Fatalf("resolve second key: %v", err)
	}
	if other == names[0] {
		t.Fatalf("distinct keys must not share a template")
	}
	if got := builds.Load(); got != 2 {
		t.Fatalf("a distinct key must build its own template, builds = %d", got)
	}
}

func TestPostgresTemplateClonesAreIndependent(t *testing.T) {
	parsed := testPostgresURL(t)
	var builds atomic.Int64
	key := t.Name()
	build := seededTemplateBuilder(parsed, &builds)

	first := openTemplateTestDatabase(t, parsed, CreatePostgresDatabaseFromTemplate(t, key, build).Name)
	second := openTemplateTestDatabase(t, parsed, CreatePostgresDatabaseFromTemplate(t, key, build).Name)

	if err := first.Exec(`INSERT INTO items VALUES ('only-in-first')`).Error; err != nil {
		t.Fatalf("write to first clone: %v", err)
	}
	if err := first.Exec(`CREATE TABLE first_only (id integer)`).Error; err != nil {
		t.Fatalf("change first clone schema: %v", err)
	}

	if got := itemNames(t, first); !slices.Equal(got, []string{"only-in-first", "seeded"}) {
		t.Fatalf("first clone rows = %v", got)
	}
	if got := itemNames(t, second); !slices.Equal(got, []string{"seeded"}) {
		t.Fatalf("second clone must keep only the seeded row, got %v", got)
	}
	var leaked int64
	if err := second.Raw(`SELECT count(*) FROM pg_tables WHERE tablename = 'first_only'`).Scan(&leaked).Error; err != nil {
		t.Fatalf("inspect second clone: %v", err)
	}
	if leaked != 0 {
		t.Fatalf("a table created in one clone is visible in another")
	}

	// A clone taken after another clone was written still starts from the template.
	third := openTemplateTestDatabase(t, parsed, CreatePostgresDatabaseFromTemplate(t, key, build).Name)
	if got := itemNames(t, third); !slices.Equal(got, []string{"seeded"}) {
		t.Fatalf("later clone rows = %v", got)
	}
	// Zero when an earlier run in this process (-count) already built the template.
	if got := builds.Load(); got > 1 {
		t.Fatalf("template was built %d times, want at most once", got)
	}
}

func TestPostgresTemplateBuildFailureReachesEveryCaller(t *testing.T) {
	parsed := testPostgresURL(t)
	admin := postgresAdminFor(t, parsed)
	registry := newPostgresTemplates()
	t.Cleanup(func() { _ = registry.cleanup() })

	boom := errors.New("migration 0007 failed")
	var builds atomic.Int64
	var templateName atomic.Value
	failing := func(database config.DatabaseConfig) error {
		builds.Add(1)
		templateName.Store(database.Name)
		time.Sleep(50 * time.Millisecond)
		return boom
	}

	const callers = 8
	failures := make([]error, callers)
	var group sync.WaitGroup
	for i := range callers {
		group.Add(1)
		go func() {
			defer group.Done()
			_, failures[i] = registry.resolve(parsed, "broken", failing)
		}()
	}
	group.Wait()
	_, late := registry.resolve(parsed, "broken", failing)

	for i, err := range append(failures, late) {
		if !errors.Is(err, boom) {
			t.Fatalf("caller %d got %v, want the builder's own error", i, err)
		}
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("failing builder ran %d times, want exactly once", got)
	}
	if postgresDatabaseExists(t, admin, templateName.Load().(string)) {
		t.Fatalf("a failed build left its template database behind")
	}
}

func TestPostgresTemplateBuilderThatNeverReturnsFailsLaterCallers(t *testing.T) {
	parsed := testPostgresURL(t)
	admin := postgresAdminFor(t, parsed)
	registry := newPostgresTemplates()
	t.Cleanup(func() { _ = registry.cleanup() })

	var templateName atomic.Value
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		// Mirrors a builder that calls t.Fatal: the goroutine ends inside the build.
		_, _ = registry.resolve(parsed, "exits", func(database config.DatabaseConfig) error {
			templateName.Store(database.Name)
			runtime.Goexit()
			return nil
		})
	}()
	<-exited

	resolved := make(chan error, 1)
	go func() {
		_, err := registry.resolve(parsed, "exits", func(config.DatabaseConfig) error { return nil })
		resolved <- err
	}()
	select {
	case err := <-resolved:
		if !errors.Is(err, errPostgresTemplateBuilderDidNotReturn) {
			t.Fatalf("later caller got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("later caller hung after the builder never returned")
	}
	if postgresDatabaseExists(t, admin, templateName.Load().(string)) {
		t.Fatalf("an abandoned build left its template database behind")
	}
}

func TestPostgresTemplateIsCloneableWhenTheBuilderLeaksItsPool(t *testing.T) {
	parsed := testPostgresURL(t)
	registry := newPostgresTemplates()
	t.Cleanup(func() { _ = registry.cleanup() })

	template, err := registry.resolve(parsed, "leaky", func(database config.DatabaseConfig) error {
		target := *parsed
		target.Path = "/" + database.Name
		db, err := openPostgresPool(target.String(), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		if err != nil {
			return err
		}
		t.Cleanup(func() {
			if sqlDB, dbErr := db.DB(); dbErr == nil {
				_ = sqlDB.Close()
			}
		})
		return db.Exec(`CREATE TABLE items (name text PRIMARY KEY); INSERT INTO items VALUES ('seeded')`).Error
	})
	if err != nil {
		t.Fatalf("resolve template: %v", err)
	}

	clone := openTemplateTestDatabase(t, parsed, createPostgresDatabase(t, parsed, template).Name)
	if got := itemNames(t, clone); !slices.Equal(got, []string{"seeded"}) {
		t.Fatalf("clone rows = %v", got)
	}
}

func TestPostgresTemplateCleanupLeavesNothingBehind(t *testing.T) {
	parsed := testPostgresURL(t)
	admin := postgresAdminFor(t, parsed)
	registry := newPostgresTemplates()
	var builds atomic.Int64
	build := seededTemplateBuilder(parsed, &builds)

	first, err := registry.resolve(parsed, "first", build)
	if err != nil {
		t.Fatalf("resolve first: %v", err)
	}
	second, err := registry.resolve(parsed, "second", build)
	if err != nil {
		t.Fatalf("resolve second: %v", err)
	}

	var cloneName string
	t.Run("clone", func(t *testing.T) {
		cloneName = createPostgresDatabase(t, parsed, first).Name
		clone := openTemplateTestDatabase(t, parsed, cloneName)
		if got := itemNames(t, clone); !slices.Equal(got, []string{"seeded"}) {
			t.Fatalf("clone rows = %v", got)
		}
	})
	if postgresDatabaseExists(t, admin, cloneName) {
		t.Fatalf("the per-test clone %s survived its test", cloneName)
	}
	if !postgresDatabaseExists(t, admin, first) || !postgresDatabaseExists(t, admin, second) {
		t.Fatalf("templates must outlive individual tests")
	}

	if dropErr := registry.cleanup(); dropErr != nil {
		t.Fatalf("clean up templates: %v", dropErr)
	}
	for _, name := range []string{first, second} {
		if postgresDatabaseExists(t, admin, name) {
			t.Fatalf("template %s survived cleanup", name)
		}
	}
	if dropErr := registry.cleanup(); dropErr != nil {
		t.Fatalf("a second cleanup must be a no-op: %v", dropErr)
	}

	rebuilt, err := registry.resolve(parsed, "first", build)
	if err != nil {
		t.Fatalf("resolve after cleanup: %v", err)
	}
	if rebuilt == first || !postgresDatabaseExists(t, admin, rebuilt) {
		t.Fatalf("a key used after cleanup must get a freshly built template")
	}
	if err := registry.cleanup(); err != nil {
		t.Fatalf("clean up rebuilt template: %v", err)
	}
	if postgresDatabaseExists(t, admin, rebuilt) {
		t.Fatalf("rebuilt template %s survived cleanup", rebuilt)
	}
}

func TestStalePostgresResourcesSelectsOnlyOldHelperOwnedNames(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	old := now.Add(-2 * time.Hour).UnixNano()
	fresh := now.Add(-59 * time.Minute).UnixNano()
	future := now.Add(time.Hour).UnixNano()
	const self, other = 4242, 5151

	staleDatabase := fmt.Sprintf("fastbuild_database_%d_%d_1", other, old)
	staleTemplate := fmt.Sprintf("fastbuild_template_%d_%d_2", other, old)
	dsnDatabase := fmt.Sprintf("fastbuild_database_%d_%d_3", other, old)
	databases := []string{
		staleDatabase,
		staleTemplate,
		dsnDatabase,
		fmt.Sprintf("fastbuild_database_%d_%d_4", other, fresh),
		fmt.Sprintf("fastbuild_database_%d_%d_5", other, future),
		fmt.Sprintf("fastbuild_database_%d_%d_6", self, old),
		// A schema-kind name can never be dropped as a database.
		fmt.Sprintf("fastbuild_schema_%d_%d_7", other, old),
		"fastbuild_test",
		"fastbuild",
		"fastbuild_production",
		fmt.Sprintf("fastbuild_database_%d_%d", other, old),
		fmt.Sprintf("fastbuild_database_%d_%d_8_copy", other, old),
		fmt.Sprintf("fastbuild_other_%d_%d_9", other, old),
		fmt.Sprintf("myapp_fastbuild_database_%d_%d_10", other, old),
		fmt.Sprintf("fastbuild_database_x%d_%d_11", other, old),
		"fastbuild_database_99999999999999999999_1_1",
		"postgres",
	}
	got := stalePostgresResources(databases, false, dsnDatabase, self, now, time.Hour)
	var names []string
	for _, resource := range got {
		names = append(names, resource.name)
		if resource.pid != other {
			t.Fatalf("resource %s parsed pid %d", resource.name, resource.pid)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{staleDatabase, staleTemplate}) {
		t.Fatalf("stale databases = %v", names)
	}

	staleSchema := fmt.Sprintf("fastbuild_schema_%d_%d_1", other, old)
	schemas := []string{
		staleSchema,
		fmt.Sprintf("fastbuild_schema_%d_%d_2", other, fresh),
		fmt.Sprintf("fastbuild_schema_%d_%d_3", self, old),
		// A database-kind name can never be dropped as a schema.
		fmt.Sprintf("fastbuild_database_%d_%d_4", other, old),
		"fastbuild_schema_migrations",
		"public",
	}
	gotSchemas := stalePostgresResources(schemas, true, dsnDatabase, self, now, time.Hour)
	if len(gotSchemas) != 1 || gotSchemas[0].name != staleSchema {
		t.Fatalf("stale schemas = %v", gotSchemas)
	}
}

func TestPostgresAdminHoldsTheLivenessLockForThisProcess(t *testing.T) {
	parsed := testPostgresURL(t)
	admin := postgresAdminFor(t, parsed)
	var free bool
	if err := admin.Raw(
		`SELECT pg_try_advisory_xact_lock(?::integer, ?::integer)`, postgresLivenessLockClass, os.Getpid(),
	).Scan(&free).Error; err != nil {
		t.Fatalf("probe liveness lock: %v", err)
	}
	if free {
		t.Fatalf("this process does not hold its liveness lock, so a reaper could drop its resources")
	}
}

func TestReapStalePostgresResources(t *testing.T) {
	parsed := testPostgresURL(t)
	admin := postgresAdminFor(t, parsed)
	pool, err := admin.DB()
	if err != nil {
		t.Fatalf("resolve admin pool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dsnDatabase := parsed.Path[1:]

	// Pids no real process can have, so no live run holds their liveness lock.
	random := rand.New(rand.NewSource(time.Now().UnixNano()))
	fakePID := func() int { return 1_900_000_000 + random.Intn(100_000_000) }
	deadPID, lockedPID, connectedPID := fakePID(), fakePID(), fakePID()
	old := time.Now().Add(-2 * time.Hour).UnixNano()
	fresh := time.Now().UnixNano()
	name := func(kind string, pid int, nanos int64, sequence int) string {
		return fmt.Sprintf("fastbuild_%s_%d_%d_%d", kind, pid, nanos, sequence)
	}

	staleDatabase := name(postgresKindDatabase, deadPID, old, 1)
	staleTemplate := name(postgresKindTemplate, deadPID, old, 2)
	staleSchema := name(postgresKindSchema, deadPID, old, 3)
	freshDatabase := name(postgresKindDatabase, deadPID, fresh, 4)
	freshSchema := name(postgresKindSchema, deadPID, fresh, 5)
	ownDatabase := name(postgresKindDatabase, os.Getpid(), old, 6)
	foreignDatabase := fmt.Sprintf("fastbuild_other_%d_%d_7", deadPID, old)
	foreignSchema := fmt.Sprintf("fastbuild_schema_%d_%d_8_keep", deadPID, old)
	lockedDatabase := name(postgresKindDatabase, lockedPID, old, 9)
	lockedSchema := name(postgresKindSchema, lockedPID, old, 10)
	connectedDatabase := name(postgresKindDatabase, connectedPID, old, 11)

	databases := []string{
		staleDatabase, staleTemplate, freshDatabase, ownDatabase, foreignDatabase, lockedDatabase, connectedDatabase,
	}
	schemas := []string{staleSchema, freshSchema, foreignSchema, lockedSchema}
	t.Cleanup(func() {
		for _, database := range databases {
			if dropErr := admin.Exec(`DROP DATABASE IF EXISTS "` + database + `" WITH (FORCE)`).Error; dropErr != nil {
				t.Errorf("drop %s: %v", database, dropErr)
			}
		}
		for _, schema := range schemas {
			if dropErr := admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error; dropErr != nil {
				t.Errorf("drop %s: %v", schema, dropErr)
			}
		}
	})
	// One session plays the runs that own these resources. While it holds a pid's
	// liveness lock no reaper touches that pid, including reapers that other test
	// processes run concurrently against this server while the fixtures are built.
	liveRun, err := holdPostgresLiveness(ctx, pool, lockedPID)
	if err != nil {
		t.Fatalf("hold liveness lock: %v", err)
	}
	t.Cleanup(func() {
		// Session locks outlive the handle, which only returns to the shared pool.
		_, _ = liveRun.ExecContext(context.Background(), `SELECT pg_advisory_unlock_all()`)
		_ = liveRun.Close()
	})
	setLiveness := func(function string, pid int) {
		t.Helper()
		if _, err := liveRun.ExecContext(
			ctx, `SELECT `+function+`($1::integer, $2::integer)`, postgresLivenessLockClass, pid,
		); err != nil {
			t.Fatalf("%s(%d): %v", function, pid, err)
		}
	}
	endRun := func(pid int) {
		t.Helper()
		setLiveness("pg_advisory_unlock_shared", pid)
	}
	setLiveness("pg_advisory_lock_shared", deadPID)

	for _, database := range databases {
		if err := admin.Exec(`CREATE DATABASE "` + database + `"`).Error; err != nil {
			t.Fatalf("create %s: %v", database, err)
		}
	}
	for _, schema := range schemas {
		if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
			t.Fatalf("create %s: %v", schema, err)
		}
		if err := admin.Exec(`CREATE TABLE "` + schema + `".items (id integer)`).Error; err != nil {
			t.Fatalf("fill %s: %v", schema, err)
		}
	}
	// A sealed template refuses connections, exactly like one a killed run left.
	if err := sealPostgresTemplate(admin, staleTemplate); err != nil {
		t.Fatalf("seal stale template: %v", err)
	}
	target := *parsed
	target.Path = "/" + connectedDatabase
	connected := openPostgres(t, target.String(), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	t.Cleanup(func() { closePostgres(t, connected) })

	// The run behind deadPID dies; the one behind lockedPID is still going.
	endRun(deadPID)

	// Errors are ignored here and below: a reaper in another test process may drop
	// the same dead database at the same moment, which is not a failure.
	dropped, _ := reapStalePostgresResources(ctx, pool, dsnDatabase, os.Getpid(), time.Now(), time.Hour)
	// It may also report genuinely stale leftovers of other runs on a shared server.
	protected := []string{
		freshDatabase, freshSchema, ownDatabase, foreignDatabase, foreignSchema,
		lockedDatabase, lockedSchema, connectedDatabase, dsnDatabase,
	}
	for _, name := range dropped {
		if slices.Contains(protected, name) {
			t.Fatalf("reaper reported dropping %s", name)
		}
	}

	// Another test process may be reaping the same dead resources at this moment,
	// so assert on what ends up existing rather than on which reaper dropped it.
	expectGone := func(databases []string, schemas []string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			var remaining []string
			for _, database := range databases {
				if postgresDatabaseExists(t, admin, database) {
					remaining = append(remaining, database)
				}
			}
			for _, schema := range schemas {
				if postgresSchemaExists(t, admin, schema) {
					remaining = append(remaining, schema)
				}
			}
			if len(remaining) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("stale resources were not reaped: %v", remaining)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	expectKept := func(databases []string, schemas []string) {
		t.Helper()
		for _, database := range databases {
			if !postgresDatabaseExists(t, admin, database) {
				t.Fatalf("reaper dropped %s, which it must never touch", database)
			}
		}
		for _, schema := range schemas {
			if !postgresSchemaExists(t, admin, schema) {
				t.Fatalf("reaper dropped %s, which it must never touch", schema)
			}
		}
	}
	expectGone([]string{staleDatabase, staleTemplate}, []string{staleSchema})
	expectKept(
		[]string{freshDatabase, ownDatabase, foreignDatabase, lockedDatabase, connectedDatabase, dsnDatabase},
		[]string{freshSchema, foreignSchema, lockedSchema},
	)

	// Once the run that owned them is gone, the same resources become reapable.
	endRun(lockedPID)
	closePostgres(t, connected)
	waitForNoPostgresConnections(t, admin, connectedDatabase)
	_, _ = reapStalePostgresResources(ctx, pool, dsnDatabase, os.Getpid(), time.Now(), time.Hour)
	expectGone([]string{lockedDatabase, connectedDatabase}, []string{lockedSchema})
	expectKept([]string{freshDatabase, ownDatabase, foreignDatabase, dsnDatabase}, []string{freshSchema, foreignSchema})
}

func waitForNoPostgresConnections(tb testing.TB, admin *gorm.DB, database string) {
	tb.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var open int64
		if err := admin.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = ?`, database).Scan(&open).Error; err != nil {
			tb.Fatalf("count connections to %s: %v", database, err)
		}
		if open == 0 {
			return
		}
		if time.Now().After(deadline) {
			tb.Fatalf("%s still has %d connections", database, open)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
