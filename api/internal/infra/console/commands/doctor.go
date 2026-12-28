package commands

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/bootstrap"
	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
	"github.com/fastagi/fastbuild/api/internal/infra/preflight"
	"github.com/fastagi/fastbuild/api/internal/starter"
	"github.com/fastagi/fastbuild/api/internal/wiring"
)

// DoctorCommand validates the local configuration schema, the same typed
// configuration snapshot used by the runtime, and the assembly `serve` validates
// before it listens. It is intentionally read-only.
type DoctorCommand struct {
	output             *console.Output
	suppressCompletion bool
}

const (
	doctorReportKind          = "fastbuild.doctor_report"
	doctorReportSchemaVersion = 1

	doctorFormatText = "text"
	doctorFormatJSON = "json"
)

type doctorOptions struct {
	envExample string
	format     string
}

type doctorCheckLevel string

const (
	checkOK      doctorCheckLevel = "ok"
	checkWarning doctorCheckLevel = "warning"
	checkFailure doctorCheckLevel = "failure"
)

type doctorCheck struct {
	level  doctorCheckLevel
	label  string
	detail string
}

type doctorReport struct {
	checks []doctorCheck
	// problems is the assembly validation list, identical to what `serve` prints when it refuses
	// to start. Each problem is also counted as one failing check.
	problems []preflight.Problem
}

type doctorConfigLoader func() (*config.Config, error)

// doctorAssemblyInspector returns the assembly problems for one configuration snapshot.
type doctorAssemblyInspector func(cfg *config.Config) []preflight.Problem

func NewDoctorCommand() *DoctorCommand {
	return &DoctorCommand{output: console.NewOutput()}
}

func (c *DoctorCommand) Name() string { return "doctor" }
func (c *DoctorCommand) Description() string {
	return "Validate the environment schema, runtime configuration, and assembly"
}
func (c *DoctorCommand) Usage() string {
	return "doctor [--env-example=path] [--format=text|json]"
}

func (c *DoctorCommand) SuppressCompletionOutput() bool {
	return c.suppressCompletion
}

func (c *DoctorCommand) Run(args []string) error {
	c.suppressCompletion = false
	options, err := parseDoctorArgs(args)
	if err != nil {
		return err
	}
	c.suppressCompletion = options.format == doctorFormatJSON

	report := auditDoctor(options.envExample, config.Load, inspectDoctorAssembly)
	if options.format == doctorFormatJSON {
		if err := writeDoctorReport(os.Stdout, report); err != nil {
			return err
		}
		if fail := report.failures(); fail > 0 {
			return fmt.Errorf("doctor found %d failing check(s)", fail)
		}
		return nil
	}

	c.output.Title("fastbuild doctor")
	for _, check := range report.checks {
		switch check.level {
		case checkOK:
			c.output.Line("  ✓ %s", check.label)
		case checkWarning:
			c.output.Warning("  ! %s — %s", check.label, check.detail)
		case checkFailure:
			c.output.Error("  ✗ %s — %s", check.label, check.detail)
		}
	}

	pass, warn, fail := report.counts()
	c.output.NewLine()
	c.output.Line("Result: %d ok, %d warning, %d fail", pass, warn, fail)
	if fail > 0 {
		return fmt.Errorf("doctor found %d failing check(s)", fail)
	}
	return nil
}

func parseDoctorArgs(args []string) (doctorOptions, error) {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	envExample := flags.String("env-example", "", "path to the environment example schema")
	format := flags.String("format", doctorFormatText, "output format: text or json")
	// Global options are applied by cmd/fastbuild before command dispatch.
	_ = flags.String("env", "", "")
	_ = flags.String("env-file", "", "")
	if err := flags.Parse(args); err != nil {
		return doctorOptions{}, err
	}
	if flags.NArg() != 0 {
		return doctorOptions{}, fmt.Errorf("doctor does not accept positional arguments")
	}
	if *format != doctorFormatText && *format != doctorFormatJSON {
		return doctorOptions{}, fmt.Errorf("--format must be text or json")
	}
	options := doctorOptions{envExample: ".env.example", format: *format}
	if strings.TrimSpace(*envExample) != "" {
		options.envExample = *envExample
		return options, nil
	}

	for _, candidate := range []string{".env.example", "api/.env.example"} {
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() {
			options.envExample = candidate
			return options, nil
		}
	}
	return options, nil
}

