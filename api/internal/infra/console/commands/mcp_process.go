package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/fastagi/fastbuild/api/internal/infra/mcp"
)

// Stable error codes of the project tools.
const (
	mcpCodeInvalidArguments = "invalid_arguments"
	mcpCodeNotAvailable     = "not_available"
	mcpCodeTimeout          = "timeout"
	mcpCodeOutputTooLarge   = "output_too_large"
	mcpCodeFailed           = "failed"
)

const (
	// mcpMaxProcessOutput bounds what one stream of a child process may contribute to a result.
	mcpMaxProcessOutput = 1 << 20
	// mcpProcessWaitDelay bounds how long a killed child's descendants may hold its pipes open.
	mcpProcessWaitDelay = 3 * time.Second
	mcpErrorTailLines   = 40
	mcpErrorTailBytes   = 8 << 10
)

// boundedProcess is one child process with a fixed argument vector. Nothing in it reaches a shell.
type boundedProcess struct {
	Dir     string
	Argv    []string
	Env     []string // appended to the server's environment
	Timeout time.Duration
}

type processOutcome struct {
	Stdout    []byte
	Stderr    []byte
	ExitCode  int
	Truncated bool
	Seconds   float64
}

// cappedBuffer keeps the first limit bytes and counts the rest as truncated, so a noisy child
// cannot grow the server's memory.
type cappedBuffer struct {
	data      []byte
	limit     int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - len(b.data); room >= len(p) {
		b.data = append(b.data, p...)
	} else {
		b.data = append(b.data, p[:max(room, 0)]...)
		b.truncated = true
	}
	return len(p), nil
}

// mcpRunProcess is the process seam; tests replace it to avoid slow builds.
var mcpRunProcess = runBoundedProcess

// runBoundedProcess runs spec to completion or kills it, with its process group, at the timeout.
// A non-zero exit is an outcome, not an error: the caller decides what it means.
func runBoundedProcess(ctx context.Context, spec boundedProcess) (processOutcome, error) {
	program, err := exec.LookPath(spec.Argv[0])
	if err != nil {
		return processOutcome{}, &mcp.ToolError{
			Code:    mcpCodeNotAvailable,
			Message: fmt.Sprintf("%s is not installed or not on PATH", spec.Argv[0]),
		}
	}
	ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, program, spec.Argv[1:]...)
	cmd.Dir = spec.Dir
	cmd.Env = append(os.Environ(), spec.Env...)
	// Stdin stays nil (the null device): a child must never read the protocol stream.
	stdout := &cappedBuffer{limit: mcpMaxProcessOutput}
	stderr := &cappedBuffer{limit: mcpMaxProcessOutput}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = mcpProcessWaitDelay
	isolateProcessGroup(cmd)

	started := time.Now()
	runErr := cmd.Run()
	outcome := processOutcome{
		Stdout: stdout.data, Stderr: stderr.data,
		Truncated: stdout.truncated || stderr.truncated,
		Seconds:   time.Since(started).Round(100 * time.Millisecond).Seconds(),
	}
	command := strings.Join(spec.Argv, " ")
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return outcome, &mcp.ToolError{
			Code:    mcpCodeTimeout,
			Message: fmt.Sprintf("%s did not finish within %s and was stopped", command, spec.Timeout),
			Details: map[string]any{
				"timeout_seconds": spec.Timeout.Seconds(),
				"output_tail":     outputTail(outcome.Stdout, outcome.Stderr),
			},
		}
	}
	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exitErr):
		outcome.ExitCode = exitErr.ExitCode()
	default:
		return outcome, &mcp.ToolError{Code: mcpCodeFailed, Message: fmt.Sprintf("%s: %v", command, runErr)}
	}
	return outcome, nil
}

// outputTail returns the last lines of the streams, bounded, for an error's details.
func outputTail(streams ...[]byte) []string {
	var lines []string
	for _, stream := range streams {
		if len(stream) > mcpErrorTailBytes {
			stream = stream[len(stream)-mcpErrorTailBytes:]
		}
		for _, line := range strings.Split(strings.TrimRight(string(stream), "\n"), "\n") {
			if strings.TrimSpace(line) != "" {
				lines = append(lines, strings.ToValidUTF8(line, "?"))
			}
		}
	}
	if len(lines) > mcpErrorTailLines {
		lines = lines[len(lines)-mcpErrorTailLines:]
	}
	return lines
}
