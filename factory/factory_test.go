package factory_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/factory"
	"lemmego.org/fake"
)

type user struct {
	ID    int
	Name  string
	Email string
	Admin bool
}

type post struct {
	ID        int
	UserID    int
	Title     string
	Published bool
}

var (
	userFactory = factory.New(func(f *fake.Faker) user {
		return user{Name: f.Name(), Email: f.Unique().Email()}
	})
	admin       = factory.Set(func(u *user) { u.Admin = true })
	postFactory = factory.New(func(f *fake.Faker) post {
		return post{Title: f.Sentence(3), Published: true}
	})
	draft    = factory.Set(func(p *post) { p.Published = false })
	numbered = factory.Sequence(func(p *post, n int) { p.Title = fmt.Sprintf("Post %d", n) })
)

// store is a Persister that keeps what it saves in order, giving each value
// the next id, as a database would.
type store struct {
	saved []any
	fail  error
}

func (s *store) Persist(_ context.Context, value any) error {
	if s.fail != nil {
		return s.fail
	}
	switch v := value.(type) {
	case *user:
		v.ID = len(s.saved) + 1
		s.saved = append(s.saved, *v)
	case *post:
		v.ID = len(s.saved) + 1
		s.saved = append(s.saved, *v)
	default:
		return fmt.Errorf("unexpected %T", value)
	}
	return nil
}

func (s *store) describe() string {
	var out []string
	for _, v := range s.saved {
		switch v := v.(type) {
		case user:
			out = append(out, fmt.Sprintf("user#%d", v.ID))
		case post:
			out = append(out, fmt.Sprintf("post#%d(user %d)", v.ID, v.UserID))
		}
	}
	return strings.Join(out, " ")
}

func TestMakeAppliesTheDefinitionThenTheStatesAndSavesNothing(t *testing.T) {
	f := fake.New(1)
	u := factory.Make(f, userFactory, admin)
	if u.Name == "" || !strings.Contains(u.Email, "@example.") || !u.Admin || u.ID != 0 {
		t.Fatalf("Make = %+v", u)
	}
	// The definition is called for each value: nothing is shared.
	many := factory.MakeMany(f, 3, userFactory)
	if len(many) != 3 || many[0].Email == many[1].Email || many[1].Email == many[2].Email {
		t.Fatalf("MakeMany = %+v", many)
	}
	// A later state wins over an earlier one.
	if p := factory.Make(f, postFactory, draft, factory.Set(func(p *post) { p.Published = true })); !p.Published {
		t.Fatal("the states were not applied in order")
	}
	if got := factory.MakeMany(f, -1, userFactory); len(got) != 0 {
		t.Fatalf("MakeMany(-1) = %v", got)
	}
}

// With derives a factory and leaves the one it came from as it was.
func TestWithIsCopyOnWrite(t *testing.T) {
	f := fake.New(1)
	drafts := postFactory.With(draft)
	numberedDrafts := drafts.With(numbered)
	if factory.Make(f, drafts).Published || !factory.Make(f, postFactory).Published {
		t.Fatal("With changed the factory it derived from, or did not apply its state")
	}
	if p := factory.Make(f, numberedDrafts); p.Published || p.Title != "Post 1" {
		t.Fatalf("a factory derived twice = %+v", p)
	}
	if p := factory.Make(f, drafts); strings.HasPrefix(p.Title, "Post ") {
		t.Fatal("deriving a second factory changed the first")
	}
}

// A sequence counts across one Faker — every Make and Create of a test — and
// starts again at 1 for another.
func TestSequenceCountsPerFaker(t *testing.T) {
	f := fake.New(1)
	var titles []string
	for _, p := range factory.MakeMany(f, 2, postFactory, numbered) {
		titles = append(titles, p.Title)
	}
	titles = append(titles, factory.Make(f, postFactory, numbered).Title)
	if got := strings.Join(titles, ","); got != "Post 1,Post 2,Post 3" {
		t.Fatalf("titles = %s", got)
	}
	if p := factory.Make(fake.New(1), postFactory, numbered); p.Title != "Post 1" {
		t.Fatalf("another Faker's sequence started at %q", p.Title)
	}
}

