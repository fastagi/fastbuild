// Package realtime carries realtime hints between API replicas over PostgreSQL LISTEN/NOTIFY.
package realtime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	mathrand "math/rand/v2"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/realtime"
	"github.com/fastagi/fastbuild/api/internal/infra/database"
)

const (
	// notifyChannel is the one PostgreSQL channel used for every topic. Channels are scoped to one
	// database, so replicas of one deployment share it.
	notifyChannel = "fastbuild_realtime"

	defaultConnectTimeout = 5 * time.Second
	defaultSubscribeWait  = 3 * time.Second
	defaultKeepAlive      = 30 * time.Second
	defaultMinBackoff     = 500 * time.Millisecond
	defaultMaxBackoff     = 30 * time.Second
	closeTimeout          = 2 * time.Second
)

// errNotDelivered means LISTEN succeeded but a notification sent through the main pool did not
// arrive. The usual cause is a transaction-mode pooler or a DSN for another database.
var errNotDelivered = errors.New(
	"realtime: LISTEN connection receives no notifications; it must reach the same database without " +
		"a transaction-mode pooler (set REALTIME_LISTEN_DSN)")

// PostgresOptions configures a Postgres broker.
type PostgresOptions struct {
	// DB publishes messages, inside the caller's transaction when there is one.
	DB *gorm.DB
	// ListenDSN opens the dedicated LISTEN connection.
	ListenDSN string
	// ConnectTimeout bounds connecting and proving that notifications arrive.
	ConnectTimeout time.Duration
	// SubscribeWait is how long Subscribe waits for the LISTEN connection.
	SubscribeWait time.Duration
	// KeepAlive is how long the LISTEN connection may stay silent before it is checked.
	KeepAlive time.Duration
	// MinBackoff and MaxBackoff bound the delay between connection attempts.
	MinBackoff time.Duration
	MaxBackoff time.Duration
	// Buffer is how many events one subscriber may leave unread.
	Buffer int
}

// Postgres is a realtime.Broker on LISTEN/NOTIFY. It opens one dedicated connection on the first
// Subscribe, however many subscribers follow; a process that only publishes opens none.
type Postgres struct {
	options PostgresOptions
	listen  *pgx.ConnConfig
	hub     *realtime.Hub

	runContext context.Context
	stop       context.CancelFunc
	done       chan struct{}

	mu      sync.Mutex
	started bool
	closed  bool
	// ready is closed while the LISTEN connection delivers, and replaced when it is lost.
	ready     chan struct{}
	listening bool
}

var _ realtime.Broker = (*Postgres)(nil)

// NewPostgres creates the broker without connecting.
func NewPostgres(options PostgresOptions) (*Postgres, error) {
	if options.DB == nil {
		return nil, errors.New("realtime: database is required")
	}
	listen, err := pgx.ParseConfig(options.ListenDSN)
	if err != nil {
		// The parse error can quote parts of the DSN.
		return nil, errors.New("realtime: LISTEN connection string is invalid")
	}
	listen.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	listen.RuntimeParams["application_name"] = listenerApplicationName(listen.RuntimeParams["application_name"])

	setDefault(&options.ConnectTimeout, defaultConnectTimeout)
	setDefault(&options.SubscribeWait, defaultSubscribeWait)
	setDefault(&options.KeepAlive, defaultKeepAlive)
	setDefault(&options.MinBackoff, defaultMinBackoff)
	setDefault(&options.MaxBackoff, defaultMaxBackoff)

	runContext, stop := context.WithCancel(context.Background())
	return &Postgres{
		options:    options,
		listen:     listen,
		hub:        realtime.NewHub(options.Buffer),
		runContext: runContext,
		stop:       stop,
		done:       make(chan struct{}),
		ready:      make(chan struct{}),
	}, nil
}

func setDefault(value *time.Duration, fallback time.Duration) {
	if *value <= 0 {
		*value = fallback
	}
}

// listenerApplicationName marks the connection in pg_stat_activity within PostgreSQL's 63 bytes.
func listenerApplicationName(name string) string {
	const suffix = " realtime"
	if limit := 63 - len(suffix); len(name) > limit {
		name = name[:limit]
	}
	return name + suffix
}

// payload is the NOTIFY body: a message, or the probe a listener sends to itself.
type payload struct {
	*realtime.Message
	Probe string `json:"probe,omitempty"`
}

// Publish sends message with pg_notify. PostgreSQL delivers it when the surrounding transaction
// commits, or at once without one, and drops it on rollback.
func (p *Postgres) Publish(ctx context.Context, message realtime.Message) error {
	if err := message.Validate(); err != nil {
		return err
	}
	return p.notify(database.ResolveContextDB(ctx, p.options.DB), payload{Message: &message})
}

func (p *Postgres) notify(db *gorm.DB, body payload) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("realtime: encode message: %w", err)
	}
	if err := db.Exec("SELECT pg_notify(?, ?)", notifyChannel, string(encoded)).Error; err != nil {
		return fmt.Errorf("realtime: publish: %w", err)
	}
	return nil
}

