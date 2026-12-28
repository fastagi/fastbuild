package realtime

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/realtime"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/database"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

func TestMain(m *testing.M) { os.Exit(testplatform.RunWithPostgresCleanup(m)) }

// eventWait is generous because it only matters when a test fails.
const eventWait = 30 * time.Second

// replica models one API process: its own pool and its own LISTEN connection.
type replica struct {
	db     *gorm.DB
	broker *Postgres
}

// newDatabase gives a test its own database. NOTIFY channels are scoped to one, so tests that run
// at the same time do not hear each other.
func newDatabase(t *testing.T) *config.Config {
	t.Helper()
	cfg := &config.Config{Database: testplatform.CreatePostgresDatabase(t)}
	cfg.App.Env, cfg.App.Name = "test", "realtime-test"
	cfg.Database.LogLevel = "silent"
	return cfg
}

func newReplica(t *testing.T, cfg *config.Config, edit ...func(*PostgresOptions)) replica {
	t.Helper()
	db, err := database.NewDB(cfg)
	require.NoError(t, err)
	dsn, err := database.PostgresDSN(cfg)
	require.NoError(t, err)
	options := PostgresOptions{
		DB: db, ListenDSN: dsn,
		ConnectTimeout: 20 * time.Second, SubscribeWait: eventWait,
		MinBackoff: 10 * time.Millisecond, MaxBackoff: 50 * time.Millisecond,
	}
	for _, apply := range edit {
		apply(&options)
	}
	broker, err := NewPostgres(options)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), eventWait)
		defer cancel()
		assert.NoError(t, broker.Shutdown(ctx))
		sqlDB, err := db.DB()
		if assert.NoError(t, err) {
			assert.NoError(t, sqlDB.Close())
		}
	})
	return replica{db: db, broker: broker}
}

func subscribe(t *testing.T, broker *Postgres, topic string) *realtime.Subscription {
	t.Helper()
	subscription, err := broker.Subscribe(context.Background(), topic)
	require.NoError(t, err)
	t.Cleanup(subscription.Close)
	return subscription
}

func next(t *testing.T, subscription *realtime.Subscription) realtime.Event {
	t.Helper()
	select {
	case event, open := <-subscription.Events():
		require.True(t, open, "subscription closed")
		return event
	case <-time.After(eventWait):
		t.Fatal("no event arrived")
		return realtime.Event{}
	}
}

func hint(topic, id string) realtime.Message {
	return realtime.Message{Topic: topic, Type: "changed", ID: id}
}

func listenerPIDs(t *testing.T, db *gorm.DB) []int {
	t.Helper()
	var pids []int
	require.NoError(t, db.Raw(`SELECT pid FROM pg_stat_activity
		WHERE datname = current_database() AND application_name = 'realtime-test realtime'`).Scan(&pids).Error)
	return pids
}

func TestPostgresDeliversAcrossReplicas(t *testing.T) {
	cfg := newDatabase(t)
	first, second := newReplica(t, cfg), newReplica(t, cfg)
	onFirst, onSecond := subscribe(t, first.broker, "user:1"), subscribe(t, second.broker, "user:1")
	other := subscribe(t, second.broker, "user:2")

	require.NoError(t, first.broker.Publish(context.Background(), hint("user:1", "81")))
	assert.Equal(t, realtime.Event{Message: hint("user:1", "81")}, next(t, onFirst))
	assert.Equal(t, realtime.Event{Message: hint("user:1", "81")}, next(t, onSecond))

	// PostgreSQL keeps commit order, so the marker proves that nothing for user:1 came before it.
	require.NoError(t, first.broker.Publish(context.Background(), hint("user:2", "marker")))
	assert.Equal(t, "marker", next(t, other).Message.ID)
}

func TestPostgresPublishFollowsTheTransaction(t *testing.T) {
	cfg := newDatabase(t)
	publisher, listener := newReplica(t, cfg), newReplica(t, cfg)
	subscription := subscribe(t, listener.broker, "topic")
	ctx := context.Background()

	rolledBack := errors.New("rolled back")
	err := database.RunInTransaction(ctx, publisher.db, func(ctx context.Context) error {
		require.NoError(t, publisher.broker.Publish(ctx, hint("topic", "rolled-back")))
		return rolledBack
	})
	require.ErrorIs(t, err, rolledBack)

	require.NoError(t, database.RunInTransaction(ctx, publisher.db, func(ctx context.Context) error {
		require.NoError(t, publisher.broker.Publish(ctx, hint("topic", "committed")))
		savepoint := database.RunInSavepoint(ctx, publisher.db, func(ctx context.Context) error {
			require.NoError(t, publisher.broker.Publish(ctx, hint("topic", "savepoint")))
			return rolledBack
		})
		require.ErrorIs(t, savepoint, rolledBack)
		// Sent outside the transaction, so it must overtake the uncommitted message.
		require.NoError(t, publisher.broker.Publish(context.Background(), hint("topic", "outside")))
		assert.Equal(t, "outside", next(t, subscription).Message.ID)
		return nil
	}))
	assert.Equal(t, "committed", next(t, subscription).Message.ID)

	require.NoError(t, publisher.broker.Publish(ctx, hint("topic", "last")))
	assert.Equal(t, "last", next(t, subscription).Message.ID)
}

