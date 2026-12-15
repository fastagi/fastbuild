package testing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

const TestPostgresDSNEnv = "FASTBUILD_TEST_POSTGRES_DSN"

var postgresResourceSequence atomic.Uint64

// OpenPostgres opens an isolated PostgreSQL schema and migrates the requested models.
func OpenPostgres(tb testing.TB, gormConfig *gorm.Config, models ...any) *gorm.DB {
	tb.Helper()
	db, cleanup := OpenPostgresWithCleanup(tb, gormConfig, models...)
	tb.Cleanup(cleanup)
	return db
}

// OpenPostgresWithCleanup opens an isolated schema that callers can release
// inside repeated property checks instead of retaining pools until test exit.
func OpenPostgresWithCleanup(
	tb testing.TB,
	gormConfig *gorm.Config,
	models ...any,
) (*gorm.DB, func()) {
	tb.Helper()
	parsed := testPostgresURL(tb)
	admin := postgresAdminFor(tb, parsed)
	schema := postgresResourceName(postgresKindSchema)
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		tb.Fatalf("create isolated PostgreSQL schema: %v", err)
	}

	scoped := *parsed
	parameters := scoped.Query()
	parameters.Set("search_path", schema)
	parameters.Set("timezone", "UTC")
	scoped.RawQuery = parameters.Encode()
	if gormConfig == nil {
		gormConfig = &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
	}
	var cleanupOnce sync.Once
	dropSchema := func() {
		cleanupAdmin, err := sharedPostgresAdmin(parsed)
		if err != nil {
			tb.Errorf("drop isolated PostgreSQL schema: %v", err)
			return
		}
		if err := cleanupAdmin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error; err != nil {
			tb.Errorf("drop isolated PostgreSQL schema: %v", err)
		}
	}
	db, err := openPostgresPool(scoped.String(), gormConfig)
	if err != nil {
		dropSchema()
		tb.Fatalf("%v", err)
	}
	cleanup := func() {
		cleanupOnce.Do(func() {
			closePostgres(tb, db)
			dropSchema()
		})
	}

	if len(models) > 0 {
		if err := db.AutoMigrate(models...); err != nil {
			tb.Fatalf("migrate isolated PostgreSQL schema: %v", err)
		}
	}
	return db, cleanup
}

// CreatePostgresDatabase creates an empty isolated database for full application tests.
// Use CreatePostgresDatabaseFromTemplate when every test needs the same migrated schema.
func CreatePostgresDatabase(tb testing.TB) config.DatabaseConfig {
	tb.Helper()
	return createPostgresDatabase(tb, testPostgresURL(tb), "")
}

// createPostgresDatabase creates one database per test, optionally cloned from a
// sealed template, and drops it when the test ends.
func createPostgresDatabase(tb testing.TB, parsed *url.URL, template string) config.DatabaseConfig {
	tb.Helper()
	admin := postgresAdminFor(tb, parsed)
	databaseName := postgresResourceName(postgresKindDatabase)
	databaseConfig, err := postgresDatabaseConfig(parsed, databaseName)
	if err != nil {
		tb.Fatalf("%v", err)
	}
	statement := `CREATE DATABASE "` + databaseName + `"`
	if template != "" {
		statement += ` TEMPLATE "` + template + `"`
	}
	if err := admin.Exec(statement).Error; err != nil {
		tb.Fatalf("create isolated PostgreSQL database: %v", err)
	}
	tb.Cleanup(func() {
		cleanupAdmin, err := sharedPostgresAdmin(parsed)
		if err != nil {
			tb.Errorf("drop isolated PostgreSQL database: %v", err)
			return
		}
		if err := cleanupAdmin.Exec(`DROP DATABASE IF EXISTS "` + databaseName + `" WITH (FORCE)`).Error; err != nil {
			tb.Errorf("drop isolated PostgreSQL database: %v", err)
		}
	})
	return databaseConfig
}

func postgresDatabaseConfig(parsed *url.URL, databaseName string) (config.DatabaseConfig, error) {
	host := parsed.Hostname()
	port := 5432
	if rawPort := parsed.Port(); rawPort != "" {
		value, err := strconv.Atoi(rawPort)
		if err != nil {
			return config.DatabaseConfig{}, fmt.Errorf("parse PostgreSQL test port: %w", err)
		}
		port = value
	}
	username := parsed.User.Username()
	password, _ := parsed.User.Password()
	sslMode := parsed.Query().Get("sslmode")
	if sslMode == "" {
		sslMode = "disable"
	}
	return config.DatabaseConfig{
		Enabled:              true,
		Driver:               "postgres",
		Host:                 host,
		Port:                 port,
		Name:                 databaseName,
		Username:             username,
		Password:             password,
		SSLMode:              sslMode,
		Timezone:             "UTC",
		MaxIdleConns:         2,
		MaxOpenConns:         4,
		ConnMaxIdleTime:      config.DefaultDatabaseConnMaxIdleTime,
		ConnMaxLifetime:      config.DefaultDatabaseConnMaxLifetime,
		ConnectTimeout:       config.DefaultDatabaseConnectTimeout,
		LogLevel:             "silent",
		SlowThreshold:        time.Second,
		IgnoreRecordNotFound: true,
	}, nil
}

