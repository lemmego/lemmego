package routes_test

import (
	{{- if or (and .EnableAuth (ne (printf "%s" .SQLDriver) "none")) (.HasModule "media")}}
	"bytes"
	{{- end}}
	{{- if and .EnableAuth (ne (printf "%s" .SQLDriver) "none")}}
	"encoding/json"
	{{- end}}
	{{- if .HasModule "media"}}
	"image"
	"image/color"
	"image/png"
	"strings"
	{{- end}}
	"os"
	"testing"
	{{- if or .HasQueue (and .EnableAuth (ne (printf "%s" .SQLDriver) "none"))}}
	"time"
	{{- end}}

	"lemmego.org/apptest"
	{{- if and .EnableAuth (ne (printf "%s" .SQLDriver) "none")}}
	"lemmego.org/auth"
	"lemmego.org/db"
	{{- end}}
	{{- if and .EnableAuth (ne (printf "%s" .SQLDriver) "none")}}
	"lemmego.org/event/eventtest"
	{{- end}}
	{{- if .HasModule "media"}}
	"lemmego.org/fs/storagetest"
	{{- end}}
	{{- if .HasModule "mail"}}
	"lemmego.org/mail/mailtest"
	{{- end}}
	{{- if .HasQueue}}
	"lemmego.org/tasker/queue"
	"lemmego.org/tasker/queue/queuetest"
	"lemmego.org/tasker/scheduler/scheduletest"
	{{- end}}

	"{{.ModuleName}}/bootstrap"
	{{- if and .EnableAuth (ne (printf "%s" .SQLDriver) "none")}}
	"{{.ModuleName}}/internal/events"
	"{{.ModuleName}}/internal/factories"
	{{- end}}
	{{- if .HasQueue}}
	"{{.ModuleName}}/internal/jobs"
	{{- end}}
	{{- if .HasModule "mail"}}
	"{{.ModuleName}}/internal/mailables"
	{{- end}}
	"{{.ModuleName}}/internal/testapp"
)

// The application under test is the application that ships.
//
// apptest.New goes through app.Configure and engine.Handler — the same
// sequence Run performs before it listens. Providers run, middleware
// installs, routes mount. A harness that reassembled those pieces itself
// would drift from production, and a test that passes against a drifted
// harness is worse than no test.
//
// Importing apptest also sets BCRYPT_ROUNDS=4 for this test binary when the
// environment, .env.test or .env has not set it, so a password hashed by a
// signup or a fixture costs a millisecond rather than most of the test.

// The package migrates once rather than once per test. Every test still has
// a database of its own: a copy of one migrated database on Postgres, and on
// MySQL a database emptied after the last test with the migrations' own rows
// put back.
func TestMain(m *testing.M) { os.Exit(apptest.Main(m)) }

// Routes and nothing else: no providers, so no database, so this runs
// anywhere. Useful for routing, redirects and status codes.
//
// Parallel, as a route test can be: every apptest.App has its own
// configuration, scratch database, cache, mailer and queue, finds the
// project's files without changing directory, and the package-level
// functions (cache.Put, mail.Send, queue.Dispatch, notify.Send) reach the App
// on the context they are given. What keeps a test sequential is anything it
// changes for the whole process: t.Setenv or os.Setenv, apptest.WithChdir, a
// process-wide default it installs itself (cache.SetGlobal, slog.SetDefault,
// ratelimit.TrustProxies), time.Local, or fixtures it shares with other
// tests on one database server — WithScratchLibSQL empties a shared server.
// The clock is not one of them: each App has its own, which a.FreezeTime and
// a.Travel adjust for that App alone.
{{- if .EnableGPA}}
//
// With GPA the database tests stay sequential too: repositories find their
// provider through GPA's process-wide registry, so every App in the process
// uses the first one registered, and a test that ends closes it under the
// others.
{{- end}}
func TestTheAPIAnswersAPing(t *testing.T) {
	t.Parallel()
	a := apptest.New(t,
		apptest.WithRoutes(bootstrap.LoadRoutes()...),
	)

	// a.Route builds a named route's path, so the test names the route
	// rather than spelling its URL.
	a.Get(a.Route("api.ping")).Send().
		AssertStatus(200).
		AssertJSONPath("message", "pong")
}

