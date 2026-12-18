package provider_test

import (
	"context"
	"testing"

	"lemmego.org/app"
	"lemmego.org/observe"
	"lemmego.org/observe/provider"
)

// What a watcher records under a context goes to the recorder of the
// application the context belongs to, so two applications in one process —
// two tests in parallel — never record into each other's store, and one
// sharing its process does not replace the default recorder.
func TestRecordingUsesTheRecorderOfTheContextsApplication(t *testing.T) {
	previous := observe.Default()
	observe.SetDefault(nil)
	t.Cleanup(func() { observe.SetDefault(previous) })

	boot := func() (app.AppEngine, *provider.Provider) {
		p := &provider.Provider{}
		a := app.Configure(app.WithSharedProcess(), app.WithEnv(map[string]string{
			"OBSERVE_ENABLED": "true", "OBSERVE_SAMPLE": "1", "OBSERVE_EXPORT_URL": "", observe.EnvProfile: "",
		}))
		a.WithProviders([]app.Provider{p})
		if err := a.Boot(); err != nil {
			t.Fatal(err)
		}
		return a, p
	}
	one, pOne := boot()
	two, pTwo := boot()
	if observe.Default() != pOne.Recorder() {
		t.Error("the first application sharing the process did not fill the empty default slot")
	}

	observe.RecordQuery(app.ContextWithApp(context.Background(), one), "custom", "SELECT 'one'", nil, 0, nil)
	observe.RecordQuery(app.ContextWithApp(context.Background(), two), "custom", "SELECT 'two'", nil, 0, nil)

	for p, want := range map[*provider.Provider]string{pOne: "SELECT 'one'", pTwo: "SELECT 'two'"} {
		recorder := p.Recorder()
		if err := p.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
		entries, err := recorder.Store().Entries(context.Background(), observe.Query{})
		if err != nil {
			t.Fatal(err)
		}
		var summaries []string
		for _, e := range entries {
			if e.Kind == observe.KindQuery {
				summaries = append(summaries, e.Summary)
			}
		}
		if len(summaries) != 1 || summaries[0] != want {
			t.Errorf("an application's store holds %q, want only %q", summaries, want)
		}
	}
	if observe.Default() != nil {
		t.Error("the default recorder outlived the application that installed it")
	}
}