func testPostgresURL(tb testing.TB) *url.URL {
	tb.Helper()
	raw := strings.TrimSpace(os.Getenv(TestPostgresDSNEnv))
	if raw == "" {
		tb.Skip(TestPostgresDSNEnv + " is not set")
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") {
		tb.Fatalf("%s must be a PostgreSQL connection URI", TestPostgresDSNEnv)
	}
	if parsed.Hostname() == "" || strings.TrimPrefix(parsed.Path, "/") == "" {
		tb.Fatalf("%s must include a host and database name", TestPostgresDSNEnv)
	}
	if parsed.User == nil || parsed.User.Username() == "" {
		tb.Fatalf("%s must include a database username", TestPostgresDSNEnv)
	}
	return parsed
}

func openPostgres(tb testing.TB, dsn string, gormConfig *gorm.Config) *gorm.DB {
	tb.Helper()
	db, err := openPostgresPool(dsn, gormConfig)
	if err != nil {
		tb.Fatalf("%v", err)
	}
	return db
}

func openPostgresPool(dsn string, gormConfig *gorm.Config) (*gorm.DB, error) {
	db, err := gorm.Open(postgres.New(postgres.Config{
		DSN:                  dsn,
		PreferSimpleProtocol: true,
	}), gormConfig)
	if err != nil {
		return nil, fmt.Errorf("open PostgreSQL test database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("resolve PostgreSQL test pool: %w", err)
	}
	sqlDB.SetMaxOpenConns(2)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxIdleTime(time.Minute)
	sqlDB.SetConnMaxLifetime(5 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping PostgreSQL test database: %w", err)
	}
	return db, nil
}

func closePostgres(tb testing.TB, db *gorm.DB) {
	tb.Helper()
	if db == nil {
		return
	}
	sqlDB, err := db.DB()
	if err != nil {
		tb.Errorf("resolve PostgreSQL test pool during cleanup: %v", err)
		return
	}
	if err := sqlDB.Close(); err != nil {
		tb.Errorf("close PostgreSQL test pool: %v", err)
	}
}

// Resource kinds are part of every helper-owned name and bound what the reaper may drop.
const (
	postgresKindDatabase = "database"
	postgresKindSchema   = "schema"
	postgresKindTemplate = "template"
)

func postgresResourceName(kind string) string {
	sequence := postgresResourceSequence.Add(1)
	return fmt.Sprintf("fastbuild_%s_%d_%d_%d", kind, os.Getpid(), time.Now().UnixNano(), sequence)
}

// postgresAdmin is the process-wide maintenance pool for one test DSN. Sharing it
// removes two connection handshakes from every isolated schema or database.
type postgresAdmin struct {
	db *gorm.DB
	// liveness pins the session that holds this process's advisory lock, which
	// tells reapers in other processes that this pid's resources are in use.
	liveness *sql.Conn
}

var postgresAdmins = struct {
	sync.Mutex
	byDSN map[string]*postgresAdmin
}{byDSN: map[string]*postgresAdmin{}}

func postgresAdminFor(tb testing.TB, parsed *url.URL) *gorm.DB {
	tb.Helper()
	admin, err := sharedPostgresAdmin(parsed)
	if err != nil {
		tb.Fatalf("%v", err)
	}
	return admin
}

// sharedPostgresAdmin opens the maintenance pool on first use, marks this process
// as live, and reaps resources abandoned by killed runs. A failed open is not
// cached, so the next test reports the same real error instead of a stale one.
func sharedPostgresAdmin(parsed *url.URL) (*gorm.DB, error) {
	dsn := parsed.String()
	postgresAdmins.Lock()
	defer postgresAdmins.Unlock()
	if admin, ok := postgresAdmins.byDSN[dsn]; ok {
		return admin.db, nil
	}
	db, err := openPostgresPool(dsn, &gorm.Config{
		Logger:               logger.Default.LogMode(logger.Silent),
		DisableAutomaticPing: true,
	})
	if err != nil {
		return nil, err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("resolve PostgreSQL admin pool: %w", err)
	}
	sqlDB.SetMaxOpenConns(postgresAdminMaxOpenConns)
	sqlDB.SetMaxIdleConns(postgresAdminMaxOpenConns)
	admin := &postgresAdmin{db: db}

	ctx, cancel := context.WithTimeout(context.Background(), postgresMaintenanceTimeout)
	defer cancel()
	liveness, err := holdPostgresLiveness(ctx, sqlDB, os.Getpid())
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	admin.liveness = liveness
	postgresAdmins.byDSN[dsn] = admin

	// Reaping is best effort: a failure here must not fail an unrelated test.
	if _, err := reapStalePostgresResources(
		ctx, sqlDB, strings.TrimPrefix(parsed.Path, "/"), os.Getpid(), time.Now(), postgresStaleAge,
	); err != nil {
		fmt.Fprintf(os.Stderr, "reap stale PostgreSQL test resources: %v\n", err)
	}
	return db, nil
}

func closePostgresAdmins() error {
	postgresAdmins.Lock()
	defer postgresAdmins.Unlock()
	var failures []error
	for dsn, admin := range postgresAdmins.byDSN {
		delete(postgresAdmins.byDSN, dsn)
		if admin.liveness != nil {
			_ = admin.liveness.Close()
		}
		sqlDB, err := admin.db.DB()
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if err := sqlDB.Close(); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
