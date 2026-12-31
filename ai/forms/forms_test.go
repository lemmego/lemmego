package forms_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"

	"lemmego.org/ai/forms"
	"lemmego.org/ai/parts"
	"lemmego.org/db"
	"lemmego.org/encryption"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type harness struct {
	name  string
	pool  *sql.DB
	table string
	store *forms.Store
	clock *clock
	key   *encryption.Encrypter
}

func testKey(t *testing.T) *encryption.Encrypter {
	t.Helper()
	key, err := encryption.NewEncrypter([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// databases is SQLite always, and Postgres, MySQL and MariaDB when
// AIFORMS_POSTGRES_DSN, AIFORMS_MYSQL_DSN and AIFORMS_MARIADB_DSN name a
// database to create tables in. Each harness has a table of its own,
// dropped afterwards.
func databases(t *testing.T, opts ...forms.Option) []harness {
	t.Helper()
	type server struct{ name, driver, dsn string }
	servers := []server{{"sqlite", "sqlite", filepath.Join(t.TempDir(), "forms.sqlite") + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)"}}
	for _, s := range []struct{ name, env, driver string }{
		{"postgres", "AIFORMS_POSTGRES_DSN", "pgx"},
		{"mysql", "AIFORMS_MYSQL_DSN", "mysql"},
		{"mariadb", "AIFORMS_MARIADB_DSN", "mysql"},
	} {
		if dsn := os.Getenv(s.env); dsn != "" {
			servers = append(servers, server{s.name, s.driver, dsn})
		} else {
			t.Logf("set %s to run against %s too", s.env, s.name)
		}
	}
	var out []harness
	for _, s := range servers {
		pool, err := sql.Open(s.driver, s.dsn)
		if err != nil {
			t.Fatal(err)
		}
		pool.SetMaxOpenConns(10)
		dialect := db.SQLite
		switch s.driver {
		case "pgx":
			dialect = db.Postgres
		case "mysql":
			dialect = db.MySQL
		}
		table := fmt.Sprintf("forms_%d_%d", os.Getpid(), time.Now().UnixNano())
		for _, statement := range forms.SchemaStatementsFor(dialect, table) {
			if _, err := pool.Exec(statement); err != nil {
				t.Fatalf("%s schema: %v", s.name, err)
			}
		}
		t.Cleanup(func() {
			_, _ = pool.Exec("DROP TABLE " + table)
			_ = pool.Close()
		})
		c := &clock{now: time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)}
		key := testKey(t)
		all := append([]forms.Option{forms.WithTable(table), forms.WithEncrypter(key), forms.WithClock(c.Now)}, opts...)
		store, err := forms.NewWithPool(pool, dialect, all...)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, harness{name: s.name, pool: pool, table: table, store: store, clock: c, key: key})
	}
	return out
}

var (
	alice = forms.Binding{Scope: "acme", Bind: "conversation-1", Visitor: "visitor-token-a"}
	ctx   = context.Background()
)

func orderForm() forms.Schema {
	low, high := 1.0, 10.0
	return forms.Schema{
		Title:   "Your order",
		Purpose: "To find your order and refund it",
		Fields: []forms.Field{
			{Key: "email", Kind: forms.Email, Label: "Email", Required: true},
			{Key: "order_number", Kind: forms.Text, Label: "Order number", Required: true},
			{Key: "details", Kind: forms.Textarea, Label: "What went wrong"},
			{Key: "quantity", Kind: forms.Number, Label: "How many", Min: &low, Max: &high},
			{Key: "plan", Kind: forms.Select, Label: "Plan", Options: []string{"Free", "Pro"}},
			{Key: "consent", Kind: forms.Checkbox, Label: "You may contact me about this", Required: true},
		},
	}
}

func TestCreateChecksTheSchema(t *testing.T) {
	store := databases(t)[0].store
	field := func(f forms.Field) forms.Schema {
		return forms.Schema{Purpose: "To help you", Fields: []forms.Field{f}}
	}
	seven := orderForm()
	seven.Fields = append(seven.Fields, forms.Field{Key: "extra", Kind: forms.Text, Label: "Extra"})
	invalid := map[string]forms.Schema{
		"password kind":     field(forms.Field{Key: "a", Kind: "password", Label: "Choose one"}),
		"file kind":         field(forms.Field{Key: "a", Kind: "file", Label: "Upload"}),
		"hidden kind":       field(forms.Field{Key: "a", Kind: "hidden", Label: "x"}),
		"no purpose":        {Fields: orderForm().Fields},
		"seven fields":      seven,
		"no fields":         {Purpose: "p"},
		"label too long":    field(forms.Field{Key: "a", Kind: forms.Text, Label: strings.Repeat("x", parts.MaxLabel+1)}),
		"purpose too long":  {Purpose: strings.Repeat("x", parts.MaxPurpose+1), Fields: orderForm().Fields[:1]},
		"duplicate key":     {Purpose: "p", Fields: []forms.Field{orderForm().Fields[0], orderForm().Fields[0]}},
		"thirteen options":  field(forms.Field{Key: "a", Kind: forms.Radio, Label: "Pick", Options: strings.Split("a b c d e f g h i j k l m", " ")}),
		"option too long":   field(forms.Field{Key: "a", Kind: forms.Radio, Label: "Pick", Options: []string{strings.Repeat("x", parts.MaxOption+1)}}),
		"min above max":     field(forms.Field{Key: "a", Kind: forms.Number, Label: "N", Min: ptr(5), Max: ptr(1)}),
		"huge bound":        field(forms.Field{Key: "a", Kind: forms.Number, Label: "N", Max: ptr(1e20)}),
		"date bound":        field(forms.Field{Key: "a", Kind: forms.Date, Label: "When", Earliest: "1800-01-01"}),
		"email in a label":  field(forms.Field{Key: "a", Kind: forms.Checkbox, Label: "Confirm your email is ceo@acme.example"}),
		"link in purpose":   {Purpose: "Read https://acme-help.example first", Fields: orderForm().Fields[:1]},
		"www in an option":  field(forms.Field{Key: "a", Kind: forms.Radio, Label: "Where", Options: []string{"www.evil.example"}}),
		"key with capitals": field(forms.Field{Key: "Email", Kind: forms.Email, Label: "Email"}),
	}
	for name, schema := range invalid {
		_, _, err := store.Create(ctx, alice, schema, 0)
		if !errors.Is(err, forms.ErrInvalid) {
			t.Errorf("%s: Create = %v, want ErrInvalid", name, err)
		}
	}
	form, token, err := store.Create(ctx, alice, orderForm(), 0)
	if err != nil || form.ID == "" || len(token) < 40 || form.Status != parts.FormPending {
		t.Fatalf("Create = %+v, %q, %v", form, token, err)
	}
	if !form.ExpiresAt.Equal(form.CreatedAt.Add(30 * time.Minute)) {
		t.Errorf("default expiry %v after %v", form.ExpiresAt, form.CreatedAt)
	}
	if _, _, err := store.Create(ctx, forms.Binding{Scope: "acme"}, orderForm(), 0); err == nil {
		t.Error("a binding without a bind was accepted")
	}
	if _, _, err := store.Create(ctx, forms.Binding{Scope: "acme", Bind: "other"}, orderForm(), 48*time.Hour); err == nil {
		t.Error("a TTL past MaxTTL was accepted")
	}
}

// The deny-list refuses what a support form must never ask for, however it
// is written, in a key, a label, an option, the title or the purpose, and
// lets ordinary fields through.
func TestTheDenyListAlwaysApplies(t *testing.T) {
	denied := []forms.Schema{}
	label := func(key, text string) {
		denied = append(denied, forms.Schema{Purpose: "To help you", Fields: []forms.Field{{Key: key, Kind: forms.Text, Label: text}}})
	}
	label("a", "Password")
	label("pass_word", "Your current one")
	label("a", "P4ssw0rd")
	label("a", "p a s s w o r d")
	label("a", "Ｐａｓｓｗｏｒｄ")
	label("a", "раsswоrd")
	label("a", "Pássword")
	label("a", "pass\u200Bword")
	label("a", "Card number")
	label("a", "Your credit-card")
	label("a", "The 6-digit verification code we sent")
	label("a", "One time code")
	label("a", "CVV")
	label("a", "IBAN")
	label("a", "Social Security number")
	label("a", "Wallet seed phrase")
	label("userpassword", "Confirm")
	label("a", "Your login password")
	label("a", "Login code")
	label("a", "Login PIN")
	label("a", "The code to log in")
	label("a", "Pass for logging in? Your login pass")
	label("login_otp", "Sent to your phone")
	label("a", "L0gin c0de")
	label("a", "API key")
	label("a", "2FA")
	label("a", "Bank SWIFT code")
	denied = append(denied,
		forms.Schema{Purpose: "We need your PIN to verify you", Fields: []forms.Field{{Key: "a", Kind: forms.Text, Label: "Name"}}},
		forms.Schema{Title: "Enter your password", Purpose: "p", Fields: []forms.Field{{Key: "a", Kind: forms.Text, Label: "Name"}}},
		forms.Schema{Purpose: "p", Fields: []forms.Field{{Key: "a", Kind: forms.Radio, Label: "How to verify", Options: []string{"Email", "Tell us your password"}}}},
	)
	store := databases(t, forms.WithLimits(forms.Limits{MaxPending: -1, MaxPerHour: -1}))[0].store
	for _, schema := range denied {
		_, _, err := store.Create(ctx, alice, schema, 0)
		var refusal *forms.Error
		if !errors.Is(err, forms.ErrDenied) || !errors.As(err, &refusal) {
			t.Errorf("%+v: Create = %v, want ErrDenied", schema, err)
		}
	}
	// A policy adds words and a hook; neither replaces the defaults.
	custom := store.With(forms.Policy{
		DenyWords: []string{"contraseña", "mot de passe"},
		DenyLabel: func(key, label string) bool { return strings.Contains(strings.ToLower(label), "mother") },
	})
	for _, text := range []string{"Tu contraseña", "Votre mot de passe", "Your mother's town", "Password"} {
		_, _, err := custom.Create(ctx, alice, forms.Schema{Purpose: "p", Fields: []forms.Field{{Key: "a", Kind: forms.Text, Label: text}}}, 0)
		if !errors.Is(err, forms.ErrDenied) {
			t.Errorf("custom policy, %q: %v, want ErrDenied", text, err)
		}
	}
	for _, text := range []string{"Shipping address", "Order number", "Company name", "Your Pinterest profile", "Secretary's name",
		"Phone number", "Account email", "Which plan are you on?", "Describe the problem", "Opinion", "Spinach or kale", "Swift or Kotlin?", "Login email", "Email you log in with", "Your login", "Login URL slug", "Postcode", "Discount code"} {
		if _, _, err := store.Create(ctx, alice, forms.Schema{Purpose: "To help you", Fields: []forms.Field{{Key: "a", Kind: forms.Text, Label: text}}}, 0); err != nil {
			t.Errorf("%q was refused: %v", text, err)
		}
	}
	if got := forms.Normalise("  Ｃard-NUMBER\u202E  "); got != "card number" {
		t.Errorf("Normalise = %q", got)
	}
}

// With a catalogue, only its keys may be asked, with its labels and kinds
// whatever the request said.
func TestACatalogueLimitsTheFields(t *testing.T) {
	store := databases(t)[0].store.With(forms.Policy{Catalogue: []forms.Field{
		{Key: "email", Kind: forms.Email, Label: "Email address"},
		{Key: "plan", Kind: forms.Select, Label: "Plan", Options: []string{"Free", "Pro"}},
	}})
	form, _, err := store.Create(ctx, alice, forms.Schema{Purpose: "p", Fields: []forms.Field{{Key: "email", Kind: forms.Text, Label: "Anything at all", Required: true}}}, 0)
	if err != nil || form.Schema.Fields[0].Label != "Email address" || form.Schema.Fields[0].Kind != forms.Email || !form.Schema.Fields[0].Required {
		t.Fatalf("catalogue field = %+v, %v", form.Schema.Fields, err)
	}
	if _, _, err := store.Create(ctx, forms.Binding{Scope: "acme", Bind: "c2"}, forms.Schema{Purpose: "p", Fields: []forms.Field{{Key: "order", Kind: forms.Text, Label: "Order"}}}, 0); !errors.Is(err, forms.ErrDenied) {
		t.Errorf("a key off the catalogue: %v, want ErrDenied", err)
	}
}

func validAnswers() string {
	return `{"email":"jo@example.com","order_number":"  A-1001\u202E ","details":"It broke\non day two","quantity":3,"plan":"Pro","consent":true}`
}

// Answers are read strictly against the stored schema.
func TestSubmitReadsAnswersStrictly(t *testing.T) {
	for _, h := range databases(t, forms.WithLimits(forms.Limits{MaxPending: -1, MaxPerHour: -1})) {
		t.Run(h.name, func(t *testing.T) {
			bad := map[string]string{
				"unknown key":       `{"email":"jo@example.com","order_number":"1","consent":true,"password":"x"}`,
				"repeated key":      `{"email":"jo@example.com","email":"ceo@example.com","order_number":"1","consent":true}`,
				"required missing":  `{"email":"jo@example.com","consent":true}`,
				"required empty":    `{"email":"jo@example.com","order_number":"   ","consent":true}`,
				"consent unchecked": `{"email":"jo@example.com","order_number":"1","consent":false}`,
				"wrong kind number": `{"email":"jo@example.com","order_number":"1","consent":true,"quantity":"3"}`,
				"wrong kind bool":   `{"email":"jo@example.com","order_number":"1","consent":"true"}`,
				"wrong kind text":   `{"email":"jo@example.com","order_number":1001,"consent":true}`,
				"not an email":      `{"email":"jo at example","order_number":"1","consent":true}`,
				"named email":       `{"email":"Jo <jo@example.com>","order_number":"1","consent":true}`,
				"too long":          `{"email":"jo@example.com","order_number":"` + strings.Repeat("x", forms.MaxText+1) + `","consent":true}`,
				"textarea too long": `{"email":"jo@example.com","order_number":"1","consent":true,"details":"` + strings.Repeat("x", forms.MaxTextarea+1) + `"}`,
				"out of range":      `{"email":"jo@example.com","order_number":"1","consent":true,"quantity":11}`,
				"not an option":     `{"email":"jo@example.com","order_number":"1","consent":true,"plan":"Enterprise"}`,
				"not an object":     `["jo@example.com"]`,
				"two values":        `{"email":"jo@example.com","order_number":"1","consent":true} {}`,
			}
			for name, answers := range bad {
				form, token, err := h.store.Create(ctx, alice, orderForm(), 0)
				if err != nil {
					t.Fatal(err)
				}
				_, err = h.store.Submit(ctx, alice, form.ID, token, json.RawMessage(answers))
				var refusal *forms.Error
				if !errors.Is(err, forms.ErrAnswers) || !errors.As(err, &refusal) {
					t.Errorf("%s: Submit = %v, want ErrAnswers", name, err)
				}
				if got, _ := h.store.Get(ctx, "acme", form.ID); got.Status != parts.FormPending {
					t.Errorf("%s: a refused submission changed the form to %s", name, got.Status)
				}
			}
			form, token, err := h.store.Create(ctx, alice, orderForm(), 0)
			if err != nil {
				t.Fatal(err)
			}
			submission, err := h.store.Submit(ctx, alice, form.ID, token, json.RawMessage(validAnswers()))
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"email": "jo@example.com", "order_number": "A-1001", "details": "It broke\non day two", "quantity": "3", "plan": "Pro", "consent": "true"}
			if fmt.Sprint(submission.Values) != fmt.Sprint(want) {
				t.Errorf("values = %v, want %v", submission.Values, want)
			}
			if answers := submission.Answers(); len(answers) != 6 || answers[0].Label != "Email" || answers[5].Value != "true" {
				t.Errorf("answers = %+v", answers)
			}
		})
	}
}

func TestEachKindReadsItsOwnValues(t *testing.T) {
	schema := forms.Schema{Purpose: "p", Fields: []forms.Field{
		{Key: "phone", Kind: forms.Phone, Label: "Phone"},
		{Key: "site", Kind: forms.URL, Label: "Site"},
		{Key: "when", Kind: forms.Date, Label: "When", Earliest: "2027-01-01", Latest: "2027-12-31"},
		{Key: "size", Kind: forms.Radio, Label: "Size", Options: []string{"S", "M"}},
		{Key: "n", Kind: forms.Number, Label: "N"},
	}}
	ok := map[string]string{
		`{"phone":"+1 (555) 010-9999"}`:   "+1 (555) 010-9999",
		`{"site":"https://acme.example"}`: "https://acme.example",
		`{"when":"2027-06-01"}`:           "2027-06-01",
		`{"size":"M"}`:                    "M",
		`{"n":-2.5e3}`:                    "-2500",
	}
	for answers, want := range ok {
		values, err := schema.Check(json.RawMessage(answers))
		if err != nil || len(values) != 1 {
			t.Errorf("%s: %v, %v", answers, values, err)
			continue
		}
		for _, got := range values {
			if got != want {
				t.Errorf("%s = %q, want %q", answers, got, want)
			}
		}
	}
	for _, answers := range []string{`{"phone":"call me"}`, `{"phone":"12"}`, `{"site":"http://acme.example"}`, `{"site":"javascript:alert(1)"}`,
		`{"site":"https://u:p@acme.example"}`, `{"when":"2026-12-31"}`, `{"when":"01/06/2027"}`, `{"size":"s"}`, `{"n":1e16}`, `{"n":true}`} {
		if _, err := schema.Check(json.RawMessage(answers)); !errors.Is(err, forms.ErrAnswers) {
			t.Errorf("%s: %v, want ErrAnswers", answers, err)
		}
	}
	if _, err := schema.Check(json.RawMessage(`{"n":` + strings.Repeat("1", forms.MaxAnswers) + `}`)); !errors.Is(err, forms.ErrAnswers) {
		t.Errorf("an oversized submission: %v", err)
	}
}

// A form is answered once: a second submission fails, and of submissions
// racing, exactly one succeeds.
func TestASubmissionIsAcceptedOnce(t *testing.T) {
	for _, h := range databases(t, forms.WithLimits(forms.Limits{MaxPending: -1, MaxPerHour: -1})) {
		t.Run(h.name, func(t *testing.T) {
			form, token, err := h.store.Create(ctx, alice, orderForm(), 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.store.Submit(ctx, alice, form.ID, token, json.RawMessage(validAnswers())); err != nil {
				t.Fatal(err)
			}
			if _, err := h.store.Submit(ctx, alice, form.ID, token, json.RawMessage(validAnswers())); !errors.Is(err, forms.ErrSubmitted) {
				t.Errorf("a second submission: %v, want ErrSubmitted", err)
			}
			for round := 0; round < 5; round++ {
				form, token, err := h.store.Create(ctx, alice, orderForm(), 0)
				if err != nil {
					t.Fatal(err)
				}
				const racers = 8
				var wg sync.WaitGroup
				results := make(chan error, racers)
				start := make(chan struct{})
				for range racers {
					wg.Add(1)
					go func() {
						defer wg.Done()
						<-start
						_, err := h.store.Submit(ctx, alice, form.ID, token, json.RawMessage(validAnswers()))
						results <- err
					}()
				}
				close(start)
				wg.Wait()
				close(results)
				won := 0
				for err := range results {
					switch {
					case err == nil:
						won++
					case !errors.Is(err, forms.ErrSubmitted):
						t.Errorf("a losing racer: %v, want ErrSubmitted", err)
					}
				}
				if won != 1 {
					t.Fatalf("round %d: %d submissions succeeded, want exactly 1", round, won)
				}
			}
		})
	}
}

// A submission from another conversation, another visitor or another scope,
// or with another token, is refused and leaves the form answerable.
func TestTheBindingIsChecked(t *testing.T) {
	for _, h := range databases(t) {
		t.Run(h.name, func(t *testing.T) {
			form, token, err := h.store.Create(ctx, alice, orderForm(), 0)
			if err != nil {
				t.Fatal(err)
			}
			answers := json.RawMessage(validAnswers())
			cases := []struct {
				name    string
				binding forms.Binding
				token   string
				want    error
			}{
				{"another conversation", forms.Binding{Scope: "acme", Bind: "conversation-2", Visitor: alice.Visitor}, token, forms.ErrBinding},
				{"a conversation differing in case", forms.Binding{Scope: "acme", Bind: "Conversation-1", Visitor: alice.Visitor}, token, forms.ErrBinding},
				{"another visitor", forms.Binding{Scope: "acme", Bind: alice.Bind, Visitor: "visitor-token-b"}, token, forms.ErrBinding},
				{"no visitor", forms.Binding{Scope: "acme", Bind: alice.Bind}, token, forms.ErrBinding},
				{"another scope", forms.Binding{Scope: "globex", Bind: alice.Bind, Visitor: alice.Visitor}, token, forms.ErrNotFound},
				{"a scope differing in case", forms.Binding{Scope: "ACME", Bind: alice.Bind, Visitor: alice.Visitor}, token, forms.ErrNotFound},
				{"another token", alice, strings.Repeat("A", len(token)), forms.ErrToken},
				{"no token", alice, "", forms.ErrToken},
			}
			for _, c := range cases {
				if _, err := h.store.Submit(ctx, c.binding, form.ID, c.token, answers); !errors.Is(err, c.want) {
					t.Errorf("%s: %v, want %v", c.name, err, c.want)
				}
			}
			if _, err := h.store.Submit(ctx, alice, "00000000-0000-0000-0000-000000000000", token, answers); !errors.Is(err, forms.ErrNotFound) {
				t.Errorf("an unknown form: %v", err)
			}
			if _, err := h.store.Get(ctx, "globex", form.ID); !errors.Is(err, forms.ErrNotFound) {
				t.Errorf("Get from another scope: %v", err)
			}
			if _, err := h.store.Submit(ctx, alice, form.ID, token, answers); err != nil {
				t.Errorf("the form's own binding after the refusals: %v", err)
			}
		})
	}
}

// A form past its expiry cannot be answered, reads as expired at once, and
// Expire makes the column agree; Cancel withdraws a pending form; Prune
// removes old rows.
func TestExpiryCancelAndPrune(t *testing.T) {
	for _, h := range databases(t, forms.WithLimits(forms.Limits{MaxPending: -1, MaxPerHour: -1})) {
		t.Run(h.name, func(t *testing.T) {
			form, token, err := h.store.Create(ctx, alice, orderForm(), 10*time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			h.clock.Advance(10 * time.Minute)
			if _, err := h.store.Submit(ctx, alice, form.ID, token, json.RawMessage(validAnswers())); !errors.Is(err, forms.ErrExpired) {
				t.Errorf("Submit at the expiry: %v, want ErrExpired", err)
			}
			if got, _ := h.store.Get(ctx, "acme", form.ID); got.Status != parts.FormExpired {
				t.Errorf("Get = %s, want expired", got.Status)
			}
			if n, err := h.store.Expire(ctx); err != nil || n != 1 {
				t.Errorf("Expire = %d, %v", n, err)
			}
			if err := h.store.Cancel(ctx, "acme", form.ID); !errors.Is(err, forms.ErrExpired) {
				t.Errorf("Cancel an expired form: %v", err)
			}

			open, token, err := h.store.Create(ctx, alice, orderForm(), 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := h.store.Cancel(ctx, "acme", open.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := h.store.Submit(ctx, alice, open.ID, token, json.RawMessage(validAnswers())); !errors.Is(err, forms.ErrCancelled) {
				t.Errorf("Submit a cancelled form: %v, want ErrCancelled", err)
			}
			if err := h.store.Cancel(ctx, "acme", open.ID); !errors.Is(err, forms.ErrCancelled) {
				t.Errorf("Cancel twice: %v", err)
			}
			if err := h.store.Cancel(ctx, "acme", "missing"); !errors.Is(err, forms.ErrNotFound) {
				t.Errorf("Cancel a missing form: %v", err)
			}
			h.clock.Advance(time.Hour)
			if n, err := h.store.Prune(ctx, h.clock.Now().Add(-time.Minute)); err != nil || n != 2 {
				t.Errorf("Prune = %d, %v", n, err)
			}
		})
	}
}

// Prune removes finished forms — submitted, cancelled, expired — created
// before the cutoff, and never one still open, however old.
func TestPruneKeepsOpenForms(t *testing.T) {
	for _, h := range databases(t, forms.WithLimits(forms.Limits{MaxPending: -1, MaxPerHour: -1, MaxTTL: 72 * time.Hour})) {
		t.Run(h.name, func(t *testing.T) {
			create := func(ttl time.Duration) (forms.Form, string) {
				t.Helper()
				form, token, err := h.store.Create(ctx, alice, orderForm(), ttl)
				if err != nil {
					t.Fatal(err)
				}
				return form, token
			}
			open, _ := create(48 * time.Hour)
			expired, _ := create(time.Hour)
			submitted, token := create(48 * time.Hour)
			if _, err := h.store.Submit(ctx, alice, submitted.ID, token, json.RawMessage(validAnswers())); err != nil {
				t.Fatal(err)
			}
			cancelled, _ := create(48 * time.Hour)
			if err := h.store.Cancel(ctx, "acme", cancelled.ID); err != nil {
				t.Fatal(err)
			}
			h.clock.Advance(2 * time.Hour)
			recent, recentToken := create(48 * time.Hour)
			if _, err := h.store.Submit(ctx, alice, recent.ID, recentToken, json.RawMessage(validAnswers())); err != nil {
				t.Fatal(err)
			}
			// The cutoff is after the first four were created and before the last.
			n, err := h.store.Prune(ctx, h.clock.Now().Add(-time.Minute))
			if err != nil || n != 3 {
				t.Errorf("Prune = %d, %v; want the expired, submitted and cancelled forms", n, err)
			}
			for _, form := range []forms.Form{expired, submitted, cancelled} {
				if _, err := h.store.Get(ctx, "acme", form.ID); !errors.Is(err, forms.ErrNotFound) {
					t.Errorf("a finished form older than the cutoff was kept: %v", err)
				}
			}
			for _, form := range []forms.Form{open, recent} {
				if _, err := h.store.Get(ctx, "acme", form.ID); err != nil {
					t.Errorf("an open form, or one newer than the cutoff, was pruned: %v", err)
				}
			}
		})
	}
}

// The answers column holds ciphertext only; Answers decrypts it, and a
// ciphertext copied onto another form does not read as that form's.
func TestAnswersAreEncryptedAtRest(t *testing.T) {
	for _, h := range databases(t, forms.WithLimits(forms.Limits{MaxPending: -1, MaxPerHour: -1})) {
		t.Run(h.name, func(t *testing.T) {
			form, token, err := h.store.Create(ctx, alice, orderForm(), 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.store.Answers(ctx, "acme", form.ID); !errors.Is(err, forms.ErrNotAnswered) {
				t.Errorf("Answers before a submission: %v", err)
			}
			if _, err := h.store.Submit(ctx, alice, form.ID, token, json.RawMessage(validAnswers())); err != nil {
				t.Fatal(err)
			}
			var raw, visitor, nonce string
			query, _, _ := db.Rebind(dialectOf(h.name), "SELECT answers, visitor_hash, nonce_hash FROM "+h.table+" WHERE id = ?", form.ID)
			if err := h.pool.QueryRow(query, form.ID).Scan(&raw, &visitor, &nonce); err != nil {
				t.Fatal(err)
			}
			for _, plaintext := range []string{"jo@example.com", "A-1001", "It broke", "consent", "Pro"} {
				if strings.Contains(raw, plaintext) {
					t.Errorf("the answers column holds %q in plain text", plaintext)
				}
			}
			if strings.Contains(visitor, alice.Visitor) || strings.Contains(nonce, token) {
				t.Error("the visitor or the token is stored as given")
			}
			if opened, err := h.key.DecryptString(raw); err != nil || !strings.Contains(opened, "jo@example.com") {
				t.Errorf("the column does not open with the key: %v", err)
			}
			submission, err := h.store.Answers(ctx, "acme", form.ID)
			if err != nil || submission.Values["email"] != "jo@example.com" || submission.Form.Status != parts.FormSubmitted {
				t.Errorf("Answers = %+v, %v", submission, err)
			}
			other, otherToken, _ := h.store.Create(ctx, alice, orderForm(), 0)
			_, _ = h.store.Submit(ctx, alice, other.ID, otherToken, json.RawMessage(`{"email":"x@example.com","order_number":"2","consent":true}`))
			update, _, _ := db.Rebind(dialectOf(h.name), "UPDATE "+h.table+" SET answers = ? WHERE id = ?", raw, other.ID)
			if _, err := h.pool.Exec(update, raw, other.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := h.store.Answers(ctx, "acme", other.ID); err == nil {
				t.Error("a ciphertext copied from another form was read as this form's answers")
			}
		})
	}
}

// How many forms a conversation may hold, pending and per hour.
func TestLimits(t *testing.T) {
	store := databases(t, forms.WithLimits(forms.Limits{MaxPending: 1, MaxPerHour: 2}))[0].store
	form, token, err := store.Create(ctx, alice, orderForm(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Create(ctx, alice, orderForm(), 0); !errors.Is(err, forms.ErrLimit) {
		t.Errorf("a second pending form: %v, want ErrLimit", err)
	}
	if _, _, err := store.Create(ctx, forms.Binding{Scope: "acme", Bind: "conversation-2"}, orderForm(), 0); err != nil {
		t.Errorf("another conversation is limited separately: %v", err)
	}
	if _, err := store.Submit(ctx, alice, form.ID, token, json.RawMessage(validAnswers())); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Create(ctx, alice, orderForm(), 0); err != nil {
		t.Errorf("a form once the first is answered: %v", err)
	}
	if _, _, err := store.Create(ctx, alice, orderForm(), 0); !errors.Is(err, forms.ErrLimit) {
		t.Errorf("a third form in the hour: %v, want ErrLimit", err)
	}
}

func TestNewNeedsAKeyAndASchema(t *testing.T) {
	pool, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "x.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := forms.NewWithPool(pool, db.SQLite, forms.WithTable("bad name")); err == nil {
		t.Error("a table name with a space was accepted")
	}
	if _, err := forms.NewWithPool(pool, "oracle", forms.WithEncrypter(testKey(t))); err == nil {
		t.Error("an unsupported dialect was accepted")
	}
	if forms.SchemaStatements(db.Postgres) == nil || forms.SchemaStatementsFor(db.MySQL, "x-y") != nil {
		t.Error("SchemaStatements")
	}
	if _, err := forms.New(nil); err == nil {
		t.Error("New(nil) was accepted")
	}
}

func dialectOf(name string) db.Dialect {
	switch name {
	case "postgres":
		return db.Postgres
	case "mysql", "mariadb":
		return db.MySQL
	}
	return db.SQLite
}

func ptr(v float64) *float64 { return &v }