func TestPostgresReconnectsAndResynchronizes(t *testing.T) {
	replica := newReplica(t, newDatabase(t))
	subscription := subscribe(t, replica.broker, "topic")
	before := listenerPIDs(t, replica.db)
	require.Len(t, before, 1)

	require.NoError(t, replica.db.Exec("SELECT pg_terminate_backend(?)", before[0]).Error)
	assert.True(t, next(t, subscription).Resync, "a reconnect tells subscribers to read the state again")

	require.NoError(t, replica.broker.Publish(context.Background(), hint("topic", "after")))
	assert.Equal(t, "after", next(t, subscription).Message.ID)
	after := listenerPIDs(t, replica.db)
	require.Len(t, after, 1)
	assert.NotEqual(t, before[0], after[0])
}

func TestPostgresUsesOneConnectionAndOnlyWhenSubscribed(t *testing.T) {
	replica := newReplica(t, newDatabase(t))
	require.NoError(t, replica.broker.Publish(context.Background(), hint("topic", "1")))
	assert.Empty(t, listenerPIDs(t, replica.db), "a process that only publishes does not listen")
	for index := range 50 {
		subscribe(t, replica.broker, "topic:"+strconv.Itoa(index))
	}
	assert.Len(t, listenerPIDs(t, replica.db), 1)
}

// TestPostgresResynchronizesBeforeItIsReady checks the order that keeps a resync away from callers
// waiting in Subscribe: they missed nothing, so older subscriptions are told before readiness is
// announced. The many subscriptions make the resync slow enough for the wrong order to show.
func TestPostgresResynchronizesBeforeItIsReady(t *testing.T) {
	replica := newReplica(t, newDatabase(t), func(options *PostgresOptions) { options.Buffer = 1 })
	older := make([]*realtime.Subscription, 20_000)
	for index := range older {
		subscription, err := replica.broker.hub.Subscribe("topic:" + strconv.Itoa(index))
		require.NoError(t, err)
		older[index] = subscription
	}

	ready, err := replica.broker.start()
	require.NoError(t, err)
	select {
	case <-ready:
	case <-time.After(eventWait):
		t.Fatal("the listener did not become ready")
	}
	missing := 0
	for _, subscription := range older {
		select {
		case event := <-subscription.Events():
			assert.True(t, event.Resync)
		default:
			missing++
		}
	}
	assert.Zero(t, missing, "subscriptions without a resync when the connection was announced")
}

func TestPostgresSlowSubscriberDoesNotBlockOthers(t *testing.T) {
	replica := newReplica(t, newDatabase(t), func(options *PostgresOptions) { options.Buffer = 2 })
	slow, fast := subscribe(t, replica.broker, "topic"), subscribe(t, replica.broker, "topic")
	for id := range 10 {
		require.NoError(t, replica.broker.Publish(context.Background(), hint("topic", strconv.Itoa(id))))
		assert.Equal(t, strconv.Itoa(id), next(t, fast).Message.ID)
	}
	assert.True(t, next(t, slow).Resync)
}

func TestPostgresKeepsAQuietConnection(t *testing.T) {
	replica := newReplica(t, newDatabase(t), func(options *PostgresOptions) { options.KeepAlive = 20 * time.Millisecond })
	subscription := subscribe(t, replica.broker, "topic")
	before := listenerPIDs(t, replica.db)
	time.Sleep(200 * time.Millisecond) // several keep-alive periods
	require.NoError(t, replica.broker.Publish(context.Background(), hint("topic", "1")))
	assert.Equal(t, "1", next(t, subscription).Message.ID)
	assert.Equal(t, before, listenerPIDs(t, replica.db))
}

