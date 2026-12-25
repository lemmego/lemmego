package gormconnector

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/factory"
	"lemmego.org/fake"
)

type factoryWidget struct {
	ID   int64 `gorm:"primaryKey;autoIncrement"`
	Name string
}

func (factoryWidget) TableName() string { return "factory_widgets" }

// BeforeCreate is the framework's own hook, which a repository calls.
func (w *factoryWidget) BeforeCreate(context.Context) error {
	w.Name = "hooked-" + w.Name
	return nil
}

var widgetFactory = factory.New(func(f *fake.Faker) factoryWidget { return factoryWidget{Name: f.Word()} })

// The provider registers a factory.Persister for its connection, in both
// modes, so a factory's Create saves through it — generated key included —
// from any context the application hands out.
func TestProvideRegistersAFactoryPersister(t *testing.T) {
	for _, useGPA := range []bool{false, true} {
		t.Run(map[bool]string{false: "without GPA", true: "with GPA"}[useGPA], func(t *testing.T) {
			a := app.Configure(app.WithEnv(map[string]string{
				"DB_CONNECTION": "sqlite",
				"DB_DRIVER":     "sqlite",
				"DB_DATABASE":   filepath.Join(t.TempDir(), "factory.sqlite"),
			}))
			p := &Provider{UseGPA: useGPA}
			a.WithProviders([]app.Provider{p})
			if err := a.Boot(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = p.Shutdown(context.Background()) })
			conn, _ := db.Resolve(a)
			if _, err := conn.SQLDB().Exec(`CREATE TABLE factory_widgets (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT)`); err != nil {
				t.Fatal(err)
			}

			ctx := app.ContextWithApp(context.Background(), a)
			if _, ok := factory.PersisterFrom(ctx); !ok {
				t.Fatal("no factory.Persister registered")
			}
			widgets, err := factory.CreateMany(ctx, fake.New(1), 2, widgetFactory)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(widgets[0].Name, "hooked-") {
				t.Fatalf("the model's BeforeCreate(ctx) hook did not run: %+v", widgets[0])
			}
			if widgets[0].ID == 0 || widgets[1].ID == widgets[0].ID {
				t.Fatalf("the generated keys were not written back: %+v", widgets)
			}
			var n int
			if err := conn.SQLDB().QueryRow(`SELECT COUNT(*) FROM factory_widgets`).Scan(&n); err != nil || n != 2 {
				t.Fatalf("%d rows, %v", n, err)
			}
		})
	}
}
