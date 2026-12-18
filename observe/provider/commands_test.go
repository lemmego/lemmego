package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"lemmego.org/observe"
	"lemmego.org/observe/store/memory"
)

var errStoreDown = errors.New("store unavailable")

// failingStore fails the named reads and otherwise behaves as the memory store.
type failingStore struct {
	*memory.Store
	failEntries, failPrune bool
	// entriesCalls counts reads, so a test can let the first succeed.
	entriesCalls, failEntriesAfter int
}

func (s *failingStore) Entries(ctx context.Context, q observe.Query) ([]observe.Entry, error) {
	s.entriesCalls++
	if s.failEntries && s.entriesCalls > s.failEntriesAfter {
		return nil, errStoreDown
	}
	return s.Store.Entries(ctx, q)
}

func (s *failingStore) Prune(ctx context.Context, before time.Time) (int64, error) {
	if s.failPrune {
		return 0, errStoreDown
	}
	return s.Store.Prune(ctx, before)
}

func providerWithStore(t *testing.T, store observe.Store) *Provider {
	t.Helper()
	recorder := observe.New(store)
	t.Cleanup(func() { _ = recorder.Close(context.Background()) })
	return &Provider{recorder: recorder}
}

func runCommand(t *testing.T, cmd *cobra.Command, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

func recordEntries(t *testing.T, store observe.Store, entries ...observe.Entry) {
	t.Helper()
	if err := store.Record(context.Background(), entries); err != nil {
		t.Fatal(err)
	}
}

func TestObserveCommandsRefuseWhenRecordingIsOff(t *testing.T) {
	p := &Provider{}
	if got := len(p.AddCommands()); got != 2 {
		t.Fatalf("AddCommands() returned %d commands, want prune and last", got)
	}
	for _, cmd := range []*cobra.Command{p.pruneCommand(nil), p.lastCommand(nil)} {
		if _, err := runCommand(t, cmd); !errors.Is(err, errRecordingOff) {
			t.Errorf("%s with recording off = %v, want errRecordingOff", cmd.Use, err)
		}
	}
}

func TestObservePruneRemovesEntriesOlderThanTheWindow(t *testing.T) {
	store := memory.New()
	p := providerWithStore(t, store)
	now := time.Now()
	recordEntries(t, store,
		observe.Entry{ID: "old", Kind: observe.KindQuery, At: now.Add(-48 * time.Hour)},
		observe.Entry{ID: "new", Kind: observe.KindQuery, At: now},
	)

	out, err := runCommand(t, p.pruneCommand(nil), "--older-than", "24h")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "removed 1 entries") {
		t.Fatalf("prune output = %q, want one removal reported", out)
	}
	if store.Len() != 1 {
		t.Fatalf("%d entries remain, want only the recent one", store.Len())
	}

	// Without the flag the configured retention applies, which keeps both.
	p.cfg = &Config{Retention: time.Hour}
	if out, err = runCommand(t, p.pruneCommand(nil)); err != nil || !strings.Contains(out, "removed 0 entries") {
		t.Fatalf("prune with the default window = %q, %v", out, err)
	}
}

func TestObservePruneReportsBadInputAndStoreFailures(t *testing.T) {
	p := providerWithStore(t, memory.New())
	if _, err := runCommand(t, p.pruneCommand(nil), "--older-than", "a week"); err == nil || !strings.Contains(err.Error(), "--older-than") {
		t.Fatalf("prune with an unparseable duration = %v", err)
	}

	p = providerWithStore(t, &failingStore{Store: memory.New(), failPrune: true})
	if _, err := runCommand(t, p.pruneCommand(nil)); !errors.Is(err, errStoreDown) {
		t.Fatalf("prune with a failing store = %v", err)
	}
}

func TestObserveLastExplainsAnEmptyStore(t *testing.T) {
	p := providerWithStore(t, memory.New())
	out, err := runCommand(t, p.lastCommand(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "nothing recorded yet") || !strings.Contains(out, "No watchers are installed") {
		t.Fatalf("last with no traffic and no watchers = %q", out)
	}

	p.Recorder().Watching(WatcherHTTP)
	if out, err = runCommand(t, p.lastCommand(nil)); err != nil || !strings.Contains(out, "Watching: "+WatcherHTTP) {
		t.Fatalf("last with a watcher but no traffic = %q, %v", out, err)
	}
}

func TestObserveLastPrintsTheRequestOldestFirstWithRepetitions(t *testing.T) {
	store := memory.New()
	p := providerWithStore(t, store)
	start := time.Now().Add(-time.Minute)

	entries := []observe.Entry{{ID: "req", Kind: observe.KindRequest, RequestID: "r1", At: start, Summary: "GET /posts"}}
	for i := range observe.DefaultNPlusOneThreshold {
		entries = append(entries, observe.Entry{
			ID: fmt.Sprintf("q%d", i), Kind: observe.KindQuery, RequestID: "r1",
			At: start.Add(time.Duration(i+1) * time.Millisecond), Summary: fmt.Sprintf("SELECT * FROM comments WHERE post_id = %d", i),
		})
	}
	entries = append(entries, observe.Entry{ID: "boom", Kind: observe.KindLog, RequestID: "r1", At: start.Add(time.Second), Summary: "it broke", Err: "boom"})
	recordEntries(t, store, entries...)

	out, err := runCommand(t, p.lastCommand(nil))
	if err != nil {
		t.Fatal(err)
	}
	if first, last := strings.Index(out, "GET /posts"), strings.Index(out, "it broke"); first < 0 || last < first {
		t.Fatalf("last did not print the request oldest first:\n%s", out)
	}
	if !strings.Contains(out, "! log") {
		t.Errorf("the failed entry is not marked:\n%s", out)
	}
	if !strings.Contains(out, fmt.Sprintf("N+1: %d executions", observe.DefaultNPlusOneThreshold)) {
		t.Errorf("the repeated query is not reported:\n%s", out)
	}

	if out, err = runCommand(t, p.lastCommand(nil), "--request", "r1"); err != nil || !strings.Contains(out, "GET /posts") {
		t.Fatalf("last --request = %q, %v", out, err)
	}
}

func TestObserveLastReportsStoreFailures(t *testing.T) {
	store := &failingStore{Store: memory.New(), failEntries: true}
	p := providerWithStore(t, store)
	if _, err := runCommand(t, p.lastCommand(nil)); !errors.Is(err, errStoreDown) {
		t.Fatalf("last when the latest request cannot be read = %v", err)
	}

	store = &failingStore{Store: memory.New(), failEntries: true, failEntriesAfter: 1}
	recordEntries(t, store, observe.Entry{ID: "req", Kind: observe.KindRequest, RequestID: "r1", At: time.Now()})
	p = providerWithStore(t, store)
	if _, err := runCommand(t, p.lastCommand(nil)); !errors.Is(err, errStoreDown) {
		t.Fatalf("last when the request's entries cannot be read = %v", err)
	}
}
