package tasker_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"lemmego.org/tasker"
	onejobs "lemmego.org/tasker/internal/kindtest/one/jobs"
	twojobs "lemmego.org/tasker/internal/kindtest/two/jobs"
)

// recorder is a driver that keeps the rows it is handed.
type recorder struct {
	tasker.Driver
	rows []*tasker.JobRow
}

func (r *recorder) Enqueue(_ context.Context, row *tasker.JobRow) error {
	r.rows = append(r.rows, row)
	return nil
}

func (r *recorder) EnqueueBatch(_ context.Context, rows []*tasker.JobRow) error {
	r.rows = append(r.rows, rows...)
	return nil
}

type digestJob struct {
	UserID int `json:"user_id"`
}

var digestRuns int

func (j *digestJob) Handle(context.Context) error {
	digestRuns += j.UserID
	return nil
}

func init() { tasker.Register[*digestJob]() }

// A type registered with Register is dispatched with its import path and
// name, and a worker reads that kind back into the type.
func TestRegisterDispatchesTheFullKind(t *testing.T) {
	rec := &recorder{}
	m := tasker.NewManager(tasker.WithDriver(rec))
	row, err := m.Dispatch(context.Background(), &digestJob{UserID: 7})
	if err != nil {
		t.Fatal(err)
	}
	if want := "lemmego.org/tasker_test.digestJob"; row.Kind != want {
		t.Fatalf("Kind = %q, want %q", row.Kind, want)
	}
	digestRuns = 0
	if err := m.Execute(context.Background(), row); err != nil {
		t.Fatal(err)
	}
	if digestRuns != 7 {
		t.Fatalf("the job ran with %d, want 7", digestRuns)
	}
	if kind, ok := tasker.KindOf(&digestJob{}); !ok || kind != row.Kind {
		t.Fatalf("KindOf = %q, %v", kind, ok)
	}
}

// A row queued by v0.7 carries fmt.Sprintf("%T", job). A v0.8 worker reads it
// as the registered type.
func TestALegacyKindRunsAsTheRegisteredType(t *testing.T) {
	m := tasker.NewManager(tasker.WithDriver(&recorder{}))
	legacy := fmt.Sprintf("%T", &digestJob{})
	if legacy != "*tasker_test.digestJob" {
		t.Fatalf("the v0.7 kind is %q", legacy)
	}
	digestRuns = 0
	row := &tasker.JobRow{Kind: legacy, Payload: []byte(`{"user_id":5}`)}
	if err := m.Execute(context.Background(), row); err != nil {
		t.Fatalf("a v0.7 row did not run: %v", err)
	}
	if digestRuns != 5 {
		t.Fatalf("the job ran with %d, want 5", digestRuns)
	}
	if _, ok := tasker.GetRegisteredJob(legacy); !ok {
		t.Fatal("GetRegisteredJob does not answer to the v0.7 kind")
	}
	for _, kind := range tasker.ListRegisteredJobs() {
		if kind == legacy {
			t.Fatal("ListRegisteredJobs lists a v0.7 alias")
		}
	}
}

