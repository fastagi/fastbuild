package database

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"sync"

	"gorm.io/gorm"
)

var (
	// ErrTransactionDatabaseRequired reports a transaction helper called without a database handle.
	ErrTransactionDatabaseRequired = errors.New("database: transaction requires a database handle")
	// ErrTransactionCallbackRequired reports a transaction helper called without a callback.
	ErrTransactionCallbackRequired = errors.New("database: transaction requires a callback")
)

type afterCommitContextKey struct{}

// afterCommitBinding ties a hook collector to the transaction handle it belongs to, so a context
// that was later rebound to a different transaction with ContextWithTransaction does not reuse it.
type afterCommitBinding struct {
	tx        *gorm.DB
	collector *afterCommitCollector
}

// afterCommitCollector holds the hooks of one outermost transaction.
type afterCommitCollector struct {
	mu       sync.Mutex
	hooks    []func(context.Context)
	finished bool
}

// add queues fn and reports false when the transaction has already finished.
func (c *afterCommitCollector) add(fn func(context.Context)) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finished {
		return false
	}
	c.hooks = append(c.hooks, fn)
	return true
}

func (c *afterCommitCollector) mark() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.hooks)
}

// truncate discards the hooks registered after mark.
func (c *afterCommitCollector) truncate(mark int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if mark < len(c.hooks) {
		clear(c.hooks[mark:])
		c.hooks = c.hooks[:mark]
	}
}

// finish closes the collector and returns the hooks registered so far.
func (c *afterCommitCollector) finish() []func(context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	hooks := c.hooks
	c.hooks = nil
	c.finished = true
	return hooks
}

func collectorFromContext(ctx context.Context) (*afterCommitCollector, bool) {
	tx, ok := TransactionFromContext(ctx)
	if !ok {
		return nil, false
	}
	binding, ok := ctx.Value(afterCommitContextKey{}).(afterCommitBinding)
	if !ok || binding.tx != tx || binding.collector == nil {
		return nil, false
	}
	return binding.collector, true
}

func bindTransaction(ctx context.Context, tx *gorm.DB, collector *afterCommitCollector) context.Context {
	ctx = ContextWithTransaction(ctx, tx)
	return context.WithValue(ctx, afterCommitContextKey{}, afterCommitBinding{tx: tx, collector: collector})
}

// RunInTransaction owns one database transaction for fn.
//
// Without a transaction in ctx it begins one on db, binds it to the context passed to fn (so
// repositories using ResolveContextDB join it), and commits when fn returns nil. After that
// outermost commit succeeds, the hooks registered with AfterCommit run once, in registration
// order, on the calling goroutine. A returned error, a panic, or a failed commit rolls back and
// discards every hook.
//
// With a transaction already in ctx it joins: fn runs with the same context, in the same
// transaction, with no savepoint, and shares the outer owner's hooks. An error returned by a
// joined fn does not roll anything back by itself; the outer owner decides by returning it or not.
// Use RunInSavepoint when the inner unit must be able to roll back on its own.
//
// The context passed to fn must not escape fn.
func RunInTransaction(ctx context.Context, db *gorm.DB, fn func(ctx context.Context) error) error {
	if fn == nil {
		return ErrTransactionCallbackRequired
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, active := TransactionFromContext(ctx); active {
		return fn(ctx)
	}
	return runOutermost(ctx, db, fn)
}

// RunInSavepoint behaves like RunInTransaction when ctx carries no transaction. When ctx already
// carries one, fn runs under a savepoint in it: an error or panic from fn rolls back only the work
// done inside fn and discards only the hooks registered inside fn, and the outer transaction stays
// usable. Hooks that survive still wait for the outermost commit.
func RunInSavepoint(ctx context.Context, db *gorm.DB, fn func(ctx context.Context) error) error {
	if fn == nil {
		return ErrTransactionCallbackRequired
	}
	if ctx == nil {
		ctx = context.Background()
	}
	outer, active := TransactionFromContext(ctx)
	if !active {
		return runOutermost(ctx, db, fn)
	}

	collector, collecting := collectorFromContext(ctx)
	mark := 0
	if collecting {
		mark = collector.mark()
	}
	released := false
	defer func() {
		if !released && collecting {
			collector.truncate(mark)
		}
	}()
	err := outer.WithContext(ctx).Transaction(func(savepoint *gorm.DB) error {
		if collecting {
			return fn(bindTransaction(ctx, savepoint, collector))
		}
		return fn(ContextWithTransaction(ctx, savepoint))
	})
	released = err == nil
	return err
}

func runOutermost(ctx context.Context, db *gorm.DB, fn func(ctx context.Context) error) error {
	if db == nil {
		return ErrTransactionDatabaseRequired
	}
	collector := &afterCommitCollector{}
	// finish also runs on rollback and panic, so a leaked transaction context cannot queue a hook
	// that nothing would ever run.
	defer collector.finish()

	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(bindTransaction(ctx, tx, collector))
	})
	if err != nil {
		return err
	}

	hookContext := context.WithoutCancel(ctx)
	for _, hook := range collector.finish() {
		runAfterCommitHook(hookContext, hook)
	}
	return nil
}

// AfterCommit starts a side effect only once the data it depends on is durable and visible.
//
// Inside a transaction owned by RunInTransaction or RunInSavepoint, fn is deferred until the
// outermost commit succeeds and is dropped when the transaction (or the savepoint fn was
// registered in) rolls back. A deferred fn receives a context that keeps the request values but
// neither carries the finished transaction nor is canceled with the request, and a panic in it is
// recovered and logged so later hooks still run. A deferred fn cannot fail the already-committed
// transaction; work that must not be lost belongs in a durable queue row written inside it.
//
// Outside a transaction fn runs immediately with ctx, unchanged, and its panic propagates.
//
// A transaction bound only with ContextWithTransaction has no owner that could run hooks, so fn
// also runs immediately there, before that transaction commits, rather than being silently
// dropped. Own transactions through RunInTransaction to get the deferral. The same applies to a
// context that outlived its transaction.
func AfterCommit(ctx context.Context, fn func(ctx context.Context)) {
	if fn == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if collector, ok := collectorFromContext(ctx); ok && collector.add(fn) {
		return
	}
	fn(ctx)
}

func runAfterCommitHook(ctx context.Context, hook func(context.Context)) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.ErrorContext(ctx, "database.after_commit_hook_panicked",
				"panic", recovered,
				"stack", string(debug.Stack()),
			)
		}
	}()
	hook(ctx)
}