func TestCreateSavesThroughThePersisterAndRunsAfterStates(t *testing.T) {
	f := fake.New(1)
	s := &store{}
	ctx := factory.WithPersister(context.Background(), s)

	author, err := factory.Create(ctx, f, userFactory)
	if err != nil || author.ID != 1 {
		t.Fatalf("Create = %+v, %v", author, err)
	}
	var after []int
	posts, err := factory.CreateMany(ctx, f, 2, postFactory, draft,
		factory.For(&author, func(p *post, u *user) { p.UserID = u.ID }),
		factory.After(func(_ context.Context, p *post) error {
			after = append(after, p.ID) // saved, so it has its id
			return nil
		}))
	if err != nil || len(posts) != 2 || posts[0].Published || posts[1].UserID != 1 {
		t.Fatalf("CreateMany = %+v, %v", posts, err)
	}
	if fmt.Sprint(after) != "[2 3]" {
		t.Fatalf("After saw ids %v", after)
	}
	// A Make runs no After state.
	factory.Make(f, postFactory, factory.After(func(context.Context, *post) error {
		t.Error("After ran for a Make")
		return nil
	}))

	// ForNew creates the parent first; Has creates the children after.
	if _, err := factory.Create(ctx, f, postFactory,
		factory.ForNew(userFactory, func(p *post, u *user) { p.UserID = u.ID }, admin)); err != nil {
		t.Fatal(err)
	}
	if _, err := factory.Create(ctx, f, userFactory,
		factory.Has(2, postFactory, func(p *post, u *user) { p.UserID = u.ID }, numbered)); err != nil {
		t.Fatal(err)
	}
	want := "user#1 post#2(user 1) post#3(user 1) user#4 post#5(user 4) user#6 post#7(user 6) post#8(user 6)"
	if got := s.describe(); got != want {
		t.Fatalf("saved %s\nwant  %s", got, want)
	}
	if u := s.saved[3].(user); !u.Admin {
		t.Fatal("ForNew did not apply the parent's states")
	}

	// ForNew in a Make makes the parent unsaved and links it.
	before := len(s.saved)
	p := factory.Make(f, postFactory, factory.ForNew(userFactory, func(p *post, u *user) { p.UserID = u.ID + 100 }))
	if p.UserID != 100 || len(s.saved) != before {
		t.Fatalf("a Make with ForNew saved something or did not link: %+v", p)
	}
}

func TestCreateFailures(t *testing.T) {
	f := fake.New(1)
	if _, err := factory.Create(context.Background(), f, userFactory); !errors.Is(err, factory.ErrNoPersister) {
		t.Fatalf("Create with no persister = %v", err)
	}
	broken := errors.New("disk full")
	ctx := factory.WithPersister(context.Background(), &store{fail: broken})
	if got, err := factory.CreateMany(ctx, f, 3, userFactory); !errors.Is(err, broken) || len(got) != 0 {
		t.Fatalf("CreateMany on a failing store = %v, %v", got, err)
	}
	failing := factory.After(func(context.Context, *user) error { return broken })
	if _, err := factory.Create(factory.WithPersister(context.Background(), &store{}), f, userFactory, failing); !errors.Is(err, broken) {
		t.Fatalf("a failing After = %v", err)
	}
	if _, err := factory.Create(factory.WithPersister(context.Background(), &store{}), f, factory.Factory[user]{}); err == nil {
		t.Fatal("a zero Factory created something")
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("a nil Faker did not panic")
			}
		}()
		factory.Make(nil, userFactory)
	}()
}

type persisterProvider struct{ persister factory.Persister }

func (p persisterProvider) Provide(c *app.ProviderContext) error {
	_, err := factory.Register(c, p.persister)
	return err
}

// The application's registered Persister is found from any context it hands
// out; WithPersister wins over it.
func TestPersisterFromTheApplication(t *testing.T) {
	registered := &store{}
	engine := app.Configure()
	engine.WithProviders([]app.Provider{persisterProvider{registered}})
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	ctx := app.ContextWithApp(context.Background(), engine)

	if got, ok := factory.PersisterFrom(ctx); !ok || got != factory.Persister(registered) {
		t.Fatalf("PersisterFrom = %v, %v", got, ok)
	}
	if _, err := factory.Create(ctx, fake.New(1), userFactory); err != nil || len(registered.saved) != 1 {
		t.Fatalf("Create through the registered persister: %v (%d saved)", err, len(registered.saved))
	}
	own := factory.PersisterFunc(func(context.Context, any) error { return nil })
	if got, _ := factory.PersisterFrom(factory.WithPersister(ctx, own)); fmt.Sprintf("%p", got) != fmt.Sprintf("%p", own) {
		t.Fatal("WithPersister did not win over the application's")
	}
}
