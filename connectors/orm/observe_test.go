package ormconnector_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"lemmego.org/app"
	ormconnector "lemmego.org/connectors/orm"
	"lemmego.org/observe"
	"lemmego.org/observe/store/memory"
)

func observedStatements(t *testing.T, provider *ormconnector.Provider, env map[string]string) []observe.Entry {
	t.Helper()
	store := memory.New()
	recorder := observe.New(store)
	observe.SetDefault(recorder)
	t.Cleanup(func() { observe.SetDefault(nil) })

	engine := app.Configure(app.WithProviders([]app.Provider{provider}), app.WithEnv(env))
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	if err := engine.Boot(); err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	ctx := observe.WithRequestID(context.Background(), "req-observe-true")
	if _, err := provider.SQLDB().ExecContext(ctx, "CREATE TABLE notes (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if err := recorder.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Entries(ctx, observe.Query{RequestID: "req-observe-true"})
	if err != nil {
		t.Fatal(err)
	}
	var statements []observe.Entry
	for _, e := range entries {
		if strings.Contains(e.Summary+string(e.Data), "CREATE TABLE notes") {
			statements = append(statements, e)
		}
	}
	return statements
}

var sqliteEnv = map[string]string{"DB_DRIVER": "sqlite", "DB_DATABASE": ":memory:", "DB_MAX_OPEN_CONNS": "1"}

// Observe: true opens the pool through observe.Wrap, so a statement on the
// connection is recorded with no driver of the application's own.
func TestObserveRecordsStatementsOnTheConnection(t *testing.T) {
	if got := observedStatements(t, &ormconnector.Provider{Observe: true}, sqliteEnv); len(got) != 1 {
		t.Fatalf("recorded %d entries for the statement, want 1", len(got))
	}
	if got := observedStatements(t, &ormconnector.Provider{}, sqliteEnv); len(got) != 0 {
		t.Fatalf("recorded %d entries without Observe, want 0", len(got))
	}
}

// A Driver that is already observed is not wrapped a second time, which
// would record each statement twice.
func TestObserveDoesNotWrapAnObservedDriverTwice(t *testing.T) {
	probe, err := sql.Open("sqlite", "")
	if err != nil {
		t.Fatal(err)
	}
	sql.Register("sqlite-observed-by-the-app", observe.Wrap(probe.Driver()))
	_ = probe.Close()

	got := observedStatements(t, &ormconnector.Provider{Driver: "sqlite-observed-by-the-app", Observe: true}, sqliteEnv)
	if len(got) != 1 {
		t.Fatalf("recorded %d entries for the statement, want 1", len(got))
	}
}
