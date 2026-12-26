package workflowtest

import (
	"encoding/json"
	"reflect"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
)

// Dispatch pairs a recorded job with its decoded payload.
type Dispatch[J workflow.Job] struct {
	// Job is the payload decoded into the job type. Fields excluded from JSON are zero.
	Job J
	// Record is what the fake recorded about the push.
	Record PushedJob
}

// Pushed returns the recorded jobs of type J in push order, whatever their status, keeping only
// those every match function accepts. J is the type the code under test dispatches, for example
// *SendWelcomeEmail.
func Pushed[J workflow.Job](q *Queue, match ...func(J) bool) []Dispatch[J] {
	q.tb.Helper()
	name := jobTypeName[J]()
	var dispatches []Dispatch[J]
	for _, record := range q.Jobs() {
		if record.Type != name {
			continue
		}
		job, err := decodeJob[J](record.Data)
		if err != nil {
			q.tb.Errorf("workflowtest: decode recorded %s job %s: %v", name, record.ID, err)
			continue
		}
		if accepts(job, match) {
			dispatches = append(dispatches, Dispatch[J]{Job: job, Record: record})
		}
	}
	return dispatches
}

// AssertPushed fails the test unless at least one job of type J accepted by every match function
// was pushed. It returns the matching jobs so the test can look closer.
func AssertPushed[J workflow.Job](q *Queue, match ...func(J) bool) []Dispatch[J] {
	q.tb.Helper()
	dispatches := Pushed(q, match...)
	if len(dispatches) == 0 {
		q.tb.Errorf("workflowtest: expected a pushed %s job%s; recorded: %s", jobTypeName[J](), matchSuffix(len(match)), q.describe())
	}
	return dispatches
}

// AssertNotPushed fails the test if a job of type J accepted by every match function was pushed.
func AssertNotPushed[J workflow.Job](q *Queue, match ...func(J) bool) {
	q.tb.Helper()
	if dispatches := Pushed(q, match...); len(dispatches) > 0 {
		q.tb.Errorf("workflowtest: expected no pushed %s job%s, found %d", jobTypeName[J](), matchSuffix(len(match)), len(dispatches))
	}
}

// AssertPushedTimes fails the test unless exactly times tasks of type J accepted by every match
// function were recorded. A debounced burst and a repeated idempotent dispatch count as one task;
// their Record.Dispatches says how many pushes they absorbed.
func AssertPushedTimes[J workflow.Job](q *Queue, times int, match ...func(J) bool) []Dispatch[J] {
	q.tb.Helper()
	dispatches := Pushed(q, match...)
	if len(dispatches) != times {
		q.tb.Errorf("workflowtest: expected %d pushed %s job(s)%s, found %d; recorded: %s", times, jobTypeName[J](), matchSuffix(len(match)), len(dispatches), q.describe())
	}
	return dispatches
}

// AssertNothingPushed fails the test if any job was recorded.
func (q *Queue) AssertNothingPushed() {
	q.tb.Helper()
	if jobs := q.Jobs(); len(jobs) > 0 {
		q.tb.Errorf("workflowtest: expected no pushed jobs; recorded: %s", q.describe())
	}
}

// AssertCount fails the test unless exactly count tasks were recorded across all queues.
func (q *Queue) AssertCount(count int) {
	q.tb.Helper()
	if jobs := q.Jobs(); len(jobs) != count {
		q.tb.Errorf("workflowtest: expected %d pushed job(s), found %d; recorded: %s", count, len(jobs), q.describe())
	}
}

func (q *Queue) describe() string {
	jobs := q.Jobs()
	if len(jobs) == 0 {
		return "nothing"
	}
	type line struct {
		Type   string          `json:"type"`
		Queue  string          `json:"queue"`
		Status Status          `json:"status"`
		Data   json.RawMessage `json:"data"`
	}
	lines := make([]line, 0, len(jobs))
	for _, job := range jobs {
		lines = append(lines, line{Type: job.Type, Queue: job.Queue, Status: job.Status, Data: job.Data})
	}
	encoded, err := json.Marshal(lines)
	if err != nil {
		return "unprintable jobs"
	}
	return string(encoded)
}

func matchSuffix(matchers int) string {
	if matchers == 0 {
		return ""
	}
	return " matching the given conditions"
}

func accepts[J any](job J, match []func(J) bool) bool {
	for _, accept := range match {
		if accept != nil && !accept(job) {
			return false
		}
	}
	return true
}

// jobTypeName mirrors how the queue manager names a job: the type name without its package.
func jobTypeName[J workflow.Job]() string {
	t := reflect.TypeFor[J]()
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.Name()
}

func decodeJob[J workflow.Job](data json.RawMessage) (J, error) {
	t := reflect.TypeFor[J]()
	if t.Kind() == reflect.Pointer {
		value := reflect.New(t.Elem())
		if err := json.Unmarshal(data, value.Interface()); err != nil {
			var zero J
			return zero, err
		}
		return value.Interface().(J), nil //nolint:errcheck,forcetypeassert // value has type J by construction
	}
	value := reflect.New(t)
	if err := json.Unmarshal(data, value.Interface()); err != nil {
		var zero J
		return zero, err
	}
	return value.Elem().Interface().(J), nil //nolint:errcheck,forcetypeassert // value has type J by construction
}
