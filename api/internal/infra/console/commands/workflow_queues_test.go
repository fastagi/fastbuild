package commands

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
)

func TestWorkflowPauseArguments(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	queue, until, err := pauseArguments([]string{" mail "}, now)
	require.NoError(t, err)
	assert.Equal(t, "mail", queue)
	assert.True(t, until.IsZero())
	_, until, err = pauseArguments([]string{"--for=30m", "mail"}, now)
	require.NoError(t, err)
	assert.Equal(t, now.Add(30*time.Minute), until)
	_, until, err = pauseArguments([]string{"mail", "--until=2026-01-01T13:00:00Z"}, now)
	require.NoError(t, err)
	assert.True(t, until.Equal(now.Add(time.Hour)))

	for name, args := range map[string][]string{
		"no queue":   nil,
		"two queues": {"mail", "reports"},
		"past":       {"mail", "--until=2026-01-01T11:00:00Z"},
		"duration":   {"mail", "--for=soon"},
		"both":       {"mail", "--for=1h", "--until=2026-01-01T13:00:00Z"},
		"unknown":    {"mail", "--util=2026-01-01T13:00:00Z"},
	} {
		_, _, err := pauseArguments(args, now)
		require.Error(t, err, name)
	}
	// Arguments are rejected before any configuration or connection is opened.
	require.ErrorContains(t, NewWorkflowPauseCommand().Run(nil), "queue name")
	require.ErrorContains(t, NewWorkflowResumeCommand().Run([]string{"--all"}), "queue name")
	require.ErrorContains(t, NewWorkflowPausedCommand().Run([]string{"mail"}), "no arguments")
}

func TestPausedQueueRows(t *testing.T) {
	paused := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	until := paused.Add(time.Hour)
	assert.Equal(t, [][]string{
		{"mail", "2026-01-01T12:00:00Z", "2026-01-01T13:00:00Z"},
		{"reports", "2026-01-01T12:00:00Z", "resumed"},
	}, pausedQueueRows([]workflow.QueuePause{{Queue: "mail", PausedAt: paused, Until: &until}, {Queue: "reports", PausedAt: paused}}))
}