{{if eq (printf "%s" .SQLDriver) "sqlite"}}// The whole stack, against a scratch SQLite database that is created in the
// test's temporary directory, migrated, and removed when the test ends.
{{- else if eq (printf "%s" .SQLDriver) "libsql"}}// The whole stack, against the libSQL server .env.test points at, emptied
// and migrated before the test. It fails rather than skipping when that
// server is unreachable: a suite that skips and a suite that passes are the
// same exit code. `make libsql` starts one.
{{- else if eq (printf "%s" .SQLDriver) "none"}}// The whole stack: every provider, the middleware and the error pages that
// ship.
{{- else}}// The whole stack, against a real scratch database that is created, migrated
// and dropped around the test.
//
// The server comes from this application's own configuration, which under a
// test binary means .env.test. There is no separate environment variable
// naming a database, deliberately: two ways to say which server to use is two
// things that can disagree.
//
// It **fails rather than skipping** when that server is unreachable. Skipping
// looks kinder and costs more: a suite that skips and a suite that passes are
// the same exit code, so the only way to tell them apart is the clock. A test
// that needs a database and has none has not passed.
//
// So make sure .env.test points at a server you are running. The scratch
// databases are created on it and dropped when each test ends.
{{- end}}
func TestTheApplicationBootsWithEveryProvider(t *testing.T) {
	{{- if and (ne (printf "%s" .SQLDriver) "libsql") (not .EnableGPA)}}
	t.Parallel()
	{{- end}}
	// testapp.New boots bootstrap.App() — the value cmd/app runs — on a
	// scratch database. An option after it applies to this App alone: here
	// a variable, as if it were exported before the test started (the
	// process environment is neither read for it nor written). A typed
	// configuration is patched the same way with
	// apptest.Override(func(cfg *session.Config) { ... }).
	a := testapp.New(t, apptest.WithEnv(map[string]string{"APP_NAME": "routes-test"}))

	// Through the real middleware chain this time — the session wrapper, the
	// request logger, CSRF — rather than the bare router above.
	// a.Route builds a named route's path, so the test names the route
	// rather than spelling its URL.
	a.Get(a.Route("api.ping")).Send().
		AssertStatus(200).
		AssertJSONPath("message", "pong")

	// The application read the variable the test gave it.
	if got := a.App().Config().Name; got != "routes-test" {
		t.Errorf("APP_NAME = %q, want the test's own", got)
	}
}
{{- if and .EnableAuth (ne (printf "%s" .SQLDriver) "none")}}

// A factory makes a user and saves it in the test's scratch database, the
// database assertions read the table back, and ActingAs signs the user in for
// every request that follows — through the application's own user loader, so
// the handler receives the *models.User it would in production.
//
// The values come from a Faker seeded with the test's name: the same user on
// every run and every machine. internal/factories holds the definitions;
// `lemmego gen factory <Model>` scaffolds one for another model.
func TestTheSignedInUserIsServed(t *testing.T) {
	{{- if and (ne (printf "%s" .SQLDriver) "libsql") (not .EnableGPA)}}
	t.Parallel()
	{{- end}}
	a := testapp.New(t)
	user := a.Create(factories.User)
	a.AssertDatabaseHas("users", map[string]any{"email": user.Email, "name": user.Name})
	a.AssertDatabaseCount("users", 1, nil)

	// A guest asking for JSON is refused rather than sent to a login page.
	a.Get(a.Route("api.me")).Header("Accept", "application/json").Send().AssertStatus(401)

	a.ActingAs(user)
	a.Get(a.Route("api.me")).Send().
		AssertStatus(200).
		AssertJSONPath("user.email", user.Email)
}