// A manager told to write legacy kinds writes the v0.7 one, so a v0.7 worker
// can run it during a rolling deploy.
func TestLegacyKindsWritesTheV07Kind(t *testing.T) {
	rec := &recorder{}
	m := tasker.NewManager(tasker.WithDriver(rec), tasker.WithLegacyKinds(true))
	row, err := m.Dispatch(context.Background(), &digestJob{UserID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if row.Kind != "*tasker_test.digestJob" {
		t.Fatalf("Kind = %q, want the v0.7 kind", row.Kind)
	}
}

type neverRegistered struct{}

func (*neverRegistered) Handle(context.Context) error { return nil }

// Dispatching a type nobody registered is refused at the dispatch, naming
// the fix, instead of failing on a worker later.
func TestDispatchingAnUnregisteredTypeIsAnError(t *testing.T) {
	rec := &recorder{}
	m := tasker.NewManager(tasker.WithDriver(rec))
	_, err := m.Dispatch(context.Background(), &neverRegistered{})
	if !errors.Is(err, tasker.ErrUnregisteredJob) {
		t.Fatalf("err = %v, want ErrUnregisteredJob", err)
	}
	if !strings.Contains(err.Error(), "queue.Register[*tasker_test.neverRegistered]()") {
		t.Fatalf("the error does not name the fix: %v", err)
	}
	if len(rec.rows) != 0 {
		t.Fatal("the unregistered job was enqueued")
	}
}

// A worker handed a kind nothing answers to says so, naming the kind.
func TestAnUnknownKindIsAClearError(t *testing.T) {
	m := tasker.NewManager(tasker.WithDriver(&recorder{}))
	err := m.Execute(context.Background(), &tasker.JobRow{Kind: "example.com/app/internal/jobs.Gone", Payload: []byte(`{}`)})
	if !errors.Is(err, tasker.ErrUnregisteredJob) || !strings.Contains(err.Error(), `"example.com/app/internal/jobs.Gone"`) {
		t.Fatalf("err = %v", err)
	}
}

// Two packages named jobs each declare Ping. v0.7 wrote both as "*jobs.Ping";
// registered by type they no longer collide, and a v0.7 row of that kind —
// which could be either — resolves to neither, with an error that says why.
func TestSameNamedTypesInTwoPackagesDoNotCollide(t *testing.T) {
	one := tasker.Register[*onejobs.Ping]()
	two := tasker.Register[*twojobs.Ping]()
	if one == two {
		t.Fatalf("both registered as %q", one)
	}
	rec := &recorder{}
	m := tasker.NewManager(tasker.WithDriver(rec))
	r1, err := m.Dispatch(context.Background(), &onejobs.Ping{N: 1})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := m.Dispatch(context.Background(), &twojobs.Ping{N: 10})
	if err != nil {
		t.Fatal(err)
	}
	onejobs.Runs, twojobs.Runs = 0, 0
	for _, row := range []*tasker.JobRow{r1, r2} {
		if err := m.Execute(context.Background(), row); err != nil {
			t.Fatal(err)
		}
	}
	if onejobs.Runs != 1 || twojobs.Runs != 10 {
		t.Fatalf("runs = %d and %d, want 1 and 10", onejobs.Runs, twojobs.Runs)
	}

	err = m.Execute(context.Background(), &tasker.JobRow{Kind: "*jobs.Ping", Payload: []byte(`{"n":1}`)})
	if !errors.Is(err, tasker.ErrUnregisteredJob) || !strings.Contains(err.Error(), "cannot be told apart") {
		t.Fatalf("an ambiguous v0.7 kind: err = %v", err)
	}
	// Nor does a manager writing legacy kinds write the ambiguous one.
	legacy := tasker.NewManager(tasker.WithDriver(rec), tasker.WithLegacyKinds(true))
	row, err := legacy.Dispatch(context.Background(), &twojobs.Ping{N: 1})
	if err != nil {
		t.Fatal(err)
	}
	if row.Kind != two {
		t.Fatalf("Kind = %q, want %q", row.Kind, two)
	}
}

type renamedJob struct{}

func (*renamedJob) Handle(context.Context) error { return nil }

type selfNamedJob struct{}

func (*selfNamedJob) Handle(context.Context) error { return nil }
func (*selfNamedJob) JobKind() string              { return "self-named" }

type factoryJob struct {
	Dep string `json:"-"`
	Got string `json:"got"`
}

var factoryJobSaw string

func (j *factoryJob) Handle(context.Context) error {
	factoryJobSaw = j.Dep + ":" + j.Got
	return nil
}

func TestRegisterOptions(t *testing.T) {
	if kind := tasker.Register[*renamedJob](tasker.Kind("renamed")); kind != "renamed" {
		t.Fatalf("Kind option: %q", kind)
	}
	if kind := tasker.Register[*selfNamedJob](); kind != "self-named" {
		t.Fatalf("JobKind method: %q", kind)
	}
	tasker.Register[*factoryJob](tasker.WithFactory(func() *factoryJob { return &factoryJob{Dep: "dep"} }))
	m := tasker.NewManager(tasker.WithDriver(&recorder{}))
	row, err := m.Dispatch(context.Background(), &factoryJob{Got: "payload"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Execute(context.Background(), row); err != nil {
		t.Fatal(err)
	}
	if factoryJobSaw != "dep:payload" {
		t.Fatalf("the job saw %q", factoryJobSaw)
	}
	// Registering again is harmless.
	if kind := tasker.Register[*renamedJob](tasker.Kind("renamed")); kind != "renamed" {
		t.Fatalf("again: %q", kind)
	}
}

type clashA struct{}

func (*clashA) Handle(context.Context) error { return nil }

type clashB struct{}

func (*clashB) Handle(context.Context) error { return nil }

// Two types claiming one kind is a mistake at init, and it panics there.
func TestTwoTypesCannotShareAKind(t *testing.T) {
	tasker.Register[*clashA](tasker.Kind("clash"))
	defer func() {
		if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), `kind "clash" is registered for both`) {
			t.Fatalf("recovered %v", r)
		}
	}()
	tasker.Register[*clashB](tasker.Kind("clash"))
}

type v07Job struct {
	App string `json:"-"`
	N   int    `json:"n"`
}

var v07JobSaw string

func (j *v07Job) Handle(context.Context) error {
	v07JobSaw = fmt.Sprintf("%s:%d", j.App, j.N)
	return nil
}

// v0.7's registration — RegisterJob under the %T name, with a factory that
// injects a dependency — keeps working unchanged: the type is dispatched with
// that name, which a v0.7 worker understands too, and the factory builds it.
func TestRegisterJobKeepsTheV07Kind(t *testing.T) {
	tasker.RegisterJob(fmt.Sprintf("%T", (*v07Job)(nil)), func() tasker.Job { return &v07Job{App: "app"} })
	m := tasker.NewManager(tasker.WithDriver(&recorder{}))
	row, err := m.Dispatch(context.Background(), &v07Job{N: 3})
	if err != nil {
		t.Fatal(err)
	}
	if row.Kind != "*tasker_test.v07Job" {
		t.Fatalf("Kind = %q, want the name it was registered under", row.Kind)
	}
	if err := m.Execute(context.Background(), row); err != nil {
		t.Fatal(err)
	}
	if v07JobSaw != "app:3" {
		t.Fatalf("the job saw %q", v07JobSaw)
	}
	if !tasker.Registered[*v07Job]() {
		t.Fatal("Registered does not see a RegisterJob type")
	}
}

type valueJob struct {
	N int `json:"n"`
}

func (valueJob) Handle(context.Context) error { return nil }

// A job dispatched as a value is written as its pointer type is.
func TestAValueJobDispatchesAsItsPointer(t *testing.T) {
	kind := tasker.Register[*valueJob]()
	m := tasker.NewManager(tasker.WithDriver(&recorder{}))
	row, err := m.Dispatch(context.Background(), valueJob{N: 1})
	if err != nil {
		t.Fatal(err)
	}
	if row.Kind != kind {
		t.Fatalf("Kind = %q, want %q", row.Kind, kind)
	}
	if err := m.Execute(context.Background(), row); err != nil {
		t.Fatal(err)
	}
}

// Dispatch allocates no more than it did before the registry: the kind is
// read from a table, not formatted.
func TestDispatchKindAllocatesNothing(t *testing.T) {
	job := &digestJob{UserID: 1}
	allocs := testing.AllocsPerRun(100, func() {
		if _, ok := tasker.KindOf(job); !ok {
			t.Fatal("not registered")
		}
	})
	if allocs != 0 {
		t.Fatalf("KindOf allocated %v times", allocs)
	}
}