func TestPostgresRejectsForeignPayloads(t *testing.T) {
	replica := newReplica(t, newDatabase(t))
	subscription := subscribe(t, replica.broker, "topic")
	for _, body := range []string{"", "{", "{}", `{"topic":"topic","type":"free text"}`} {
		require.NoError(t, replica.db.Exec("SELECT pg_notify(?, ?)", notifyChannel, body).Error)
	}
	require.NoError(t, replica.broker.Publish(context.Background(), hint("topic", "1")))
	assert.Equal(t, "1", next(t, subscription).Message.ID)
}

// TestPostgresUnavailableWhenNotificationsDoNotArrive covers what a transaction-mode pooler causes:
// LISTEN succeeds and no notification ever comes. A LISTEN connection to another database behaves
// the same way.
func TestPostgresUnavailableWhenNotificationsDoNotArrive(t *testing.T) {
	cfg, elsewhere := newDatabase(t), newDatabase(t)
	dsn, err := database.PostgresDSN(elsewhere)
	require.NoError(t, err)
	replica := newReplica(t, cfg, func(options *PostgresOptions) {
		options.ListenDSN = dsn
		options.ConnectTimeout = time.Second
		options.SubscribeWait = 100 * time.Millisecond
	})
	_, err = replica.broker.Subscribe(context.Background(), "topic")
	require.ErrorIs(t, err, realtime.ErrUnavailable)

	ctx, cancel := context.WithTimeout(context.Background(), eventWait)
	defer cancel()
	_, err = replica.broker.listenOnce(ctx)
	require.ErrorIs(t, err, errNotDelivered)
}

func TestPostgresShutdownLeavesNothingRunning(t *testing.T) {
	replica := newReplica(t, newDatabase(t))
	subscription := subscribe(t, replica.broker, "topic")
	ctx, cancel := context.WithTimeout(context.Background(), eventWait)
	defer cancel()
	require.NoError(t, replica.broker.Shutdown(ctx))

	_, open := <-subscription.Events()
	assert.False(t, open)
	_, err := replica.broker.Subscribe(context.Background(), "topic")
	require.ErrorIs(t, err, realtime.ErrClosed)
	assert.Eventually(t, func() bool { return len(listenerPIDs(t, replica.db)) == 0 }, eventWait, 20*time.Millisecond)
	stacks := make([]byte, 1<<20)
	stacks = stacks[:runtime.Stack(stacks, true)]
	assert.NotContains(t, string(stacks), "(*Postgres).run(")
}

func TestPostgresShutdownInterruptsReconnecting(t *testing.T) {
	// A listener that accepts and never answers keeps the connection attempt pending.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer silent.Close()
	replica := newReplica(t, newDatabase(t), func(options *PostgresOptions) {
		options.ListenDSN = "postgres://user:hunter2@" + silent.Addr().String() + "/db?sslmode=disable"
		options.SubscribeWait = 50 * time.Millisecond
	})
	_, err = replica.broker.Subscribe(context.Background(), "topic")
	require.ErrorIs(t, err, realtime.ErrUnavailable)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, replica.broker.Shutdown(ctx))
}

func TestNewPostgresHidesTheConnectionString(t *testing.T) {
	_, err := NewPostgres(PostgresOptions{DB: &gorm.DB{}, ListenDSN: "postgres://user:hunter2@host:bad/db"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "hunter2")
}

func TestProvideBrokerSelectsTheDriver(t *testing.T) {
	cfg := newDatabase(t)
	db, err := database.NewDB(cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	provide := func(driver string, db *gorm.DB) realtime.Broker {
		cfg.Realtime.Driver = driver
		broker, provideErr := ProvideBroker(cfg, db)
		require.NoError(t, provideErr)
		return broker
	}
	assert.IsType(t, &Postgres{}, provide("postgres", db))
	assert.IsType(t, &Postgres{}, provide("", db))
	assert.IsType(t, realtime.Disabled{}, provide("postgres", nil))
	assert.IsType(t, realtime.Disabled{}, provide("disabled", db))
	assert.IsType(t, &realtime.Memory{}, provide("memory", db))
	cfg.Realtime.Driver = "redis"
	_, err = ProvideBroker(cfg, db)
	require.Error(t, err)

	cfg.Realtime.Driver = "postgres"
	cfg.Realtime.ListenDSN = (&url.URL{Scheme: "postgres", Host: "direct.example.com:5432", Path: "/app"}).String()
	broker, err := ProvideBroker(cfg, db)
	require.NoError(t, err)
	assert.Equal(t, "direct.example.com", broker.(*Postgres).listen.Host)
	assert.Equal(t, strings.Repeat("a", 54)+" realtime", listenerApplicationName(strings.Repeat("a", 80)))
}
