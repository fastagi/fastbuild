package testing

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

const (
	postgresAdminMaxOpenConns  = 4
	postgresMaintenanceTimeout = 30 * time.Second
	// postgresTemplateSealTimeout bounds how long a template build waits for the
	// builder's connections to go away before the build fails.
	postgresTemplateSealTimeout = 10 * time.Second
	// postgresTemplateSealGrace is how long closed builder connections get to exit
	// on their own before the remaining backends are terminated.
	postgresTemplateSealGrace = 250 * time.Millisecond
)

var errPostgresTemplateBuilderDidNotReturn = errors.New(
	"PostgreSQL template builder did not return (it panicked or ended the test from inside the builder)",
)

// PostgresTemplateBuilder fills a new, empty template database: it runs
// migrations and any seed every test in the suite shares. It runs once per
// process and key, and must close every pool it opened before returning.
type PostgresTemplateBuilder func(database config.DatabaseConfig) error

// PostgresTemplateKey builds an order-independent template key from the values
// that decide a schema, such as the selected optional starters.
func PostgresTemplateKey(parts ...string) string {
	sorted := slices.Clone(parts)
	slices.Sort(sorted)
	return strings.Join(slices.Compact(sorted), ",")
}

// CreatePostgresDatabaseFromTemplate creates an isolated database for one test by
// cloning a template that build filled once for this process and key. Isolation
// is the same as CreatePostgresDatabase: one database per test, dropped when the
// test ends. Concurrent first use builds the template exactly once; a failed
// build fails every test that needs the template with the original error.
//
// The key must cover everything that changes what build produces. Packages that
// use this helper should run their tests through RunWithPostgresCleanup so the
// templates are dropped when the process ends.
func CreatePostgresDatabaseFromTemplate(
	tb testing.TB,
	key string,
	build PostgresTemplateBuilder,
) config.DatabaseConfig {
	tb.Helper()
	parsed := testPostgresURL(tb)
	template, err := defaultPostgresTemplates.resolve(parsed, key, build)
	if err != nil {
		tb.Fatalf("prepare PostgreSQL template %q: %v", key, err)
	}
	return createPostgresDatabase(tb, parsed, template)
}

// CleanupPostgresTestResources drops every template this process built and closes
// the shared maintenance pools. Call it once after the tests finish.
func CleanupPostgresTestResources() error {
	return errors.Join(defaultPostgresTemplates.cleanup(), closePostgresAdmins())
}

// RunWithPostgresCleanup runs a package's tests and then releases the process-wide
// PostgreSQL test resources. Use it from TestMain:
//
//	func TestMain(m *testing.M) { os.Exit(testplatform.RunWithPostgresCleanup(m)) }
func RunWithPostgresCleanup(m *testing.M) int {
	code := m.Run()
	if err := CleanupPostgresTestResources(); err != nil {
		fmt.Fprintf(os.Stderr, "clean up PostgreSQL test resources: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

var defaultPostgresTemplates = newPostgresTemplates()

type postgresTemplates struct {
	mu      sync.Mutex
	entries map[string]*postgresTemplate
}

type postgresTemplate struct {
	once   sync.Once
	server *url.URL
	name   string
	err    error
}

func newPostgresTemplates() *postgresTemplates {
	return &postgresTemplates{entries: map[string]*postgresTemplate{}}
}

// resolve returns the sealed template database for key, building it on first use.
// sync.Once makes concurrent callers wait for the single build and share its result.
func (r *postgresTemplates) resolve(
	parsed *url.URL,
	key string,
	build PostgresTemplateBuilder,
) (string, error) {
	if build == nil {
		return "", errors.New("PostgreSQL template builder is required")
	}
	entryKey := parsed.String() + "\x00" + key
	r.mu.Lock()
	entry, ok := r.entries[entryKey]
	if !ok {
		entry = &postgresTemplate{server: parsed}
		r.entries[entryKey] = entry
	}
	r.mu.Unlock()

	entry.once.Do(func() {
		// Recorded first so waiters get a real error if the builder never returns.
		entry.err = errPostgresTemplateBuilderDidNotReturn
		entry.name, entry.err = buildPostgresTemplate(parsed, build)
	})
	return entry.name, entry.err
}

// cleanup drops every template in the registry. It waits for in-flight builds, so
// nothing is left behind even when it races a first use.
func (r *postgresTemplates) cleanup() error {
	r.mu.Lock()
	entries := r.entries
	r.entries = map[string]*postgresTemplate{}
	r.mu.Unlock()

	var failures []error
	for _, entry := range entries {
		entry.once.Do(func() { entry.err = errors.New("PostgreSQL templates were already cleaned up") })
		if entry.name == "" {
			continue
		}
		admin, err := sharedPostgresAdmin(entry.server)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if err := admin.Exec(`DROP DATABASE IF EXISTS "` + entry.name + `" WITH (FORCE)`).Error; err != nil {
			failures = append(failures, fmt.Errorf("drop PostgreSQL template %s: %w", entry.name, err))
		}
	}
	return errors.Join(failures...)
}

func buildPostgresTemplate(parsed *url.URL, build PostgresTemplateBuilder) (string, error) {
	admin, err := sharedPostgresAdmin(parsed)
	if err != nil {
		return "", err
	}
	name := postgresResourceName(postgresKindTemplate)
	databaseConfig, err := postgresDatabaseConfig(parsed, name)
	if err != nil {
		return "", err
	}
	if err := admin.Exec(`CREATE DATABASE "` + name + `"`).Error; err != nil {
		return "", fmt.Errorf("create PostgreSQL template database: %w", err)
	}
	sealed := false
	defer func() {
		// Also runs when the builder panics or exits the goroutine, so a broken
		// build never leaves a half-migrated template behind.
		if !sealed {
			_ = admin.Exec(`DROP DATABASE IF EXISTS "` + name + `" WITH (FORCE)`).Error
		}
	}()

	if err := build(databaseConfig); err != nil {
		return "", fmt.Errorf("build PostgreSQL template database: %w", err)
	}
	if err := sealPostgresTemplate(admin, name); err != nil {
		return "", err
	}
	sealed = true
	return name, nil
}

// sealPostgresTemplate makes the template safe to clone. CREATE DATABASE ...
// TEMPLATE fails while any session is connected to the source, so new connections
// are refused and the builder's remaining backends are waited out, then terminated.
func sealPostgresTemplate(admin *gorm.DB, name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), postgresTemplateSealTimeout)
	defer cancel()
	admin = admin.WithContext(ctx)
	if err := admin.Exec(`ALTER DATABASE "` + name + `" WITH ALLOW_CONNECTIONS false`).Error; err != nil {
		return fmt.Errorf("seal PostgreSQL template database: %w", err)
	}
	started := time.Now()
	for {
		var open int64
		if err := admin.Raw(
			`SELECT count(*) FROM pg_stat_activity WHERE datname = ?`, name,
		).Scan(&open).Error; err != nil {
			return fmt.Errorf("count PostgreSQL template connections: %w", err)
		}
		if open == 0 {
			return nil
		}
		if time.Since(started) > postgresTemplateSealGrace {
			if err := admin.Exec(
				`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ?`, name,
			).Error; err != nil {
				return fmt.Errorf("terminate PostgreSQL template connections: %w", err)
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("PostgreSQL template database still has %d open connections", open)
		case <-time.After(5 * time.Millisecond):
		}
	}
}
