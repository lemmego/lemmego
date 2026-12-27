package ormauth_test

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
	"golang.org/x/crypto/bcrypt"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/auth"
	"lemmego.org/auth/ormauth"
	ormconnector "lemmego.org/connectors/orm"
	"lemmego.org/db"
	"lemmego.org/event"
	"lemmego.org/i18n"
	i18nprovider "lemmego.org/i18n/provider"
	"lemmego.org/migration"
	"lemmego.org/orm"
	sessionprovider "lemmego.org/providers/session"
)

// member is a user model with nothing auth-shaped about it: no GetID, no
// GetPassword.
type member struct {
	Number   uint64 `json:"id" orm:"column:id;primaryKey;autoIncrement"`
	Email    string `json:"email" orm:"column:email"`
	Password string `json:"-" orm:"column:password"`
}

func (member) TableName() string { return "members" }

const password = "correct horse battery staple"

func init() {
	migration.GetMigrator().AddMigration(&migration.Migration{
		Version: "20261226000001",
		Up: func(tx *sql.Tx) error {
			statements := append([]string{
				`CREATE TABLE members (id INTEGER PRIMARY KEY AUTOINCREMENT, email TEXT NOT NULL UNIQUE, password TEXT NOT NULL)`,
			}, auth.RememberTokensTable(db.SQLite)...)
			for _, statement := range statements {
				if _, err := tx.Exec(statement); err != nil {
					return err
				}
			}
			return nil
		},
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec(`DROP TABLE remember_tokens; DROP TABLE members`)
			return err
		},
	})
}

type events struct{ loggedIn, remembered, failed, loggedOut int }

// newApp boots an application on a scratch SQLite database with sessions,
// auth over ormauth, and one member, ada@example.com, whose hash was made at
// cost 5 while BCRYPT_ROUNDS asks for 4.
func newApp(t *testing.T, more ...apptest.Option) (*apptest.App, *events, *member) {
	t.Helper()
	t.Setenv("BCRYPT_ROUNDS", "4")
	seen := &events{}
	a := apptest.New(t, append([]apptest.Option{
		apptest.WithEnv(map[string]string{
			"DB_CONNECTION": "sqlite", "DB_DRIVER": "sqlite", "DB_URL": "", "DB_DATABASE": "./storage/unused.sqlite",
			"SESSION_DRIVER": "memory",
		}),
		apptest.WithScratchSQLite(),
		apptest.WithProviders(&ormconnector.Provider{}, &sessionprovider.Provider{}, &auth.Provider{Users: ormauth.Users[member]()}),
		apptest.WithListeners(func(l *event.Listeners) {
			event.Listen(l, func(_ context.Context, e auth.LoggedIn) error {
				if e.Remembered {
					seen.remembered++
				} else {
					seen.loggedIn++
				}
				return nil
			})
			event.Listen(l, func(context.Context, auth.LoginFailed) error { seen.failed++; return nil })
			event.Listen(l, func(context.Context, auth.LoggedOut) error { seen.loggedOut++; return nil })
		}),
		apptest.WithRoutes(func(a app.App) {
			r := a.Router()
			r.Post("/login", func(c app.Context) error {
				var in struct {
					Email, Password string
					Remember        bool
				}
				if err := c.DecodeJSON(&in); err != nil {
					return err
				}
				if err := auth.Attempt(c, in.Email, in.Password, auth.Remember(in.Remember)); err != nil {
					return err
				}
				user, _ := auth.UserAs[*member](c)
				return c.JSON(app.M{"email": user.Email, "token": auth.Token(c)})
			})
			r.Get("/me", auth.Protected, func(c app.Context) error {
				user, ok := auth.UserAs[*member](c)
				if !ok {
					return c.Forbidden()
				}
				return c.JSON(app.M{"email": user.Email})
			})
			// The locale read before the route's authentication, as a
			// middleware that shares it with every page does.
			readsLocale := func(c app.Context) error { c.Locale(); return c.Next() }
			r.Get("/me/localised", readsLocale, auth.Protected, func(c app.Context) error {
				user, ok := auth.UserAs[*member](c)
				if !ok {
					return c.Forbidden()
				}
				return c.JSON(app.M{"email": user.Email, "locale": c.Locale()})
			})
			r.Post("/logout", func(c app.Context) error {
				auth.Logout(c)
				return c.JSON(app.M{"ok": true})
			})
			r.Post("/login-as/{id}", func(c app.Context) error {
				user, err := orm.FromRoute[member](c, "id")
				if err != nil {
					return err
				}
				if res := auth.LoginAs(c, user); res.Err != nil {
					return res.Err
				}
				return c.JSON(app.M{"ok": true})
			})
		}),
	}, more...)...)
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 5)
	if err != nil {
		t.Fatal(err)
	}
	ada := &member{Email: "ada@example.com", Password: string(hash)}
	if _, err := orm.Model[member]().Create(a.Ctx(), ada); err != nil {
		t.Fatal(err)
	}
	return a, seen, ada
}

