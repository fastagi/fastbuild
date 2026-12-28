package operatorcommands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fastagi/fastbuild/api/internal/app"
	"github.com/fastagi/fastbuild/api/internal/bootstrap"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
	"github.com/fastagi/fastbuild/api/internal/wiring"
)

const (
	keysReencryptAreaAll     = "all"
	keysReencryptAreaMFA     = "mfa"
	keysReencryptAreaWebhook = "webhook"

	defaultKeysReencryptBatch = 200
	maxKeysReencryptBatch     = 1000
	keysReencryptBatchTimeout = time.Minute
	keysReencryptAuditTimeout = 10 * time.Second
)

var errKeysReencryptIncomplete = errors.New(
	"some stored secrets could not be decrypted with any configured key; keep the previous keys configured",
)

type keysReencryptArguments struct {
	area   string
	batch  int
	dryRun bool
}

// secretReencryptBatch moves one bounded batch of one area's secrets to the current key.
type secretReencryptBatch func(context.Context, domain.SecretReencryptionRequest) (*domain.SecretReencryptionResult, error)

type keysReencryptTotals struct {
	Reencrypted int
	Failed      int
	Conflicts   int
	Batches     int
}

type keysReencryptArea struct {
	name  string
	label string
	run   secretReencryptBatch
}

// KeysReencryptCommand moves stored ciphertexts to the current encryption key after a key rotation.
type KeysReencryptCommand struct {
	output *console.Output
}

func NewKeysReencryptCommand() *KeysReencryptCommand {
	return &KeysReencryptCommand{output: console.NewOutput()}
}

func (c *KeysReencryptCommand) Name() string { return "keys:reencrypt" }
func (c *KeysReencryptCommand) Description() string {
	return "Re-encrypt stored MFA and webhook secrets with the current encryption key"
}
func (c *KeysReencryptCommand) Usage() string {
	return "keys:reencrypt [--area=all|mfa|webhook] [--batch=200] [--dry-run]"
}

func (c *KeysReencryptCommand) Run(args []string) error {
	parsed, err := parseKeysReencryptArguments(args)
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
		return fmt.Errorf("initialize key re-encryption: %w", err)
	}
	areas, skipped, err := selectKeysReencryptAreas(parsed.area, cfg, application)
	if err != nil {
		return err
	}
	for _, reason := range skipped {
		c.output.Info("%s", reason)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	incomplete := false
	for _, area := range areas {
		totals, runErr := runKeysReencryptArea(ctx, area.run, parsed.batch, parsed.dryRun)
		c.report(area, parsed.dryRun, totals)
		if !parsed.dryRun && totals.Reencrypted > 0 {
			if auditErr := recordKeysReencryptAudit(ctx, application.AuditRecorder, area.name, totals); auditErr != nil {
				c.output.Warning("%s secrets were re-encrypted, but the operator audit record failed", area.label)
			}
		}
		if runErr != nil {
			return fmt.Errorf("re-encrypt %s secrets: %w (run the command again to continue)", area.name, runErr)
		}
		incomplete = incomplete || totals.Failed > 0
	}
	if incomplete {
		return errKeysReencryptIncomplete
	}
	return nil
}

func (c *KeysReencryptCommand) report(area keysReencryptArea, dryRun bool, totals keysReencryptTotals) {
	verb := "re-encrypted"
	if dryRun {
		verb = "would re-encrypt"
	}
	c.output.Success("%s: %s %d secret(s); %d failed; %d changed concurrently",
		area.label, verb, totals.Reencrypted, totals.Failed, totals.Conflicts)
	if totals.Failed > 0 {
		c.output.Warning("%s: %d secret(s) cannot be decrypted with any configured key; see the %s log events",
			area.label, totals.Failed, area.name)
	}
	if totals.Conflicts > 0 {
		c.output.Warning("%s: %d secret(s) changed while the command ran; run it again", area.label, totals.Conflicts)
	}
}

// runKeysReencryptArea drains one area batch by batch. The store only returns secrets that are not
// on the current key, and the cursor always moves forward, so the loop ends even when some secrets
// cannot be decrypted, and a second run finds nothing left to do.
func runKeysReencryptArea(
	ctx context.Context,
	run secretReencryptBatch,
	batch int,
	dryRun bool,
) (keysReencryptTotals, error) {
	var totals keysReencryptTotals
	if run == nil {
		return totals, domain.ErrServiceUnavailable
	}
	var afterID uint64
	for {
		if err := ctx.Err(); err != nil {
			return totals, err
		}
		batchCtx, cancel := context.WithTimeout(ctx, keysReencryptBatchTimeout)
		result, err := run(batchCtx, domain.SecretReencryptionRequest{AfterID: afterID, Batch: batch, DryRun: dryRun})
		cancel()
		if result != nil {
			totals.Reencrypted += result.Reencrypted
			totals.Failed += result.Failed
			totals.Conflicts += result.Conflicts
			totals.Batches++
		}
		if err != nil {
			return totals, err
		}
		if result == nil {
			return totals, domain.ErrServiceUnavailable
		}
		if result.Done {
			return totals, nil
		}
		if result.NextAfterID <= afterID {
			return totals, errors.New("re-encryption cursor did not advance")
		}
		afterID = result.NextAfterID
	}
}

