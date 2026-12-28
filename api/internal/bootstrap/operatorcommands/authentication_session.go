package operatorcommands

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/fastagi/fastbuild/api/internal/bootstrap"
	"github.com/fastagi/fastbuild/api/internal/bootstrap/schedules"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
	"github.com/fastagi/fastbuild/api/internal/wiring"
)

const (
	defaultAuthenticationSessionPruneBatch = schedules.DefaultAuthenticationSessionPruneBatch
	maxAuthenticationSessionPruneBatch     = 10_000
)

var errAuthenticationSessionMaintainerUnavailable = schedules.ErrAuthenticationSessionMaintainerUnavailable

// AuthenticationSessionPruneCommand removes one bounded batch of terminal sessions beyond retention.
type AuthenticationSessionPruneCommand struct {
	output *console.Output
}

func NewAuthenticationSessionPruneCommand() *AuthenticationSessionPruneCommand {
	return &AuthenticationSessionPruneCommand{output: console.NewOutput()}
}

func (c *AuthenticationSessionPruneCommand) Name() string { return "auth-session:prune" }
func (c *AuthenticationSessionPruneCommand) Description() string {
	return "Prune retained terminal authentication sessions and expired MFA challenges and OIDC states"
}
func (c *AuthenticationSessionPruneCommand) Usage() string {
	return "auth-session:prune [--batch=500]"
}

func (c *AuthenticationSessionPruneCommand) Run(args []string) error {
	batch, err := parseAuthenticationSessionPruneArgs(args)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if loggerErr := bootstrap.InitLogger(cfg); loggerErr != nil {
		return loggerErr
	}
	application, err := wiring.InitApplicationWithConfig(cfg)
	if err != nil {
		return fmt.Errorf("initialize authentication session cleanup: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sessions, signInState, err := runAuthenticationSessionPrune(ctx, application.AuthenticationSessions, batch)
	if err != nil {
		return err
	}
	c.output.Success("Pruned %d authentication session(s) and %d expired sign-in challenge(s)", sessions, signInState)
	return nil
}

// runAuthenticationSessionPrune performs the same operation as the auth-session:prune schedule.
func runAuthenticationSessionPrune(
	ctx context.Context,
	maintainer domain.AuthenticationSessionMaintainer,
	batch int,
) (sessions, signInState int64, err error) {
	sessions, err = schedules.PruneAuthenticationSessions(ctx, maintainer, batch)
	if err != nil {
		return sessions, 0, err
	}
	signInState, err = schedules.PruneExpiredSignInState(ctx, maintainer, batch)
	return sessions, signInState, err
}

func parseAuthenticationSessionPruneArgs(args []string) (int, error) {
	batch := defaultAuthenticationSessionPruneBatch
	for index := 0; index < len(args); index++ {
		argument := args[index]
		switch {
		case argument == "--batch" && index+1 < len(args):
			index++
			value, err := strconv.Atoi(args[index])
			if err != nil {
				return 0, fmt.Errorf("invalid --batch value %q: %w", args[index], err)
			}
			batch = value
		case strings.HasPrefix(argument, "--batch="):
			value, err := strconv.Atoi(strings.TrimPrefix(argument, "--batch="))
			if err != nil {
				return 0, fmt.Errorf("invalid --batch value: %w", err)
			}
			batch = value
		default:
			return 0, fmt.Errorf("unknown authentication session prune argument %q", argument)
		}
	}
	if batch < 1 || batch > maxAuthenticationSessionPruneBatch {
		return 0, fmt.Errorf("--batch must be between 1 and %d", maxAuthenticationSessionPruneBatch)
	}
	return batch, nil
}
