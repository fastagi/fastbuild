package durable

import (
	"context"
	"database/sql/driver"
	"fmt"
	"time"
)

// jsonDocument binds JSON as text. A plain []byte is sent as bytea under the PostgreSQL simple
// protocol, the runtime default, which a jsonb column rejects.
type jsonDocument []byte

func (d jsonDocument) Value() (driver.Value, error) {
	if d == nil {
		return nil, nil
	}
	return string(d), nil
}

func (d *jsonDocument) Scan(source any) error {
	switch value := source.(type) {
	case nil:
		*d = nil
	case []byte:
		*d = append((*d)[:0], value...)
	case string:
		*d = append((*d)[:0], value...)
	default:
		return fmt.Errorf("scan workflow json: unsupported type %T", source)
	}
	return nil
}

// runPO is one row of workflow_runs.
type runPO struct {
	ID                string       `gorm:"column:id;type:uuid;primaryKey"`
	Workflow          string       `gorm:"column:workflow;size:128;not null"`
	Queue             string       `gorm:"column:queue;size:128;not null"`
	IdempotencyKey    *string      `gorm:"column:idempotency_key;size:128"`
	Status            Status       `gorm:"column:status;size:20;not null;index:idx_workflow_runs_wake,priority:1"`
	Input             jsonDocument `gorm:"column:input;type:jsonb;not null"`
	Output            jsonDocument `gorm:"column:output;type:jsonb"`
	FailedStep        string       `gorm:"column:failed_step;size:128;not null;default:''"`
	ErrorMessage      string       `gorm:"column:error_message;size:2000;not null;default:''"`
	WakeAt            *time.Time   `gorm:"column:wake_at;index:idx_workflow_runs_wake,priority:2"`
	LeaseToken        string       `gorm:"column:lease_token;size:64;not null;default:''"`
	LeaseExpiresAt    *time.Time   `gorm:"column:lease_expires_at"`
	FencingToken      int64        `gorm:"column:fencing_token;not null;default:0"`
	Advances          int64        `gorm:"column:advances;not null;default:0"`
	CancelRequestedAt *time.Time   `gorm:"column:cancel_requested_at"`
	CreatedAt         time.Time    `gorm:"column:created_at;not null"`
	UpdatedAt         time.Time    `gorm:"column:updated_at;not null"`
	FinishedAt        *time.Time   `gorm:"column:finished_at"`
}

func (runPO) TableName() string { return "workflow_runs" }

// stepPO is one row of workflow_run_steps.
type stepPO struct {
	ID           string       `gorm:"column:id;type:uuid;primaryKey"`
	RunID        string       `gorm:"column:run_id;type:uuid;not null;uniqueIndex:idx_workflow_run_steps_run_name,priority:1"`
	Name         string       `gorm:"column:name;size:128;not null;uniqueIndex:idx_workflow_run_steps_run_name,priority:2"`
	Kind         string       `gorm:"column:kind;size:10;not null"`
	Status       string       `gorm:"column:status;size:20;not null"`
	Attempts     int          `gorm:"column:attempts;not null;default:0"`
	Result       jsonDocument `gorm:"column:result;type:jsonb"`
	ErrorMessage string       `gorm:"column:error_message;size:2000;not null;default:''"`
	WakeAt       *time.Time   `gorm:"column:wake_at"`
	CreatedAt    time.Time    `gorm:"column:created_at;not null"`
	UpdatedAt    time.Time    `gorm:"column:updated_at;not null"`
}

func (stepPO) TableName() string { return "workflow_run_steps" }

// lease identifies one fenced ownership interval of a run.
type lease struct {
	runID   string
	token   string
	fencing int64
}

// suspension ends an advance without finishing the run.
type suspension struct {
	status Status
	wakeAt time.Time
	now    time.Time
	// step is written with the suspension when set.
	step *stepPO
	// pendingTokenID makes the suspension conditional on that wait step still being pending.
	pendingTokenID string
	// enqueue schedules the advance job for wakeAt. Without it the caller relies on the queue
	// retrying the current job, or on recovery.
	enqueue bool
	queue   string
}

// completion finishes a run.
type completion struct {
	status       Status
	output       []byte
	failedStep   string
	errorMessage string
	now          time.Time
}

// waker schedules an advance of a run. Called inside the store's transaction, it must join it.
type waker interface {
	wake(ctx context.Context, queue, runID string, delay time.Duration) error
}

// store persists runs and steps. Every method is one atomic unit. Methods taking a lease write
// only while that lease still owns the run: they return ErrLeaseLost when another worker took
// over, and errRunCanceled after turning a cancel request into the canceled status.
type store interface {
	// insertRun stores a pending run and schedules its first advance. With an idempotency key
	// that already exists for the workflow it returns the existing ID and created=false.
	insertRun(ctx context.Context, run *runPO) (id string, created bool, err error)
	// claim takes the run's lease when it is due and unowned. It returns a nil run otherwise.
	claim(ctx context.Context, runID, token string, now, until time.Time) (*runPO, []stepPO, error)
	heartbeat(ctx context.Context, l lease, now, until time.Time) (cancelRequested bool, err error)
	// saveStep inserts the step or updates it while it is still pending.
	saveStep(ctx context.Context, l lease, step *stepPO, now, until time.Time) error
	// suspend releases the lease. When pendingTokenID no longer names a pending step it does not
	// suspend and returns that step instead.
	suspend(ctx context.Context, l lease, s suspension) (suspended bool, token *stepPO, err error)
	finish(ctx context.Context, l lease, c completion) error
	// timeOutWait marks a pending wait step timed out and returns the step as it is afterwards.
	timeOutWait(ctx context.Context, l lease, stepID string, now, until time.Time) (*stepPO, error)

	resume(ctx context.Context, tokenID string, value []byte, now time.Time) (ResumeResult, error)
	cancel(ctx context.Context, runID string, now time.Time) error
	retry(ctx context.Context, runID string, now time.Time) error
	recoverLost(ctx context.Context, now, staleBefore time.Time, limit int) (int, error)
	prune(ctx context.Context, before time.Time, batch int) (int64, error)
	get(ctx context.Context, runID string) (*runPO, []stepPO, error)
	list(ctx context.Context, filter ListFilter) ([]runPO, error)
}
