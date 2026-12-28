package feature

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/app"
	"github.com/fastagi/fastbuild/api/internal/bootstrap"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	test_platform "github.com/fastagi/fastbuild/api/internal/infra/testing"
	"github.com/fastagi/fastbuild/api/internal/wiring"
)

// SetupApp initializes the feature-test application by reusing the production DI graph
// and HTTP startup chain with a test-specific config.
func SetupApp(t *testing.T) *gin.Engine {
	t.Helper()
	return SetupAppWithOptionalStarters(t)
}

// SetupAppWithOptionalStarters reuses production assembly with an explicit additive selection.
func SetupAppWithOptionalStarters(t *testing.T, optionalStarters ...string) *gin.Engine {
	t.Helper()
	return setupApp(t, nil, optionalStarters...)
}

func setupApp(t *testing.T, configure func(*config.Config), optionalStarters ...string) *gin.Engine {
	t.Helper()
	engine, _ := setupAppWithDB(t, configure, optionalStarters...)
	return engine
}

// setupAppWithDB also returns the application's database, for state that has no HTTP surface, such
// as an operator grant.
func setupAppWithDB(t *testing.T, configure func(*config.Config), optionalStarters ...string) (*gin.Engine, *gorm.DB) {
	t.Helper()
	cfg := featureConfig(t, configure, optionalStarters...)
	application, engine := startReplica(t, cfg)
	return engine, application.DB
}

// featureConfig builds the test configuration with its own migrated database.
func featureConfig(t *testing.T, configure func(*config.Config), optionalStarters ...string) *config.Config {
	t.Helper()
	cfg := &config.Config{}
	cfg.App.Name = "FastBuild Test"
	cfg.App.Env = "test"
	cfg.App.Debug = false
	cfg.App.URL = "http://localhost:0"
	cfg.Starters.Optional = append([]string(nil), optionalStarters...)
	cfg.Server.Mode = "test"
	cfg.Queue = config.QueueConfig{
		Driver: "sync", DefaultQueue: "default", BufferSize: 256,
		WorkerConcurrency: 1, WorkerSleep: time.Second, WorkerTimeout: time.Minute,
		LeaseDuration: 90 * time.Second, HeartbeatInterval: 20 * time.Second,
	}
	cfg.Authentication.SessionTTL = config.DefaultAuthenticationSessionTTL
	cfg.Authentication.SessionIdleTimeout = config.DefaultAuthenticationSessionIdleTimeout
	cfg.Authentication.SessionTouchInterval = config.DefaultAuthenticationSessionTouchInterval
	cfg.Authentication.SessionRetention = config.DefaultAuthenticationSessionRetention
	cfg.CORS.AllowOrigins = []string{"http://localhost:3000"}
	cfg.CORS.AllowMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
	cfg.CORS.AllowHeaders = []string{"Origin", "Content-Type", "Accept", "Authorization", "Organization-Id", "X-API-Key", "X-Request-ID"}
	cfg.CORS.ExposeHeaders = []string{"Content-Length", "X-Request-ID"}
	cfg.CORS.AllowCredentials = true
	cfg.AI.DefaultProvider = "openai"
	cfg.AI.DefaultModel = "gpt-5"
	cfg.Organization.InvitationTTL = config.DefaultOrganizationInvitationTTL
	// Feature tests read audit history right after a request; async mode is covered by the audit
	// starter's PostgreSQL tests.
	cfg.Audit.WriteMode = config.AuditWriteModeSync
	if configure != nil {
		configure(cfg)
	}

	// Every test still owns one database, but it is cloned from a template that the
	// production migration path filled once per process and starter selection.
	cfg.Database = test_platform.CreatePostgresDatabaseFromTemplate(
		t, migratedTemplateKey(cfg), migratedTemplateBuilder(cfg),
	)
	return cfg
}

// startReplica assembles one API process. Calling it twice with one configuration models two
// replicas on one database.
func startReplica(t *testing.T, cfg *config.Config) (*app.Application, *gin.Engine) {
	t.Helper()
	if _, err := config.Use(cfg); err != nil {
		panic("failed to register test config: " + err.Error())
	}

	// The application itself is wired per test against that test's own database, so
	// everything startup does beyond migrations still happens for each test.
	application, err := wiring.InitApplicationWithConfig(cfg)
	if err != nil {
		panic("failed to init test application: " + err.Error())
	}
	if sqlDB, dbErr := application.DB.DB(); dbErr == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := application.Realtime.Shutdown(ctx); err != nil {
			t.Errorf("shut down realtime: %v", err)
		}
	})

	return application, bootstrap.NewHttpKernel(application).Engine
}

// migratedTemplateKey names the schema a configuration produces. Registered
// migrations are the core set plus those owned by the selected starters, so the
// optional-starter selection is the only configuration that changes the schema.
func migratedTemplateKey(cfg *config.Config) string {
	return test_platform.PostgresTemplateKey(cfg.Starters.Optional...)
}

// migratedTemplateBuilder migrates a template database exactly as a test used to
// migrate its own: the real DI graph plus the registered migrations, including
// the rows those migrations seed.
func migratedTemplateBuilder(cfg *config.Config) test_platform.PostgresTemplateBuilder {
	return func(database config.DatabaseConfig) error {
		templateConfig := *cfg
		templateConfig.Database = database
		if _, err := config.Use(&templateConfig); err != nil {
			return fmt.Errorf("register template config: %w", err)
		}
		application, err := wiring.InitApplicationWithConfig(&templateConfig)
		if err != nil {
			return fmt.Errorf("init template application: %w", err)
		}
		migrationErr := bootstrap.RunRegisteredMigrations(application.Migrator)
		// A template can only be cloned once nothing is connected to it.
		sqlDB, err := application.DB.DB()
		if err != nil {
			return errors.Join(migrationErr, fmt.Errorf("resolve template pool: %w", err))
		}
		return errors.Join(migrationErr, sqlDB.Close())
	}
}

// NewTestCase is a shortcut to create a test case with the setup app
func NewTestCase(t *testing.T) *test_platform.TestCase {
	engine := SetupApp(t)
	return test_platform.NewTestCase(t, engine)
}

// NewTestCaseWithOptionalStarters creates a feature test with additive starters enabled.
func NewTestCaseWithOptionalStarters(t *testing.T, optionalStarters ...string) *test_platform.TestCase {
	engine := SetupAppWithOptionalStarters(t, optionalStarters...)
	return test_platform.NewTestCase(t, engine)
}