func login(a *apptest.App, email, pw string, remember bool) *apptest.Response {
	return a.Post("/login").JSON(map[string]any{"email": email, "password": pw, "remember": remember}).Send()
}

// restart drops what a browser forgets when it restarts: the session and JWT
// cookies, which carry no expiry. A remember-me cookie stays.
func restart(a *apptest.App) { a.RestartBrowser() }

func cookie(t *testing.T, r *apptest.Response, name string) *http.Cookie {
	t.Helper()
	for _, c := range r.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func storedHash(t *testing.T, a *apptest.App, id uint64) string {
	t.Helper()
	m, err := orm.Model[member]().Find(a.Ctx(), id)
	if err != nil {
		t.Fatal(err)
	}
	return m.Password
}

// Attempt signs in with the right password, through a model that implements
// nothing, and refuses a wrong password, an unknown email and an empty one
// with the same 422 on the email field — so the answer does not say which
// emails have accounts. It dispatches LoggedIn and LoginFailed, and replaces
// a hash made at another cost.
func TestAttemptSignsInAndRefusesEveryFailureAlike(t *testing.T) {
	a, seen, ada := newApp(t)

	login(a, "ada@example.com", password, false).AssertStatus(200).AssertJSONPath("email", "ada@example.com")
	a.Get("/me").Send().AssertStatus(200).AssertJSONPath("email", "ada@example.com")
	if cost, _ := bcrypt.Cost([]byte(storedHash(t, a, ada.Number))); cost != 4 {
		t.Errorf("the hash is at cost %d after signing in; want it replaced at BCRYPT_ROUNDS=4", cost)
	}

	var bodies []string
	for _, attempt := range [][2]string{{"ada@example.com", "wrong"}, {"nobody@example.com", password}, {"ada@example.com", ""}} {
		r := login(a, attempt[0], attempt[1], false).AssertStatus(422).
			AssertJSONPath("errors.email.0", auth.DefaultCredentialsMessage)
		bodies = append(bodies, string(r.Body))
	}
	if bodies[0] != bodies[1] || bodies[1] != bodies[2] {
		t.Errorf("the refusals differ:\n%s", strings.Join(bodies, "\n"))
	}
	if seen.loggedIn != 1 || seen.failed != 3 {
		t.Errorf("LoggedIn %d, LoginFailed %d; want 1 and 3", seen.loggedIn, seen.failed)
	}
}

// Remember(true) issues a token that signs a restarted browser in, replacing
// itself on use; it is gone after its lifetime by the application's clock,
// after logout, and after a password change, and a token presented with the
// wrong secret revokes the user's tokens.
func TestRememberMeIssuesRotatesExpiresAndRevokes(t *testing.T) {
	t.Run("issue and rotate", func(t *testing.T) {
		a, seen, _ := newApp(t)
		first := cookie(t, login(a, "ada@example.com", password, true).AssertStatus(200), auth.RememberCookie)
		if first == nil || first.MaxAge < 29*24*3600 || !first.HttpOnly {
			t.Fatalf("remember cookie = %+v; want an HttpOnly cookie lasting 30 days", first)
		}
		a.AssertDatabaseCount("remember_tokens", 1, nil)

		restart(a)
		r := a.Get("/me").Send().AssertStatus(200).AssertJSONPath("email", "ada@example.com")
		second := cookie(t, r, auth.RememberCookie)
		if second == nil || second.Value == first.Value {
			t.Fatalf("the token was not replaced on use: %+v", second)
		}
		a.AssertDatabaseCount("remember_tokens", 1, nil)
		if seen.remembered != 1 {
			t.Errorf("LoggedIn{Remembered: true} dispatched %d times; want 1", seen.remembered)
		}

		// The spent token signs nobody in.
		restart(a)
		a.ForgetCookies(auth.RememberCookie)
		a.Get("/me").Header("Cookie", auth.RememberCookie+"="+first.Value).Send().AssertStatus(401)
	})

	t.Run("expire", func(t *testing.T) {
		a, _, _ := newApp(t)
		login(a, "ada@example.com", password, true).AssertStatus(200)
		a.Travel(29 * 24 * time.Hour)
		restart(a)
		a.Get("/me").Send().AssertStatus(200)
		// Rotation keeps the expiry of the sign-in that issued the token.
		a.Travel(2 * 24 * time.Hour)
		restart(a)
		a.Get("/me").Send().AssertStatus(401)
		a.AssertDatabaseCount("remember_tokens", 0, nil)
	})

	t.Run("revoked on logout", func(t *testing.T) {
		a, seen, _ := newApp(t)
		login(a, "ada@example.com", password, true).AssertStatus(200)
		a.Post("/logout").Send().AssertStatus(200).AssertCookieExpired(auth.RememberCookie)
		a.AssertDatabaseCount("remember_tokens", 0, nil)
		a.Get("/me").Send().AssertStatus(401)
		if seen.loggedOut != 1 {
			t.Errorf("LoggedOut dispatched %d times; want 1", seen.loggedOut)
		}
	})

	t.Run("revoked by a password change", func(t *testing.T) {
		a, _, ada := newApp(t)
		login(a, "ada@example.com", password, true).AssertStatus(200)
		hash, _ := bcrypt.GenerateFromPassword([]byte("a new password"), 4)
		if _, err := orm.Model[member]().Where(orm.Eq("id", ada.Number)).UpdateAll(a.Ctx(), map[string]any{"password": string(hash)}); err != nil {
			t.Fatal(err)
		}
		restart(a)
		a.Get("/me").Send().AssertStatus(401)
		a.AssertDatabaseCount("remember_tokens", 0, nil)
	})

	t.Run("a wrong secret revokes the user's tokens", func(t *testing.T) {
		a, _, _ := newApp(t)
		issued := cookie(t, login(a, "ada@example.com", password, true), auth.RememberCookie)
		login(a, "ada@example.com", password, true) // a second browser
		a.AssertDatabaseCount("remember_tokens", 2, nil)
		selector, _, _ := strings.Cut(issued.Value, ":")
		restart(a)
		a.ForgetCookies(auth.RememberCookie)
		a.Get("/me").Header("Cookie", auth.RememberCookie+"="+selector+":"+strings.Repeat("A", 43)).Send().AssertStatus(401)
		a.AssertDatabaseCount("remember_tokens", 0, nil)
	})
}

// ActingAs and LoginAs take the model itself: ormauth tells its id from the
// primary key.
func TestTheModelItselfIsEnoughForActingAsAndLoginAs(t *testing.T) {
	a, _, ada := newApp(t)
	a.ActingAs(ada)
	a.Get("/me").Send().AssertStatus(200).AssertJSONPath("email", "ada@example.com")
	a.ActingAs(nil)

	a.Post("/login-as/" + strconv.FormatUint(ada.Number, 10)).Send().AssertStatus(200)
	a.Get("/me").Send().AssertStatus(200).AssertJSONPath("email", "ada@example.com")
}

// ByID reads an id that is not a key as no user, not a failure.
func TestByIDReadsAStaleIDAsNoUser(t *testing.T) {
	a, _, _ := newApp(t)
	users := ormauth.Users[member]()
	for _, id := range []string{"not-a-number", "999"} {
		if _, err := users.ByID(a.Ctx(), id); !errors.Is(err, auth.ErrUserNotFound) {
			t.Errorf("ByID(%q) = %v; want ErrUserNotFound", id, err)
		}
	}
	if _, err := ormauth.Users[member](ormauth.Login("nickname")).ByLogin(a.Ctx(), "x"); err == nil || !strings.Contains(err.Error(), "nickname") {
		t.Errorf("a missing login column = %v; want it named", err)
	}
}

// A remember-me cookie signs a restarted browser in when the application's
// locale hook asks auth who the reader is before the route's own Protected
// does. The hook ran on a Context with no response writer: Check replaced the
// token there, its cookie could not be sent, and Protected then found the
// browser's token gone, expired the cookie and answered 401 — so no remembered
// reader of such an application was ever signed back in. The reader is
// signed in, in their stored language, and receives exactly one replacement
// cookie; the token it names is the only one stored.
func TestRememberMeSignsInWhenTheLocaleHookAsksFirst(t *testing.T) {
	cat, err := i18n.NewCatalog("en", "fr")
	if err != nil {
		t.Fatal(err)
	}
	hooked := 0
	a, seen, _ := newApp(t, apptest.WithProviders(&i18nprovider.Provider{
		Catalog: cat,
		UserLocale: func(c app.Context) (string, bool) {
			hooked++
			if err := auth.Check(c); err != nil {
				return "", false
			}
			if _, ok := auth.UserAs[*member](c); !ok {
				return "", false
			}
			return "fr", true
		},
	}))
	first := cookie(t, login(a, "ada@example.com", password, true).AssertStatus(200), auth.RememberCookie)
	if first == nil {
		t.Fatal("signing in with remember issued no cookie")
	}

	restart(a)
	hooked = 0
	r := a.Get("/me/localised").Send()
	r.AssertStatus(200).AssertJSONPath("email", "ada@example.com").AssertJSONPath("locale", "fr")
	var replacements []*http.Cookie
	for _, c := range r.Cookies() {
		if c.Name == auth.RememberCookie {
			replacements = append(replacements, c)
		}
	}
	if len(replacements) != 1 || replacements[0].Value == first.Value || replacements[0].MaxAge <= 0 {
		t.Fatalf("remember cookies sent = %+v; want exactly one, replacing %q", replacements, first.Value)
	}
	if hooked != 1 {
		t.Errorf("the locale hook ran %d times; want once", hooked)
	}
	if seen.remembered != 1 {
		t.Errorf("LoggedIn{Remembered: true} dispatched %d times; want 1", seen.remembered)
	}
	selector, _, _ := strings.Cut(replacements[0].Value, ":")
	a.AssertDatabaseCount("remember_tokens", 1, nil)
	a.AssertDatabaseHas("remember_tokens", map[string]any{"selector": selector})

	// The session the remembered sign-in started carries the next request.
	a.Get("/me").Send().AssertStatus(200)
}