// Subscribe waits briefly for the LISTEN connection and then opens a subscription. It returns
// realtime.ErrUnavailable when events cannot be delivered now.
func (p *Postgres) Subscribe(ctx context.Context, topic string) (*realtime.Subscription, error) {
	ready, err := p.start()
	if err != nil {
		return nil, err
	}
	wait := time.NewTimer(p.options.SubscribeWait)
	defer wait.Stop()
	select {
	case <-ready:
	case <-wait.C:
		return nil, realtime.ErrUnavailable
	case <-p.runContext.Done():
		return nil, realtime.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// Losing the connection from here on is covered: reconnecting resynchronizes every subscription.
	return p.hub.Subscribe(topic)
}

// start runs the listener on first use and returns the current readiness signal.
func (p *Postgres) start() (<-chan struct{}, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, realtime.ErrClosed
	}
	if !p.started {
		p.started = true
		go func() {
			defer close(p.done)
			p.run(p.runContext)
		}()
	}
	return p.ready, nil
}

// Shutdown ends every subscription, closes the LISTEN connection, and waits for the listener.
func (p *Postgres) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	p.closed = true
	started := p.started
	p.mu.Unlock()

	p.stop()
	p.hub.Close()
	if !started {
		return nil
	}
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("realtime: listener did not stop: %w", ctx.Err())
	}
}

func (p *Postgres) setListening(listening bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.listening == listening {
		return
	}
	p.listening = listening
	if listening {
		close(p.ready)
		return
	}
	p.ready = make(chan struct{})
}

func (p *Postgres) run(ctx context.Context) {
	backoff := p.options.MinBackoff
	for {
		delivered, err := p.listenOnce(ctx)
		p.setListening(false)
		if ctx.Err() != nil {
			return
		}
		if delivered {
			backoff = p.options.MinBackoff
		}
		// Half fixed, half random, so replicas do not reconnect in step after a database restart.
		delay := backoff/2 + mathrand.N(backoff/2+1)
		slog.WarnContext(ctx, "realtime.listener_disconnected", "error", err.Error(), "retry_in", delay.String())
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(backoff*2, p.options.MaxBackoff)
	}
}

// listenOnce serves one connection until it fails and reports whether it ever delivered.
func (p *Postgres) listenOnce(ctx context.Context) (delivered bool, err error) {
	connectContext, cancel := context.WithTimeout(ctx, p.options.ConnectTimeout)
	defer cancel()
	conn, err := pgx.ConnectConfig(connectContext, p.listen.Copy())
	if err != nil {
		return false, fmt.Errorf("connect: %w", err)
	}
	defer func() {
		closeContext, cancelClose := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancelClose()
		_ = conn.Close(closeContext) // the connection is being abandoned either way
	}()

	if _, err := conn.Exec(connectContext, "LISTEN "+notifyChannel); err != nil {
		return false, fmt.Errorf("listen: %w", err)
	}
	if err := p.proveDelivery(connectContext, conn); err != nil {
		return false, err
	}
	// Subscriptions that outlived the previous connection may have missed messages. This runs before
	// the connection is announced, so callers waiting in Subscribe, who missed nothing, see no resync.
	p.hub.ResyncAll()
	p.setListening(true)
	slog.InfoContext(ctx, "realtime.listener_ready")

	for {
		notification, err := p.wait(ctx, conn)
		if err != nil {
			return true, err
		}
		if notification != nil {
			p.receive(ctx, notification)
		}
	}
}

// proveDelivery sends a notification through the main pool and waits for it on the LISTEN
// connection. Behind a transaction-mode pooler LISTEN succeeds and then nothing ever arrives, so
// without this check every stream would look healthy and stay silent.
func (p *Postgres) proveDelivery(ctx context.Context, conn *pgx.Conn) error {
	probe := rand.Text()
	if err := p.notify(p.options.DB.WithContext(ctx), payload{Probe: probe}); err != nil {
		return err
	}
	for {
		notification, err := conn.WaitForNotification(ctx)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errNotDelivered
		}
		if err != nil {
			return fmt.Errorf("probe: %w", err)
		}
		if p.receive(ctx, notification) == probe {
			return nil
		}
	}
}

// wait returns the next notification, or nil after a quiet period in which the connection answered
// a ping. A connection that died without a TCP reset is found by that ping.
func (p *Postgres) wait(ctx context.Context, conn *pgx.Conn) (*pgconn.Notification, error) {
	waitContext, cancel := context.WithTimeout(ctx, p.options.KeepAlive)
	defer cancel()
	notification, err := conn.WaitForNotification(waitContext)
	if err == nil {
		return notification, nil
	}
	if ctx.Err() != nil || waitContext.Err() == nil || conn.IsClosed() {
		return nil, fmt.Errorf("wait: %w", err)
	}
	pingContext, cancelPing := context.WithTimeout(ctx, p.options.ConnectTimeout)
	defer cancelPing()
	if err := conn.Ping(pingContext); err != nil {
		return nil, fmt.Errorf("ping: %w", err)
	}
	return nil, nil
}

// receive dispatches one notification and returns its probe token, if it is a probe.
func (p *Postgres) receive(ctx context.Context, notification *pgconn.Notification) string {
	var body payload
	if err := json.Unmarshal([]byte(notification.Payload), &body); err != nil {
		slog.WarnContext(ctx, "realtime.message_rejected", "reason", "malformed")
		return ""
	}
	if body.Probe != "" {
		return body.Probe
	}
	// Anything with access to the database can notify, so messages are checked on arrival too.
	if body.Message == nil || body.Validate() != nil {
		slog.WarnContext(ctx, "realtime.message_rejected", "reason", "invalid")
		return ""
	}
	p.hub.Dispatch(*body.Message)
	return ""
}
