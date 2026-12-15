package commands

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
)

func TestWorkflowTaskCommandArguments(t *testing.T) {
	_, err := taskIDArgument("workflow:retry", nil)
	require.Error(t, err)
	_, err = taskIDArgument("workflow:retry", []string{"--queue=mail"})
	require.Error(t, err)
	id, err := taskIDArgument("workflow:retry", []string{" 7b0c "})
	require.NoError(t, err)
	assert.Equal(t, "7b0c", id)

	limit, err := intFlag([]string{"--limit=20"}, "limit", 50, 200)
	require.NoError(t, err)
	assert.Equal(t, 20, limit)
	limit, err = intFlag(nil, "limit", 50, 200)
	require.NoError(t, err)
	assert.Equal(t, 50, limit)
	_, err = intFlag([]string{"--limit=201"}, "limit", 50, 200)
	require.Error(t, err)
	_, err = intFlag([]string{"--limit=abc"}, "limit", 50, 200)
	require.Error(t, err)
}

func TestWorkflowPruneRejectsTooShortRetention(t *testing.T) {
	err := NewWorkflowPruneCommand().Run([]string{"--older-than=5m"})
	require.ErrorContains(t, err, "at least 1h")
	err = NewWorkflowPruneCommand().Run([]string{"--batch=0"})
	require.ErrorContains(t, err, "--batch")
}

func TestWorkflowRunCommandArguments(t *testing.T) {
	_, err := runIDArgument("workflow:runs:show", nil)
	require.ErrorContains(t, err, "exactly one run ID")
	_, err = runIDArgument("workflow:runs:show", []string{"--status=failed"})
	require.Error(t, err)
	_, err = runIDArgument("workflow:runs:show", []string{"a", "b"})
	require.Error(t, err)
	id, err := runIDArgument("workflow:runs:show", []string{" 7b0c "})
	require.NoError(t, err)
	assert.Equal(t, "7b0c", id)

	// Arguments are rejected before any configuration or connection is opened.
	require.ErrorContains(t, NewWorkflowRunsCommand().Run([]string{"--limit=201"}), "--limit")
	require.ErrorContains(t, NewWorkflowRunsShowCommand().Run(nil), "run ID")
	require.ErrorContains(t, NewWorkflowRunsRetryCommand().Run(nil), "run ID")
	require.ErrorContains(t, NewWorkflowRunsCancelCommand().Run([]string{"--force"}), "run ID")
	require.ErrorContains(t, NewWorkflowRunsPruneCommand().Run([]string{"--older-than=5m"}), "at least 1h")
	require.ErrorContains(t, NewWorkflowRunsPruneCommand().Run([]string{"--batch=0"}), "--batch")
	require.ErrorContains(t, NewWorkflowRunsRecoverCommand().Run([]string{"--batch=501"}), "--batch")
}

func TestWorkflowRunCommandsAreRegisteredWithStableNames(t *testing.T) {
	names := map[string]string{}
	for _, command := range []interface {
		Name() string
		Usage() string
		Description() string
	}{
		NewWorkflowRunsCommand(), NewWorkflowRunsShowCommand(), NewWorkflowRunsRetryCommand(),
		NewWorkflowRunsCancelCommand(), NewWorkflowRunsPruneCommand(), NewWorkflowRunsRecoverCommand(),
	} {
		assert.NotEmpty(t, command.Description())
		names[command.Name()] = command.Usage()
	}
	assert.Equal(t, map[string]string{
		"workflow:runs":         "workflow:runs [--workflow=name] [--status=failed] [--limit=50]",
		"workflow:runs:show":    "workflow:runs:show <run-id>",
		"workflow:runs:retry":   "workflow:runs:retry <run-id>",
		"workflow:runs:cancel":  "workflow:runs:cancel <run-id>",
		"workflow:runs:prune":   "workflow:runs:prune [--older-than=720h] [--batch=1000]",
		"workflow:runs:recover": "workflow:runs:recover [--batch=500]",
	}, names)
}

func TestWorkflowRunRowsShowStateAndNeverData(t *testing.T) {
	created := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	wake := created.Add(time.Hour)
	rows := workflowRunRows([]durable.RunSummary{{
		ID: "run-1", Workflow: "research-report", Status: durable.StatusFailed, FailedStep: "publish",
		Error: "publisher rejected the draft", WakeAt: &wake, CreatedAt: created,
	}})
	assert.Equal(t, [][]string{{"run-1", "research-report", "failed", "publish", "2026-12-06T11:00:00Z", "2026-12-06T10:00:00Z"}}, rows)

	steps := workflowStepRows([]durable.StepSummary{
		{Name: "draft", Kind: "step", Status: "completed", Attempts: 1},
		{Name: "review", Kind: "wait", Status: "pending", WakeAt: &wake, TokenID: "secret-token"},
		{Name: "publish", Kind: "step", Status: "failed", Attempts: 3, Error: "publisher rejected the draft"},
	})
	assert.Equal(t, [][]string{
		{"draft", "step", "completed", "1", "", ""},
		{"review", "wait", "pending", "0", "2026-12-06T11:00:00Z", ""},
		{"publish", "step", "failed", "3", "", "publisher rejected the draft"},
	}, steps, "token IDs let anyone resume a run, so the step table leaves them out")
	assert.Empty(t, formatOptionalTime(nil))
}