// inspectDoctorAssembly runs the same assembly validation as `serve`. The application is built
// with the database disabled, so doctor stays read-only and needs no database.
func inspectDoctorAssembly(cfg *config.Config) []preflight.Problem {
	if err := starter.ValidateConfig(cfg); err != nil {
		return []preflight.Problem{{
			Code:    preflight.CodeStarterSelection,
			Owner:   preflight.OwnerCore,
			Message: err.Error(),
			Hint:    "fix OPTIONAL_STARTERS or the starter manifests",
		}}
	}

	offline := *cfg
	offline.Database.Enabled = false
	// Providers log that the database is disabled, which is true only of this offline copy; keep
	// that line out of the report so it does not contradict the configuration doctor just checked.
	previousLogOutput := log.Writer()
	log.SetOutput(io.Discard)
	application, err := wiring.InitApplicationWithConfig(&offline)
	log.SetOutput(previousLogOutput)
	if err != nil {
		return []preflight.Problem{{
			Code:    preflight.CodeAssemblyUnavailable,
			Owner:   preflight.OwnerCore,
			Message: fmt.Sprintf("the application could not be assembled without a database: %v", err),
			Hint:    "fix the reported provider error; assembly validation needs the dependency graph to build",
		}}
	}

	previousMode := gin.Mode()
	gin.SetMode(gin.ReleaseMode)
	defer gin.SetMode(previousMode)
	_, problems := bootstrap.AssembleHTTPRoutes(gin.New(), application)
	return problems
}

type doctorReportDocument struct {
	Kind          string               `json:"kind"`
	SchemaVersion int                  `json:"schema_version"`
	OK            bool                 `json:"ok"`
	Checks        []doctorCheckPayload `json:"checks"`
	Problems      []preflight.Problem  `json:"problems"`
}

type doctorCheckPayload struct {
	Level  doctorCheckLevel `json:"level"`
	Label  string           `json:"label"`
	Detail string           `json:"detail,omitempty"`
}

func writeDoctorReport(writer io.Writer, report doctorReport) error {
	document := doctorReportDocument{
		Kind:          doctorReportKind,
		SchemaVersion: doctorReportSchemaVersion,
		OK:            report.failures() == 0,
		Checks:        make([]doctorCheckPayload, 0, len(report.checks)),
		Problems:      append([]preflight.Problem{}, report.problems...),
	}
	for _, check := range report.checks {
		document.Checks = append(document.Checks, doctorCheckPayload{Level: check.level, Label: check.label, Detail: check.detail})
	}
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(document); err != nil {
		return fmt.Errorf("encode doctor report: %w", err)
	}
	return nil
}

func auditDoctor(envExamplePath string, loadConfig doctorConfigLoader, inspectAssembly doctorAssemblyInspector) doctorReport {
	report := doctorReport{}

	keys, err := readEnvKeys(envExamplePath)
	if err != nil {
		report.add(checkFailure, ".env.example schema", err.Error())
	} else {
		report.add(checkOK, fmt.Sprintf(".env.example schema (%d keys)", len(keys)), "")
	}

	cfg, err := loadConfig()
	if err != nil {
		report.add(checkFailure, "config.Load()", err.Error())
		return report
	}
	report.add(checkOK, "config.Load() succeeds", "")
	report.addConfigChecks(cfg)
	if inspectAssembly != nil {
		report.addAssemblyProblems(inspectAssembly(cfg))
	}
	return report
}

func (r *doctorReport) addAssemblyProblems(problems []preflight.Problem) {
	if len(problems) == 0 {
		r.add(checkOK, "assembly validation (routes, middleware, error codes, permissions, starter assets)", "")
		return
	}
	r.problems = append(r.problems, problems...)
	for _, problem := range problems {
		r.add(checkFailure, fmt.Sprintf("[%s] %s: %s", problem.Code, problem.Owner, problem.Message), "fix: "+problem.Hint)
	}
}

