package apptest

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/auth"
	gormconnector "lemmego.org/connectors/gorm"
	ormconnector "lemmego.org/connectors/orm"
	"lemmego.org/db"
	"lemmego.org/factory"
	"lemmego.org/fake"
	"lemmego.org/orm"
)

type member struct {
	ID        int64 `orm:"primaryKey;autoIncrement" gorm:"primaryKey"`
	Email     string
	Name      string
	DeletedAt *time.Time
}

func (member) TableName() string { return "members" }

func (m *member) GetID() string { return strconv.FormatInt(m.ID, 10) }

const membersDDL = `CREATE TABLE members (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE, name TEXT, deleted_at DATETIME)`

var (
	memberFactory = factory.New(func(f *fake.Faker) member {
		return member{Email: f.Unique().Email(), Name: f.Name()}
	})
	trashed = factory.Set(func(m *member) {
		at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		m.DeletedAt = &at
	})
)

// membersBundle is an application with the ORM connector, auth loading a
// member through orm.Model, and a guarded /me — the shape a project's
// bootstrap.App() has.
func membersBundle() app.Bundle {
	return app.Bundle{
		Options: []app.OptFunc{app.WithEnv(map[string]string{"APP_NAME": "from-the-bundle"})},
		Providers: []app.Provider{
			&ormconnector.Provider{},
			&auth.Provider{Configure: func(cfg *auth.Config, _ *app.ConfigContext) {
				cfg.DisableSession, cfg.JwtSecret = true, "test-secret"
			}, Opts: &auth.Opts{UserLoader: func(c app.Context, id string) (any, error) {
				m, err := orm.Model[member]().Find(c, id)
				if errors.Is(err, orm.ErrNotFound) {
					return nil, auth.ErrUserNotFound
				}
				return m, err
			}}},
		},
		Routes: []app.RouteCallback{func(a app.App) {
			a.Router().Get("/me", auth.Protected, func(c app.Context) error {
				m, ok := auth.UserAs[*member](c)
				if !ok {
					return c.JSON(app.M{"typed": false})
				}
				return c.JSON(app.M{"email": m.Email})
			}).Name("me")
		}},
	}
}

func newMembersApp(t *testing.T, opts ...Option) *App {
	t.Helper()
	a := New(t, append([]Option{WithBundle(membersBundle()), WithEnv(sqliteEnv()), WithScratchSQLiteNoMigrate()}, opts...)...)
	if _, err := orm.Exec(a.Ctx(), membersDDL); err != nil {
		t.Fatal(err)
	}
	return a
}

// One option boots the bundle — its options, providers and routes — and an
// option after it still overrides the bundle.
func TestWithBundleBootsTheApplicationItDescribes(t *testing.T) {
	a := newMembersApp(t)
	if got := a.App().Config().Name; got != "from-the-bundle" {
		t.Fatalf("APP_NAME = %q, want the bundle's", got)
	}
	a.Get(a.Route("me")).Send().AssertStatus(http.StatusUnauthorized)

	overridden := newMembersApp(t, WithEnv(map[string]string{"APP_NAME": "from-the-test"}))
	if got := overridden.App().Config().Name; got != "from-the-test" {
		t.Fatalf("APP_NAME = %q: an option after WithBundle must win", got)
	}
}

// A factory's Create saves through the connector's persister into the
// scratch database, the database assertions read it back, and ActingAs
// signs the saved user in for every request after it.
func TestFactoriesActingAsAndDatabaseAssertions(t *testing.T) {
	a := newMembersApp(t)

	ada := a.Create(memberFactory)
	if ada.ID == 0 {
		t.Fatalf("Create did not write the generated key back: %+v", ada)
	}
	a.AssertDatabaseHas("members", map[string]any{"email": ada.Email, "name": ada.Name, "deleted_at": nil})
	a.AssertDatabaseMissing("members", map[string]any{"email": "nobody@example.com"})
	a.AssertDatabaseCount("members", 1, nil)

	others := a.CreateMany(2, memberFactory)
	gone := a.Create(memberFactory, trashed)
	a.AssertDatabaseCount("members", 4, nil)
	a.AssertDatabaseCount("members", 3, map[string]any{"deleted_at": nil})
	a.AssertDatabaseHas("members", map[string]any{"id": gone.ID, "deleted_at": NotNull})
	a.AssertSoftDeleted("members", map[string]any{"email": gone.Email})
	a.AssertNotSoftDeleted("members", map[string]any{"email": others[1].Email})
	if unsaved := a.Make(memberFactory); unsaved.ID != 0 {
		t.Fatal("Make saved the value")
	}
	a.AssertDatabaseCount("members", 4, nil)

	// ActingAs a model signs it in for every request from now on, through
	// the application's own loader.
	a.ActingAs(ada)
	a.Get("/me").Send().AssertStatus(http.StatusOK).AssertJSONPath("email", ada.Email)
	a.Get("/me").Send().AssertStatus(http.StatusOK).AssertJSONPath("email", ada.Email)
	// One request as someone else, or as a guest, leaves the App's choice.
	a.Get("/me").ActingAs(&others[0]).Send().AssertStatus(http.StatusOK).AssertJSONPath("email", others[0].Email)
	a.Get("/me").ActingAs(nil).Send().AssertStatus(http.StatusUnauthorized)
	a.Get("/me").Send().AssertStatus(http.StatusOK).AssertJSONPath("email", ada.Email)
	// By id, as before.
	a.Get("/me").ActingAs(strconv.FormatInt(others[1].ID, 10)).Send().AssertJSONPath("email", others[1].Email)
	a.Get("/me").ActingAs(others[1].ID).Send().AssertJSONPath("email", others[1].Email)
	a.ActingAs(nil)
	a.Get("/me").Send().AssertStatus(http.StatusUnauthorized)
}

