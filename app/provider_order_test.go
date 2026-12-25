package app

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"lemmego.org/config"
)

// orderConn and orderStore stand in for db.Connection and a module's store.
type orderConn interface{ Ping() }
type orderStore struct{}

type conn struct{}

func (conn) Ping() {}

// node is a provider that records when it started, registers what it
// declares it provides, and checks what it needs is there.
type node struct {
	name     string
	log      *[]string
	needs    []Key
	provides []Key
	// register is what Provide registers, declared or not.
	register []func(*ProviderContext) error
	provided bool
}

func (n *node) Provide(a *ProviderContext) error {
	n.provided = true
	*n.log = append(*n.log, n.name)
	for _, r := range n.register {
		if err := r(a); err != nil {
			return err
		}
	}
	return nil
}

// declaring adds Needs and Provides to a node.
type declaring struct{ *node }

func (d declaring) Needs() []Key    { return d.needs }
func (d declaring) Provides() []Key { return d.provides }

func registersConn(a *ProviderContext) error  { return a.Register[orderConn](conn{}) }
func registersStore(a *ProviderContext) error { return a.Register(&orderStore{}) }

func bootOrder(t *testing.T, providers ...Provider) ([]string, AppEngine, error) {
	t.Helper()
	engine := Configure(WithEnv(map[string]string{"APP_ENV": "testing"}), WithProviders(providers))
	err := engine.Boot()
	var log []string
	for _, p := range providers {
		if d, ok := p.(declaring); ok {
			log = *d.log
			break
		}
		if n, ok := p.(*node); ok {
			log = *n.log
			break
		}
	}
	return log, engine, err
}

// A provider listed before the one it needs starts after it, and the rest
// keep the order they were listed in.
func TestAProviderStartsAfterWhatItNeedsWhereverItIsListed(t *testing.T) {
	var log []string
	queue := declaring{&node{name: "queue", log: &log, needs: []Key{KeyOf[orderConn]()}}}
	logger := &node{name: "logger", log: &log}
	connector := declaring{&node{name: "connector", log: &log, provides: []Key{KeyOf[orderConn]()}, register: []func(*ProviderContext) error{registersConn}}}
	session := &node{name: "session", log: &log}

	got, _, err := bootOrder(t, queue, logger, connector, session)
	if err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if want := "connector queue logger session"; strings.Join(got, " ") != want {
		t.Fatalf("started %v, want %s", got, want)
	}
}

// Providers that declare nothing keep their order relative to each other:
// the connector the session store needs is pulled up to start before it,
// rather than the session store pushed down past inertia, which is listed
// below it and expects its middleware first.
func TestProvidersThatDeclareNothingKeepTheirRelativeOrder(t *testing.T) {
	var log []string
	connKey := KeyOf[orderConn]()
	got, _, err := bootOrder(t,
		&node{name: "logger", log: &log},
		declaring{&node{name: "session", log: &log, needs: []Key{connKey.Optional()}}},
		&node{name: "inertia", log: &log},
		&node{name: "mail", log: &log},
		declaring{&node{name: "connector", log: &log, provides: []Key{connKey}, register: []func(*ProviderContext) error{registersConn}}},
		&node{name: "mcp", log: &log},
	)
	if err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if want := "logger connector session inertia mail mcp"; strings.Join(got, " ") != want {
		t.Fatalf("started %v, want %s", got, want)
	}
}

// A supplier pulled forward brings what it needs with it, in the order
// they are listed.
func TestASupplierPulledForwardBringsItsOwnNeeds(t *testing.T) {
	var log []string
	connKey, storeKey := KeyOf[orderConn](), KeyOf[*orderStore]()
	got, _, err := bootOrder(t,
		declaring{&node{name: "notify", log: &log, needs: []Key{storeKey}}},
		&node{name: "plain", log: &log},
		declaring{&node{name: "pay", log: &log, needs: []Key{connKey}, provides: []Key{storeKey}, register: []func(*ProviderContext) error{registersStore}}},
		declaring{&node{name: "connector", log: &log, provides: []Key{connKey}, register: []func(*ProviderContext) error{registersConn}}},
	)
	if err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if want := "connector pay notify plain"; strings.Join(got, " ") != want {
		t.Fatalf("started %v, want %s", got, want)
	}
}

