package session_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"
	"lemmego.org/app"
	sessionprovider "lemmego.org/providers/session"
	"lemmego.org/session"
)

// The memory and file stores judge expiry by the application's clock: a
// session committed with two hours to live — while the clock is frozen at
// any date — is found an hour later and gone three hours later.
func TestSessionsExpireByTheApplicationsClock(t *testing.T) {
	for _, driver := range []string{"memory", "file"} {
		t.Run(driver, func(t *testing.T) {
			a := app.Configure(app.WithEnv(map[string]string{
				"SESSION_DRIVER": driver, "SESSION_FILES": filepath.Join(t.TempDir(), "session"),
			}))
			a.WithProviders([]app.Provider{&sessionprovider.Provider{}})
			if err := a.Boot(); err != nil {
				t.Fatal(err)
			}
			store := app.Get[*session.Session](a).Store
			if s, ok := store.(interface{ StopCleanup() }); ok {
				defer s.StopCleanup()
			}

			for _, at := range []time.Time{
				time.Date(2040, 1, 1, 9, 0, 0, 0, time.UTC), // ahead of the system clock
				time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC), // behind it
			} {
				a.Clock().Freeze(at)
				// What the session manager hands a store: the system clock
				// plus the lifetime.
				if err := store.Commit("token", []byte("data"), time.Now().Add(2*time.Hour)); err != nil {
					t.Fatal(err)
				}
				a.Clock().Travel(time.Hour)
				if _, found := find(t, store); !found {
					t.Fatalf("frozen at %v: a session with an hour left was not found", at)
				}
				a.Clock().Travel(2 * time.Hour)
				if _, found := find(t, store); found {
					t.Fatalf("frozen at %v: a session three hours old outlived its two-hour lifetime", at)
				}
			}
		})
	}
}

func find(t *testing.T, store scs.Store) ([]byte, bool) {
	t.Helper()
	b, found, err := store.Find("token")
	if err != nil {
		t.Fatal(err)
	}
	return b, found
}