// A login answers an email nobody has exactly as it answers a wrong
// password — same status, same body — so it cannot be used to find out which
// emails have accounts.
func TestALoginDoesNotSayWhichEmailsHaveAccounts(t *testing.T) {
	{{- if and (ne (printf "%s" .SQLDriver) "libsql") (not .EnableGPA)}}
	t.Parallel()
	{{- end}}
	a := testapp.New(t)
	a.Post("/api/register").JSON(map[string]any{
		"name": "Ada", "email": "ada@example.com",
		"password": "correct horse", "password_confirmation": "correct horse",
	}).Send().AssertStatus(200)
	a.Post("/api/login").JSON(map[string]any{"email": "ada@example.com", "password": "correct horse"}).
		Send().AssertStatus(200)

	wrongPassword := a.Post("/api/login").JSON(map[string]any{"email": "ada@example.com", "password": "wrong horse"}).Send()
	noAccount := a.Post("/api/login").JSON(map[string]any{"email": "nobody@example.com", "password": "wrong horse"}).Send()
	wrongPassword.AssertStatus(422)
	noAccount.AssertStatus(422)
	if !bytes.Equal(wrongPassword.Body, noAccount.Body) {
		t.Errorf("a wrong password answered %s and an unknown email %s", wrongPassword.Body, noAccount.Body)
	}
	if got, want := noAccount.Header.Get("Content-Type"), wrongPassword.Header.Get("Content-Type"); got != want {
		t.Errorf("an unknown email answered as %q, a wrong password as %q", got, want)
	}
}

// "Remember me" keeps a browser signed in after it restarts: the login issues
// a remember-me token, the restart drops the session and JWT cookies, and the
// token signs the next request back in — replacing itself as it does. Logging
// out deletes it.
func TestRememberMeSurvivesABrowserRestart(t *testing.T) {
	{{- if and (ne (printf "%s" .SQLDriver) "libsql") (not .EnableGPA)}}
	t.Parallel()
	{{- end}}
	a := testapp.New(t)
	user := a.Create(factories.User)
	a.Post("/api/login").JSON(map[string]any{"email": user.Email, "password": "password", "remember": true}).
		Send().AssertStatus(200).AssertCookie(auth.RememberCookie)

	a.RestartBrowser()
	a.Get(a.Route("api.me")).Send().AssertStatus(200).AssertJSONPath("user.email", user.Email)

	a.Post(a.Route("api.logout")).Send().AssertStatus(200).AssertCookieExpired(auth.RememberCookie)
	a.RestartBrowser()
	a.Get(a.Route("api.me")).Header("Accept", "application/json").Send().AssertStatus(401)
}

// A registration is stamped with the moment it happened, in UTC, whatever the
// zone of the machine serving it. created_at is a column without a zone, so a
// local time is stored as its wall clock and read back as if it were UTC: on
// a machine six hours east of Greenwich every account would be six hours
// younger than it is. The test moves the process six hours east, so it
// catches that on a machine whose own zone is UTC as well.
//
// Not parallel: the local zone belongs to the whole process.
func TestARegistrationIsStampedInUTC(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("UTC+6", 6*60*60)
	t.Cleanup(func() { time.Local = local })

	a := testapp.New(t)

	// The App's clock, frozen: the ORM, the models and everything else that
	// reads it stamp exactly this instant.
	before := a.FreezeTime(time.Date(2026, 12, 25, 9, 30, 0, 0, time.UTC))
	registered := a.Post("/api/register").JSON(map[string]any{
		"name": "Grace", "email": "grace@example.com",
		"password": "correct horse", "password_confirmation": "correct horse",
	}).Send()
	registered.AssertStatus(200)
	after := before

	// The instant is what matters; whatever zone a value is written in, it
	// has to fall within the request.
	within := func(what string, got time.Time) {
		t.Helper()
		if got.Before(before.Add(-time.Second)) || got.After(after.Add(time.Second)) {
			t.Errorf("%s is %s, but the account was registered between %s and %s",
				what, got.UTC(), before, after)
		}
	}

	created := createdAt(t, registered.Body)
	if _, offset := created.Zone(); offset != 0 {
		t.Errorf("the registration answered created_at %s, want it in UTC", created.Format(time.RFC3339Nano))
	}
	within("the created_at the registration answered", created)

	loggedIn := a.Post("/api/login").JSON(map[string]any{"email": "grace@example.com", "password": "correct horse"}).Send()
	loggedIn.AssertStatus(200)
	within("the created_at the login answered", createdAt(t, loggedIn.Body))

	// And what the table holds, read past the model.
	conn, ok := db.Resolve(a.App())
	if !ok {
		t.Fatal("the application has no database connection")
	}
	var stored any
	query := "SELECT created_at FROM users WHERE email = " + db.Placeholder(conn.Dialect(), 1)
	if err := conn.SQLDB().QueryRowContext(a.Ctx(), query, "grace@example.com").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	within("the stored created_at", storedTime(t, stored))
}