// A list that already satisfies every declared need starts in exactly the
// order listed — which is every application written before v0.8.0.
func TestAListAlreadyInOrderStartsUnchanged(t *testing.T) {
	var log []string
	connKey, storeKey := KeyOf[orderConn](), KeyOf[*orderStore]()
	providers := []Provider{
		&node{name: "logger", log: &log},
		declaring{&node{name: "connector", log: &log, provides: []Key{connKey}, register: []func(*ProviderContext) error{registersConn}}},
		&node{name: "plain", log: &log},
		declaring{&node{name: "session", log: &log, needs: []Key{connKey.Optional()}}},
		declaring{&node{name: "pay", log: &log, needs: []Key{connKey}, provides: []Key{storeKey}, register: []func(*ProviderContext) error{registersStore}}},
		&node{name: "mail", log: &log},
		declaring{&node{name: "notify", log: &log, needs: []Key{connKey, storeKey}}},
	}
	got, _, err := bootOrder(t, providers...)
	if err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if want := "logger connector plain session pay mail notify"; strings.Join(got, " ") != want {
		t.Fatalf("started %v, want %s", got, want)
	}
}

// Needs that form a cycle stop the boot before anything starts, and the
// error names every provider in the cycle and what each needs.
func TestACycleOfNeedsFailsTheBootNamingTheChain(t *testing.T) {
	var log []string
	a := declaring{&node{name: "a", log: &log, needs: []Key{KeyOf[*orderStore]()}, provides: []Key{KeyOf[orderConn]()}}}
	b := declaring{&node{name: "b", log: &log, needs: []Key{KeyOf[orderConn]()}, provides: []Key{KeyOf[*orderStore]()}}}
	_, _, err := bootOrder(t, &node{name: "first", log: &log}, a, b)
	if err == nil {
		t.Fatal("Boot() = nil, want a cycle")
	}
	var problems config.Problems
	if !errors.As(err, &problems) {
		t.Fatalf("Boot() = %T %v, want config.Problems so config:check reports it", err, err)
	}
	for _, want := range []string{
		"cycle",
		"provider 2 (app.declaring) needs *app.orderStore, which provider 3 (app.declaring) provides",
		"provider 3 (app.declaring) needs app.orderConn, which provider 2 (app.declaring) provides",
		"Optional",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q:\n%v", want, err)
		}
	}
	if len(log) != 0 {
		t.Errorf("providers started before the cycle was reported: %v", log)
	}
}

func init() {
	ProvidedBy[orderConn]("a test connector")
}

// A required need nothing provides stops the boot before the needing
// provider's Provide runs, saying what is missing and what would provide it.
func TestAMissingNeedFailsTheBootBeforeTheProviderStarts(t *testing.T) {
	var log []string
	queue := declaring{&node{name: "queue", log: &log, needs: []Key{KeyOf[orderConn]()}}}
	_, _, err := bootOrder(t, &node{name: "logger", log: &log}, queue)
	var missing *MissingNeedError
	if !errors.As(err, &missing) {
		t.Fatalf("Boot() = %v, want a *MissingNeedError", err)
	}
	if queue.provided {
		t.Error("the provider started without what it needs")
	}
	for _, want := range []string{"provider 2 (app.declaring) needs app.orderConn", "add a test connector to the providers", "Provides() []app.Key"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q:\n%v", want, err)
		}
	}
}

// An optional need nothing provides is no error.
func TestAnOptionalNeedNothingProvidesIsNoError(t *testing.T) {
	var log []string
	session := declaring{&node{name: "session", log: &log, needs: []Key{KeyOf[orderConn]().Optional()}}}
	if _, _, err := bootOrder(t, session); err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if !session.provided {
		t.Fatal("the provider did not start")
	}
}

// A provider that registers the service without declaring it, listed before
// the provider needing it, still satisfies the need: an application's own
// connector written before v0.8.0 keeps working.
func TestAnUndeclaredProviderListedFirstSatisfiesANeed(t *testing.T) {
	var log []string
	own := &node{name: "own-connector", log: &log, register: []func(*ProviderContext) error{registersConn}}
	queue := declaring{&node{name: "queue", log: &log, needs: []Key{KeyOf[orderConn]()}}}
	if _, _, err := bootOrder(t, own, queue); err != nil {
		t.Fatalf("Boot() = %v", err)
	}
}

// What a wrapper unwraps to declares for it, as LoadConfig does.
type orderWrapper struct{ inner Provider }

func (w *orderWrapper) Provide(a *ProviderContext) error { return w.inner.Provide(a) }
func (w *orderWrapper) Unwrap() Provider                 { return w.inner }

func TestAWrapperIsSortedByWhatItWraps(t *testing.T) {
	var log []string
	queue := &orderWrapper{inner: declaring{&node{name: "queue", log: &log, needs: []Key{KeyOf[orderConn]()}}}}
	connector := &orderWrapper{inner: declaring{&node{name: "connector", log: &log, provides: []Key{KeyOf[orderConn]()}, register: []func(*ProviderContext) error{registersConn}}}}
	if _, _, err := bootOrder(t, queue, connector); err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if want := "connector queue"; strings.Join(log, " ") != want {
		t.Fatalf("started %v, want %s", log, want)
	}
}