// selectKeysReencryptAreas resolves the requested areas against what this deployment configures.
// With --area=all an unconfigured area is skipped with a reason; asked for by name it is an error.
func selectKeysReencryptAreas(
	requested string,
	cfg *config.Config,
	application *app.Application,
) (areas []keysReencryptArea, skipped []string, err error) {
	if cfg == nil || application == nil {
		return nil, nil, domain.ErrServiceUnavailable
	}
	if requested == keysReencryptAreaAll || requested == keysReencryptAreaMFA {
		switch {
		case cfg.Authentication.MFAEncryptionKey == "":
			if requested == keysReencryptAreaMFA {
				return nil, nil, errors.New("AUTH_MFA_ENCRYPTION_KEY is not set; there are no MFA secrets to re-encrypt")
			}
			skipped = append(skipped, "MFA: skipped, AUTH_MFA_ENCRYPTION_KEY is not set")
		case application.MFASecretReencrypter == nil:
			return nil, nil, fmt.Errorf("MFA re-encryption: %w", domain.ErrServiceUnavailable)
		default:
			areas = append(areas, keysReencryptArea{
				name: keysReencryptAreaMFA, label: "MFA", run: application.MFASecretReencrypter.ReencryptMFASecrets,
			})
		}
	}
	if requested == keysReencryptAreaAll || requested == keysReencryptAreaWebhook {
		switch {
		case !cfg.Starters.Selected(config.StarterWebhook):
			if requested == keysReencryptAreaWebhook {
				return nil, nil, errors.New("webhook starter is not selected in OPTIONAL_STARTERS")
			}
			skipped = append(skipped, "Webhook: skipped, the webhook starter is not selected")
		case application.WebhookSecretReencrypter == nil:
			return nil, nil, fmt.Errorf("webhook re-encryption: %w", domain.ErrServiceUnavailable)
		default:
			areas = append(areas, keysReencryptArea{
				name: keysReencryptAreaWebhook, label: "Webhook", run: application.WebhookSecretReencrypter.ReencryptWebhookSecrets,
			})
		}
	}
	return areas, skipped, nil
}

func parseKeysReencryptArguments(args []string) (*keysReencryptArguments, error) {
	parsed := &keysReencryptArguments{area: keysReencryptAreaAll, batch: defaultKeysReencryptBatch}
	seen := map[string]struct{}{}
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if !strings.HasPrefix(argument, "--") {
			return nil, fmt.Errorf("unknown keys:reencrypt argument %q", argument)
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(argument, "--"), "=")
		if _, duplicate := seen[name]; duplicate {
			return nil, fmt.Errorf("duplicate keys:reencrypt flag --%s", name)
		}
		seen[name] = struct{}{}
		if name == "dry-run" {
			if hasValue {
				return nil, errors.New("keys:reencrypt flag --dry-run takes no value")
			}
			parsed.dryRun = true
			continue
		}
		if name != "area" && name != "batch" {
			return nil, fmt.Errorf("unknown keys:reencrypt flag --%s", name)
		}
		if !hasValue {
			if index+1 >= len(args) || strings.HasPrefix(args[index+1], "--") {
				return nil, fmt.Errorf("keys:reencrypt flag --%s requires a value", name)
			}
			index++
			value = args[index]
		}
		switch name {
		case "area":
			if value != keysReencryptAreaAll && value != keysReencryptAreaMFA && value != keysReencryptAreaWebhook {
				return nil, fmt.Errorf("--area must be one of all, mfa, webhook")
			}
			parsed.area = value
		case "batch":
			batch, err := strconv.Atoi(value)
			if err != nil || batch < 1 || batch > maxKeysReencryptBatch {
				return nil, fmt.Errorf("--batch must be between 1 and %d", maxKeysReencryptBatch)
			}
			parsed.batch = batch
		}
	}
	return parsed, nil
}

// recordKeysReencryptAudit records what a run re-encrypted with the system as actor. It stores
// counts only: no key, key identifier, or ciphertext. An interrupted run already changed rows, so
// the record is written even when ctx is canceled.
func recordKeysReencryptAudit(
	ctx context.Context,
	recorder domain.AuditLogRecorder,
	area string,
	totals keysReencryptTotals,
) error {
	if recorder == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keysReencryptAuditTimeout)
	defer cancel()
	return recorder.Record(ctx, &domain.AuditLog{
		ActorType:  domain.AuditActorSystem,
		Action:     "reencrypt",
		Resource:   "encryption_keys",
		TargetType: "encryption_area",
		TargetID:   area,
		Result:     domain.AuditResultSuccess,
		Method:     "CLI",
		Path:       "keys:reencrypt",
		RouteName:  "console.keys.reencrypt",
		StatusCode: 200,
		Metadata: map[string]any{
			"reencrypted": totals.Reencrypted,
			"failed":      totals.Failed,
			"conflicts":   totals.Conflicts,
		},
	})
}
