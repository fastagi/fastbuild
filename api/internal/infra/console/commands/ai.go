package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
	"github.com/fastagi/fastbuild/api/internal/infra"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
)

// AIChatCommand sends a prompt to the configured AI provider.
//
// By default it streams the response token-by-token (when the provider
// supports it). Pass --no-stream for a one-shot response.
type AIChatCommand struct {
	output *console.Output
}

func NewAIChatCommand() *AIChatCommand {
	return &AIChatCommand{output: console.NewOutput()}
}

func (c *AIChatCommand) Name() string        { return "ai:chat" }
func (c *AIChatCommand) Description() string { return "Send a prompt to the configured AI provider" }
func (c *AIChatCommand) Usage() string {
	return `ai:chat [--provider=openai|anthropic] [--model=provider-model] [--system="You are terse"] [--effort=low] [--no-stream] "prompt"`
}

func (c *AIChatCommand) Run(args []string) error {
	req, noStream, err := parseAIChatArgs(args)
	if err != nil {
		return err
	}

	cfg, err := config.LoadAIConfig()
	if err != nil {
		return err
	}
	manager := ai.NewManager(aiRuntimeConfig(cfg))
	ctx := context.Background()

	if noStream {
		return c.runOneShot(ctx, manager, req)
	}

	// Try streaming first; fall back to one-shot if the provider doesn't
	// support it. This keeps the CLI working with any future provider that
	// only implements the base Provider interface.
	if err := c.runStream(ctx, manager, req); err != nil {
		if errors.Is(err, ai.ErrStreamingUnsupported) {
			return c.runOneShot(ctx, manager, req)
		}
		return err
	}
	return nil
}

func (c *AIChatCommand) runOneShot(ctx context.Context, m *ai.Manager, req *ai.TextRequest) error {
	resp, err := m.GenerateText(ctx, req)
	if err != nil {
		return err
	}
	c.output.Title("AI Response")
	c.output.TwoColumn("Provider", resp.Provider)
	c.output.TwoColumn("Model", resp.Model)
	reportFailover(os.Stderr, resp.Attempts)
	c.output.NewLine()
	c.output.Line("%s", resp.Text)
	return nil
}

func (c *AIChatCommand) runStream(ctx context.Context, m *ai.Manager, req *ai.TextRequest) error {
	ch, err := m.GenerateTextStream(ctx, req)
	if err != nil {
		return err
	}
	for chunk := range ch {
		if chunk.Err != nil {
			fmt.Fprintln(os.Stdout) // newline after partial output
			return chunk.Err
		}
		if chunk.Completion != nil && chunk.Completion.FinishReason == ai.FinishReasonRefusal {
			fmt.Fprintln(os.Stdout)
			return ai.ErrRefused
		}
		if chunk.Completion != nil {
			fmt.Fprintln(os.Stdout)
			reportFailover(os.Stderr, chunk.Completion.Attempts)
			return nil
		}
		// Write directly to stdout so terminals flush per chunk.
		fmt.Fprint(os.Stdout, chunk.Delta)
	}
	fmt.Fprintln(os.Stdout)
	return nil
}

// reportFailover says which targets did not answer, so an answer from a fallback is not mistaken for
// one from the requested model.
func reportFailover(out io.Writer, attempts []ai.Attempt) {
	for _, attempt := range attempts {
		if attempt.Outcome != ai.AttemptAnswered {
			fmt.Fprintf(out, "%s/%s did not answer: %s\n", attempt.Provider, attempt.Model, attempt.Outcome)
		} else if len(attempts) > 1 {
			fmt.Fprintf(out, "%s/%s answered instead\n", attempt.Provider, attempt.Model)
		}
	}
}

func aiRuntimeConfig(cfg config.AIConfig) ai.Config {
	return ai.Config{
		Enabled:         cfg.Enabled,
		DefaultProvider: cfg.DefaultProvider,
		DefaultModel:    cfg.DefaultModel,
		RequestTimeout:  cfg.RequestTimeout,
		Fallbacks:       infra.AIFallbackTargets(cfg.Fallbacks),
		FailoverTimeout: cfg.FailoverTimeout,
		Limits: ai.RequestLimits{
			MaxInputBytes:       cfg.MaxInputBytes,
			MaxResponseBytes:    cfg.MaxResponseBytes,
			MaxStreamEventBytes: cfg.MaxStreamEventBytes,
		},
		OpenAI: ai.ProviderConfig{
			APIKey:  cfg.OpenAI.APIKey,
			BaseURL: cfg.OpenAI.BaseURL,
		},
		Anthropic: ai.ProviderConfig{
			APIKey:  cfg.Anthropic.APIKey,
			BaseURL: cfg.Anthropic.BaseURL,
		},
	}
}

func parseAIChatArgs(args []string) (*ai.TextRequest, bool, error) {
	req := &ai.TextRequest{}
	noStream := false
	promptParts := make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--provider" && i+1 < len(args):
			i++
			req.Provider = args[i]
		case strings.HasPrefix(arg, "--provider="):
			req.Provider = strings.TrimPrefix(arg, "--provider=")
		case arg == "--model" && i+1 < len(args):
			i++
			req.Model = args[i]
		case strings.HasPrefix(arg, "--model="):
			req.Model = strings.TrimPrefix(arg, "--model=")
		case (arg == "--system" || arg == "--instructions") && i+1 < len(args):
			i++
			req.Instructions = args[i]
		case strings.HasPrefix(arg, "--system="):
			req.Instructions = strings.TrimPrefix(arg, "--system=")
		case strings.HasPrefix(arg, "--instructions="):
			req.Instructions = strings.TrimPrefix(arg, "--instructions=")
		case arg == "--effort" && i+1 < len(args):
			i++
			req.ReasoningEffort = args[i]
		case strings.HasPrefix(arg, "--effort="):
			req.ReasoningEffort = strings.TrimPrefix(arg, "--effort=")
		case arg == "--no-stream":
			noStream = true
		case strings.HasPrefix(arg, "--"):
			return nil, false, fmt.Errorf("unknown flag: %s", arg)
		default:
			promptParts = append(promptParts, arg)
		}
	}

	req.Input = strings.TrimSpace(strings.Join(promptParts, " "))
	if req.Input == "" {
		return nil, false, fmt.Errorf("prompt is required")
	}

	return req, noStream, nil
}