// The configure phase runs LoadConfig in the sorted order, so a provider
// reading another's configuration with ConfigOf sees it even when listed
// first.
type connConfig struct{ DSN string }

type configNode struct {
	declaring
	sawDSN *string
}

func (n configNode) LoadConfig(c *ConfigContext) {
	if len(n.provides) > 0 {
		ResolveConfig(c, "conn", func(*config.Env) connConfig { return connConfig{DSN: "sqlite://x"} }, nil)
		return
	}
	if cfg, ok := ConfigOf[connConfig](c); ok {
		*n.sawDSN = cfg.DSN
	}
}

func TestLoadConfigRunsInTheSortedOrder(t *testing.T) {
	var log []string
	var saw string
	queue := configNode{declaring{&node{name: "queue", log: &log, needs: []Key{KeyOf[orderConn]()}}}, &saw}
	connector := configNode{declaring{&node{name: "connector", log: &log, provides: []Key{KeyOf[orderConn]()}, register: []func(*ProviderContext) error{registersConn}}}, &saw}
	engine := Configure(WithProviders([]Provider{queue, connector}))
	if err := engine.Boot(); err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if saw != "sqlite://x" {
		t.Fatalf("the needing provider's LoadConfig saw %q, want the connector's configuration", saw)
	}
}

// LEMMEGO_BOOT_TRACE=1 prints each provider, in the order started, with
// the time its configuration and its Provide took, and the totals.
func TestTheBootTracePrintsEachProviderInStartOrder(t *testing.T) {
	var log []string
	queue := declaring{&node{name: "queue", log: &log, needs: []Key{KeyOf[orderConn]()}}}
	connector := declaring{&node{name: "connector", log: &log, provides: []Key{KeyOf[orderConn]()}, register: []func(*ProviderContext) error{registersConn}}}
	engine := Configure(WithEnv(map[string]string{BootTraceEnv: "1"}), WithProviders([]Provider{queue, connector}))
	var out bytes.Buffer
	engine.(*application).traceOut = &out
	if err := engine.Boot(); err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	trace := out.String()
	t.Logf("\n%s", trace)
	for _, want := range []string{"lemmego boot trace", "environment, app config, settings", "provider order (2 moved)", "total ", "2 providers"} {
		if !strings.Contains(trace, want) {
			t.Errorf("the trace does not say %q", want)
		}
	}
	// The connector was listed second and starts first.
	first, second := strings.Index(trace, "1  app.declaring (listed 2)"), strings.Index(trace, "2  app.declaring (listed 1)")
	if first < 0 || second < first {
		t.Errorf("the trace does not list the connector first and the queue after it")
	}
}

// Unset, nothing is traced or printed.
func TestTheBootTraceIsOffUnlessAsked(t *testing.T) {
	var log []string
	engine := Configure(WithEnv(map[string]string{BootTraceEnv: ""}), WithProviders([]Provider{&node{name: "a", log: &log}}))
	var out bytes.Buffer
	engine.(*application).traceOut = &out
	if err := engine.Boot(); err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if engine.(*application).trace != nil || out.Len() != 0 {
		t.Fatalf("traced with %s unset: %q", BootTraceEnv, out.String())
	}
}

// A failed boot still prints what ran.
func TestTheBootTracePrintsAFailedBoot(t *testing.T) {
	var log []string
	queue := declaring{&node{name: "queue", log: &log, needs: []Key{KeyOf[orderConn]()}}}
	engine := Configure(WithEnv(map[string]string{BootTraceEnv: "true"}), WithProviders([]Provider{&node{name: "a", log: &log}, queue}))
	var out bytes.Buffer
	engine.(*application).traceOut = &out
	if err := engine.Boot(); err == nil {
		t.Fatal("Boot() = nil, want the missing need")
	}
	if !strings.Contains(out.String(), "not started") {
		t.Fatalf("the trace of a failed boot does not show the provider that did not start:\n%s", out.String())
	}
}

func BenchmarkOrderProviders(b *testing.B) {
	var log []string
	connKey := KeyOf[orderConn]()
	providers := make([]Provider, 0, 24)
	providers = append(providers, &node{name: "logger", log: &log})
	providers = append(providers, declaring{&node{name: "connector", log: &log, provides: []Key{connKey}}})
	for range 22 {
		providers = append(providers, declaring{&node{name: "x", log: &log, needs: []Key{connKey.Optional()}}})
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := orderProviders(providers); err != nil {
			b.Fatal(err)
		}
	}
}