func (r *doctorReport) addConfigChecks(cfg *config.Config) {
	if cfg.IsProduction() {
		r.add(checkOK, fmt.Sprintf("APP_ENV=%s (production defaults active)", cfg.App.Env), "")
	} else {
		r.add(checkOK, fmt.Sprintf("APP_ENV=%s (development defaults active)", cfg.App.Env), "")
	}

	r.add(
		checkOK,
		"opaque authentication sessions enabled",
		fmt.Sprintf(
			"absolute=%s idle=%s touch=%s retention=%s",
			cfg.Authentication.SessionTTL,
			cfg.Authentication.SessionIdleTimeout,
			cfg.Authentication.SessionTouchInterval,
			cfg.Authentication.SessionRetention,
		),
	)

	if hasWildcardOrigin(cfg.CORS.AllowOrigins) && cfg.CORS.AllowCredentials {
		r.add(checkFailure, "CORS '*' + credentials combination", "browsers reject this; set explicit origins")
	} else {
		r.add(checkOK, "CORS origins look sane", "")
	}

	if !cfg.AI.Enabled {
		r.add(checkOK, "AI capability is disabled", "")
		return
	}

	model := strings.TrimSpace(cfg.AI.DefaultModel)
	if model == "" {
		r.add(checkWarning, "AI enabled but AI_DEFAULT_MODEL is empty", "set a model id supported by the selected provider")
	} else {
		r.add(checkOK, fmt.Sprintf("AI_DEFAULT_MODEL=%s", model), "")
	}

	for _, fallback := range cfg.AI.Fallbacks {
		r.add(checkOK, fmt.Sprintf("AI fallback %s/%s", fallback.Provider, fallback.Model), "")
	}

	provider := strings.ToLower(strings.TrimSpace(cfg.AI.DefaultProvider))
	switch provider {
	case "":
		r.add(checkWarning, "AI enabled but AI_DEFAULT_PROVIDER is empty", "select a registered provider")
	case ai.ProviderOpenAI:
		if strings.TrimSpace(cfg.AI.OpenAI.APIKey) == "" {
			r.add(checkWarning, "AI enabled but OPENAI_API_KEY is empty", "ai:chat will fail for the built-in OpenAI provider")
		} else {
			r.add(checkOK, "OPENAI_API_KEY is set", "")
		}
	case ai.ProviderAnthropic:
		if strings.TrimSpace(cfg.AI.Anthropic.APIKey) == "" {
			r.add(checkWarning, "AI enabled but ANTHROPIC_API_KEY is empty", "ai:chat will fail for the built-in Anthropic provider")
		} else {
			r.add(checkOK, "ANTHROPIC_API_KEY is set", "")
		}
	default:
		r.add(
			checkWarning,
			fmt.Sprintf("AI_DEFAULT_PROVIDER=%s requires a downstream adapter", provider),
			"implement the provider contract and register it in ai.NewManager",
		)
	}
}

func (r *doctorReport) add(level doctorCheckLevel, label, detail string) {
	r.checks = append(r.checks, doctorCheck{level: level, label: label, detail: detail})
}

func (r doctorReport) counts() (pass, warn, fail int) {
	for _, check := range r.checks {
		switch check.level {
		case checkOK:
			pass++
		case checkWarning:
			warn++
		case checkFailure:
			fail++
		}
	}
	return pass, warn, fail
}

func (r doctorReport) failures() int {
	_, _, fail := r.counts()
	return fail
}

func (r doctorReport) has(level doctorCheckLevel, text string) bool {
	for _, check := range r.checks {
		if check.level == level && strings.Contains(check.label+" "+check.detail, text) {
			return true
		}
	}
	return false
}

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// readEnvKeys validates and returns the names declared by an environment
// example. The file is a schema of available keys, not a list of values every
// deployment must set.
func readEnvKeys(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	keys := make([]string, 0)
	seen := make(map[string]int)
	scanner := bufio.NewScanner(f)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return nil, fmt.Errorf("%s: line %d: expected KEY=VALUE", path, lineNumber)
		}
		key := strings.TrimSpace(line[:eq])
		if !envKeyPattern.MatchString(key) {
			return nil, fmt.Errorf("%s: line %d: invalid environment key %q", path, lineNumber, key)
		}
		if firstLine, duplicate := seen[key]; duplicate {
			return nil, fmt.Errorf("%s: line %d: duplicate key %s (first declared at line %d)", path, lineNumber, key, firstLine)
		}
		seen[key] = lineNumber
		keys = append(keys, key)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return keys, nil
}

func hasWildcardOrigin(origins []string) bool {
	for _, origin := range origins {
		if strings.TrimSpace(origin) == "*" {
			return true
		}
	}
	return false
}
