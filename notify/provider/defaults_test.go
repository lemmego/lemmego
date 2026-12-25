package provider_test

import (
	"context"
	"strings"
	"testing"

	_ "github.com/glebarez/go-sqlite"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/broadcast/broadcasttest"
	bprovider "lemmego.org/broadcast/provider"
	ormconnector "lemmego.org/connectors/orm"
	"lemmego.org/db"
	lmail "lemmego.org/mail"
	"lemmego.org/mail/mailtest"
	"lemmego.org/notify"
	bcastchan "lemmego.org/notify/channel/broadcast"
	dbchan "lemmego.org/notify/channel/database"
	"lemmego.org/notify/channel/database/sqlstore"
	mailchan "lemmego.org/notify/channel/mail"
	"lemmego.org/notify/notifytest"
	"lemmego.org/notify/provider"
)

// member is a model as the auth overlay writes one: a notifiable key, and an
// Email field the mail channel routes to with no MailAddress method.
type member struct {
	ID    string
	Name  string
	Email string
}

func (m *member) NotifiableKey() (string, string) { return "member", m.ID }

// welcome goes out on all three default channels.
type welcome struct{}

func (welcome) Via(notify.Notifiable) []string {
	return []string{dbchan.Name, bcastchan.Name, mailchan.Name}
}
func (welcome) NotificationType() string { return "welcome" }
func (welcome) ToDatabase(context.Context, notify.Notifiable) (any, error) {
	return map[string]string{"body": "hello"}, nil
}
func (welcome) BroadcastEvent() string { return "notification.created" }
func (welcome) ToBroadcast(context.Context, notify.Notifiable) (any, error) {
	return map[string]string{"type": "welcome"}, nil
}
func (welcome) ToMail(context.Context, notify.Notifiable) (lmail.Mailable, error) {
	return welcomeMail{}, nil
}

type welcomeMail struct{}

func (welcomeMail) Build(lmail.Context, lmail.Renderer) (*lmail.Message, error) {
	return &lmail.Message{Subject: "Welcome", Text: "Hello."}, nil
}

// mailerProvider registers a mailer over a recorder, as the mail provider
// registers one over its transport.
type mailerProvider struct{ recorder *mailtest.Recorder }

func (p mailerProvider) Provide(a *app.ProviderContext) error {
	return a.Register(lmail.New(p.recorder, lmail.NewRenderer("."), lmail.Address{Email: "hello@example.com"}))
}
func (mailerProvider) Provides() []app.Key { return []app.Key{app.KeyOf[*lmail.Mailer]()} }

func defaultsApp(t *testing.T, recorder *mailtest.Recorder, notifier *provider.Provider) *apptest.App {
	t.Helper()
	// The notify provider is listed first: its needs order it after the
	// connector, the mailer and the hub it builds its channels over.
	return apptest.New(t,
		apptest.WithEnv(map[string]string{"DB_CONNECTION": "sqlite", "DB_DRIVER": "sqlite", "DB_URL": "", "DB_DATABASE": "./storage/unused.sqlite"}),
		apptest.WithScratchSQLite(),
		apptest.WithProviders(notifier, &ormconnector.Provider{}, mailerProvider{recorder},
			&bprovider.Provider{Configure: func(s *bprovider.Settings, _ *app.ConfigContext) { s.AllowedOrigins = []string{"https://example.com"} }}),
	)
}

// &Provider{} builds the database channel and its inbox over the
// application's connection, the broadcast channel over its hub and the mail
// channel over its mailer — sent inline, as there is no queue — and a model
// with an Email field is mailed with no adapter.
func TestAnEmptyProviderBuildsItsChannelsFromTheApplication(t *testing.T) {
	recorder := mailtest.NewRecorder()
	a := defaultsApp(t, recorder, &provider.Provider{})

	notifier, ok := provider.Get(a.App())
	if !ok {
		t.Fatal("no notifier")
	}
	if got := strings.Join(notifier.Channels(), ","); got != "broadcast,database,mail" {
		t.Fatalf("wired %s; want broadcast,database,mail", got)
	}
	inbox, ok := provider.Inbox(a.App())
	if !ok {
		t.Fatal("the default database channel registered no inbox")
	}
	conn := app.Get[db.Connection](a.App())
	for _, statement := range sqlstore.SchemaStatements(conn.Dialect(), sqlstore.DefaultTable) {
		if _, err := conn.SQLDB().Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	sent := broadcasttest.Fake(a)

	ada := &member{ID: "1", Name: "Ada", Email: "ada@example.com"}
	if err := notify.Send(a.Ctx(), ada, welcome{}); err != nil {
		t.Fatalf("sending: %v", err)
	}
	if unread, err := inbox.Unread(a.Ctx(), ada); err != nil || unread != 1 {
		t.Fatalf("unread = %d (%v), want the row the database channel wrote", unread, err)
	}
	broadcasts := sent.Broadcasts()
	if len(broadcasts) != 1 || broadcasts[0].Channel != "private-member.1" || broadcasts[0].Event.Name != "notification.created" {
		t.Fatalf("broadcast %+v; want notification.created on private-member.1", broadcasts)
	}
	if recorder.Count() != 1 {
		t.Fatalf("mailed %d messages, want 1, sent inline with no queue", recorder.Count())
	}
	if to := recorder.Last().To; len(to) != 1 || to[0].Email != "ada@example.com" || to[0].Name != "Ada" {
		t.Fatalf("mailed to %v; want Ada <ada@example.com> from the model's fields", to)
	}
}

// Channels set explicitly replace the defaults: nothing else is built, and
// no inbox is registered.
func TestExplicitChannelsReplaceTheDefaults(t *testing.T) {
	recorder := mailtest.NewRecorder()
	a := defaultsApp(t, recorder, &provider.Provider{Channels: []notify.Channel{notifytest.NewRecorder("sms")}})
	notifier, _ := provider.Get(a.App())
	if got := strings.Join(notifier.Channels(), ","); got != "sms" {
		t.Fatalf("wired %s; want only the channel given", got)
	}
	if _, ok := provider.Inbox(a.App()); ok {
		t.Fatal("an inbox was registered beside explicit channels")
	}
}
