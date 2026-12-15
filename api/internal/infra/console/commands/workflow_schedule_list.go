package commands

import (
	"fmt"

	"github.com/fastagi/fastbuild/api/internal/bootstrap/schedules"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
)

// WorkflowScheduleListCommand lists the built-in schedules and whether configuration enables them.
type WorkflowScheduleListCommand struct {
	output *console.Output
}

func NewWorkflowScheduleListCommand() *WorkflowScheduleListCommand {
	return &WorkflowScheduleListCommand{output: console.NewOutput()}
}

func (c *WorkflowScheduleListCommand) Name() string { return "workflow:schedule:list" }
func (c *WorkflowScheduleListCommand) Description() string {
	return "List built-in workflow schedules"
}
func (c *WorkflowScheduleListCommand) Usage() string { return "workflow:schedule:list" }

func (c *WorkflowScheduleListCommand) Run(args []string) error {
	if len(args) != 0 {
		return fmt.Errorf("workflow:schedule:list accepts no arguments")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	// Enablement depends only on the configuration snapshot, so listing needs no database.
	definitions := schedules.Builtin(schedules.Dependencies{Config: cfg})
	c.output.Table(
		[]string{"NAME", "CADENCE", "CRON (UTC)", "OWNER", "ENABLED", "ENABLED BY"},
		scheduleListRows(definitions),
	)
	if !cfg.Scheduler.Enabled {
		c.output.Warning("SCHEDULER_ENABLED=false; `fastbuild work` does not run schedules until it is true")
	}
	return nil
}

func scheduleListRows(definitions []schedules.Definition) [][]string {
	rows := make([][]string, len(definitions))
	for index, definition := range definitions {
		enabled := "no"
		if definition.Enabled {
			enabled = "yes"
		}
		rows[index] = []string{
			definition.Name,
			definition.Cadence.Label,
			definition.Cadence.Expression,
			definition.Owner,
			enabled,
			definition.Gate,
		}
	}
	return rows
}