// A registration answers the id the database gave the new account. On MySQL
// a model whose generated key Bun could not see answered "id":0.
func TestARegistrationAnswersTheStoredID(t *testing.T) {
	{{- if and (ne (printf "%s" .SQLDriver) "libsql") (not .EnableGPA)}}
	t.Parallel()
	{{- end}}
	a := testapp.New(t)
	registered := a.Post("/api/register").JSON(map[string]any{
		"name": "Ida", "email": "ida@example.com",
		"password": "correct horse", "password_confirmation": "correct horse",
	}).Send()
	registered.AssertStatus(200)

	var answer struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal(registered.Body, &answer); err != nil {
		t.Fatalf("%v: %s", err, registered.Body)
	}
	conn, ok := db.Resolve(a.App())
	if !ok {
		t.Fatal("the application has no database connection")
	}
	var stored int64
	query := "SELECT id FROM users WHERE email = " + db.Placeholder(conn.Dialect(), 1)
	if err := conn.SQLDB().QueryRowContext(a.Ctx(), query, "ida@example.com").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if answer.User.ID == 0 || answer.User.ID != stored {
		t.Errorf("the registration answered id %d; the row's id is %d", answer.User.ID, stored)
	}
}

// createdAt reads user.created_at out of a JSON response.
func createdAt(t *testing.T, body []byte) time.Time {
	t.Helper()
	var answer struct {
		User struct {
			CreatedAt string `json:"created_at"`
		} `json:"user"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	at, err := time.Parse(time.RFC3339Nano, answer.User.CreatedAt)
	if err != nil {
		t.Fatalf("user.created_at: %v: %s", err, body)
	}
	return at
}

// storedTime reads a timestamp column the way the driver hands it over: a
// time.Time, or text — with an offset, or without one, which means UTC.
func storedTime(t *testing.T, value any) time.Time {
	t.Helper()
	switch v := value.(type) {
	case time.Time:
		return v
	case []byte:
		value = string(v)
	}
	text, ok := value.(string)
	if !ok {
		t.Fatalf("created_at was stored as %T", value)
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05.999999999",
	} {
		if at, err := time.Parse(layout, text); err == nil {
			return at
		}
	}
	t.Fatalf("created_at was stored as %q, which is not a timestamp", text)
	return time.Time{}
}

// A registration is announced: the handler dispatches events.UserRegistered
// to internal/listeners. eventtest.Fake records it instead of running the
// listeners, and the assertion reads it back.
func TestARegistrationIsAnnounced(t *testing.T) {
	{{- if and (ne (printf "%s" .SQLDriver) "libsql") (not .EnableGPA)}}
	t.Parallel()
	{{- end}}
	a := testapp.New(t)
	ev := eventtest.Fake(a)
	a.Post("/api/register").JSON(map[string]any{
		"name": "Ada", "email": "ada@example.com",
		"password": "correct horse", "password_confirmation": "correct horse",
	}).Send().AssertStatus(200)
	ev.AssertDispatched[events.UserRegistered](func(e events.UserRegistered) bool { return e.Email == "ada@example.com" })
}
{{- end}}
{{- if .HasModule "mail"}}

// The welcome email is recorded, not sent. mailtest.Fake makes this App's
// mailer keep every message until the test ends — built as it would be, so a
// template error still fails the request — and the assertions read the
// Mailable it was built from and the message it became. queuetest.Fake(a)
// does the same for jobs and notifytest.Fake(a) for notifications.
func TestTheWelcomeEmailIsSent(t *testing.T) {
	{{- if and (ne (printf "%s" .SQLDriver) "libsql") (not .EnableGPA)}}
	t.Parallel()
	{{- end}}
	a := testapp.New(t)
	mails := mailtest.Fake(a)

	a.Post("/mail/welcome").JSON(map[string]any{"name": "Ada", "email": "ada@example.com"}).Send().AssertStatus(200)

	mails.AssertSent[mailables.Welcome](func(m mailables.Welcome) bool { return m.Name == "Ada" })
	if msg := mails.AssertSentTo("ada@example.com"); msg.Subject != "Welcome, Ada" {
		t.Errorf("the welcome email's subject is %q", msg.Subject)
	}
	mails.AssertCount(1)
}
{{- end}}
{{- if .HasQueue}}

// The example job is registered by internal/jobs/jobs_gen.go, which
// `lemmego generate` writes: queuetest.Fake records the dispatch instead of
// queueing it, and RunPushed runs it as a worker would — decoded by the kind
// its registration gives it.
func TestTheExampleJobRuns(t *testing.T) {
	{{- if and (ne (printf "%s" .SQLDriver) "libsql") (not .EnableGPA)}}
	t.Parallel()
	{{- end}}
	a := testapp.New(t)
	q := queuetest.Fake(a)
	if _, err := queue.Dispatch(a.Ctx(), &jobs.Hello{Name: "Ada"}); err != nil {
		t.Fatal(err)
	}
	q.AssertPushed[*jobs.Hello](func(j *jobs.Hello) bool { return j.Name == "Ada" })
	if err := q.RunPushed(); err != nil {
		t.Fatal(err)
	}
}

// internal/schedule runs the example job daily, at midnight UTC. The
// scheduler reads the application's clock, so travelling it is what makes
// the task due: nothing runs at 23:59, the job is queued at midnight.
func TestTheExampleJobIsScheduledDaily(t *testing.T) {
	{{- if and (ne (printf "%s" .SQLDriver) "libsql") (not .EnableGPA)}}
	t.Parallel()
	{{- end}}
	a := testapp.New(t)
	q := queuetest.Fake(a)
	scheduletest.AssertScheduled[*jobs.Hello](a, "daily at 00:00")

	a.FreezeTime(time.Date(2026, 12, 24, 23, 59, 0, 0, time.UTC))
	scheduletest.AssertNotRan(t, scheduletest.RunDue(a), "jobs.Hello")
	q.AssertNothingPushed()

	a.Travel(time.Minute)
	scheduletest.AssertRan(t, scheduletest.RunDue(a), "jobs.Hello")
	q.AssertPushed[*jobs.Hello](func(j *jobs.Hello) bool { return j.Name == "the scheduler" })
}
{{- end}}

{{- if .HasModule "media"}}

// An uploaded image is stored as the renditions the pipeline made, each with
// its public URL. storagetest.Fake puts an in-memory disk behind "public" for
// this test, so nothing reaches storage/ and the URLs are the fake's
// deterministic ones.
func TestAnUploadedImageIsStoredAsRenditions(t *testing.T) {
	{{- if and (ne (printf "%s" .SQLDriver) "libsql") (not .EnableGPA)}}
	t.Parallel()
	{{- end}}
	a := testapp.New(t)
	disk := storagetest.Fake(a, "public")

	resp := a.Post("/media/upload").File("image", "photo.png", testPNG(t, 640, 480)).Send().AssertStatus(200)

	disk.AssertCount("uploads", 3) // the cleaned original, lg and sm
	path, _ := resp.JSONValue("variants.0.path").(string)
	disk.AssertExists(path)
	resp.AssertJSONPath("variants.0.url", disk.URL(path))
}

// A document is stored as it was sent, under a name from its content; one
// that is not a PDF or an image is refused with a 422 and nothing is stored.
func TestAnAttachmentIsStoredAndAnythingElseRefused(t *testing.T) {
	{{- if and (ne (printf "%s" .SQLDriver) "libsql") (not .EnableGPA)}}
	t.Parallel()
	{{- end}}
	a := testapp.New(t)
	disk := storagetest.Fake(a, "public")

	pdf := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	resp := a.Post("/media/attachments").File("file", "invoice.pdf", pdf).Send().AssertStatus(200)
	path, _ := resp.JSONValue("path").(string)
	if !strings.HasPrefix(path, "attachments/") || !strings.HasSuffix(path, ".pdf") {
		t.Fatalf("stored at %q, want attachments/<random>.pdf", path)
	}
	if !bytes.Equal(disk.Get(path), pdf) {
		t.Fatal("the stored file is not what was sent")
	}

	a.Post("/media/attachments").File("file", "invoice.pdf", []byte("<html><script>alert(1)</script>")).
		Send().AssertStatus(422)
	disk.AssertCount("attachments", 1)
}

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
{{- end}}
