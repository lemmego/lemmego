package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lemmego.org/codegen"
)

// A project with a queue gets an example job and the jobs_gen.go that
// registers it — generated, so `lemmego generate --check` and the freshness
// test own it — and one without a queue gets neither. Every project gets
// internal/events and internal/listeners, and the bundle registers the
// listeners.
func TestGeneratedProjectsHaveJobsAndEvents(t *testing.T) {
	base := ProjectConfig{
		Name: "jobs", ModuleName: "example.com/contracts/jobs",
		Preset: PresetRESTAPI, ORM: OrmLemmego, SQLDriver: SQLSQLite, EnableAuth: true, QueueDriver: QueueNone,
	}
	withQueue := base
	withQueue.QueueDriver = QueueSQL
	root := scaffoldContractProject(t, withQueue)

	gen := readGenerated(t, root, "internal/jobs/jobs_gen.go")
	if !strings.HasPrefix(gen, codegen.Header("jobs")) || !strings.Contains(gen, "queue.Register[*Hello]()") {
		t.Fatalf("internal/jobs/jobs_gen.go:\n%s", gen)
	}
	if !strings.Contains(readGenerated(t, root, "internal/jobs/hello.go"), "func (j *Hello) Handle(ctx context.Context) error") {
		t.Fatal("the example job has no Handle")
	}
	if !strings.Contains(readGenerated(t, root, "internal/schedule/schedule.go"), `s.Job(&jobs.Hello{Name: "the scheduler"}).Daily()`) {
		t.Fatal("the schedule does not run the example job")
	}
	if !strings.Contains(readGenerated(t, root, "bootstrap/providers.go"), "Tasks: schedule.Register,") {
		t.Fatal("the queue provider does not read internal/schedule")
	}
	if !strings.Contains(readGenerated(t, root, "bootstrap/app.go"), "Listeners:       listeners.Register,") {
		t.Fatal("the bundle does not register the listeners")
	}
	readGenerated(t, root, "internal/events/events.go")
	if !strings.Contains(readGenerated(t, root, "internal/routes/api.go"), "event.Dispatch(c, events.UserRegistered{") {
		t.Fatal("registration does not dispatch UserRegistered")
	}

	noQueue := scaffoldContractProject(t, base)
	for _, dir := range []string{"internal/jobs", "internal/schedule"} {
		if _, err := os.Stat(filepath.Join(noQueue, dir)); !os.IsNotExist(err) {
			t.Fatalf("a project without a queue has %s (%v)", dir, err)
		}
	}
	readGenerated(t, noQueue, "internal/listeners/listeners.go")
}