// An App's Faker is seeded from the test's name, so a test makes the same
// values on every run; WithSeed pins another seed.
func TestTheFakerIsSeededFromTheTestName(t *testing.T) {
	first, second := newMembersApp(t), newMembersApp(t)
	if a, b := first.Make(memberFactory), second.Make(memberFactory); a != b {
		t.Fatalf("two Apps in one test made %+v and %+v", a, b)
	}
	if got, want := first.Faker().SeedValue(), fake.SeedOf(t.Name()); got != want {
		t.Fatalf("seed %d, want the hash of the test's name %d", got, want)
	}
	seeded := newMembersApp(t, WithSeed(5))
	if got, want := seeded.Make(memberFactory).Email, fake.New(5).Unique().Email(); got != want {
		t.Fatalf("WithSeed(5) made %q, want %q", got, want)
	}
}

// The assertions read the application's pool whichever connector it uses:
// with GORM's, the contexts carry no ORM connection.
func TestDatabaseAssertionsWithAnotherConnector(t *testing.T) {
	a := New(t, WithEnv(sqliteEnv()), WithScratchSQLiteNoMigrate(), WithProviders(&gormconnector.Provider{}))
	if _, err := orm.Model[member]().Count(a.Ctx()); !errors.Is(err, orm.ErrNoConnection) {
		t.Fatalf("a GORM application's context carries an ORM connection (%v); the test proves nothing", err)
	}
	conn, ok := db.Resolve(a.App())
	if !ok {
		t.Fatal("no db.Connection")
	}
	if _, err := conn.SQLDB().Exec(membersDDL); err != nil {
		t.Fatal(err)
	}
	saved := a.Create(memberFactory)
	a.AssertDatabaseHas("members", map[string]any{"email": saved.Email})
	a.AssertDatabaseCount("members", 1, nil)
}

func TestSubjectOf(t *testing.T) {
	type keyed struct{ ID uint64 }
	type uuidKeyed struct{ ID stringer }
	for _, c := range []struct {
		in   any
		want string
	}{
		{nil, ""}, {"7", "7"}, {int64(8), "8"}, {uint(9), "9"}, {(*member)(nil), ""},
		{member{ID: 10}, "10"}, {&member{ID: 11}, "11"}, {keyed{ID: 12}, "12"}, {&keyed{ID: 13}, "13"},
		{uuidKeyed{ID: "6f1c"}, "6f1c"},
	} {
		if got, err := subjectOf(c.in); err != nil || got != c.want {
			t.Errorf("subjectOf(%#v) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	if _, err := subjectOf(struct{ Name string }{"no id"}); err == nil || !strings.Contains(err.Error(), "cannot tell the id") {
		t.Errorf("a value with no id = %v", err)
	}
}

type stringer string

func (s stringer) String() string { return string(s) }

func TestDescribeAndPeek(t *testing.T) {
	if got := describe(map[string]any{"b": nil, "a": "x", "c": NotNull}); got != `where a = "x" and b IS NULL and c IS NOT NULL` {
		t.Fatalf("describe = %s", got)
	}
	a := newMembersApp(t)
	if got := a.peek("members", map[string]any{"email": "x"}); got != "; the table is empty" {
		t.Fatalf("peek of an empty table = %q", got)
	}
	m := a.Create(memberFactory)
	if got := a.peek("members", map[string]any{"email": "x"}); !strings.Contains(got, `email="`+m.Email+`"`) {
		t.Fatalf("peek = %q", got)
	}
}
