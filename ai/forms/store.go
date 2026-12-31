package forms

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"lemmego.org/ai/parts"
	"lemmego.org/db"
	"lemmego.org/encryption"
)

// DefaultTable is where forms live unless WithTable moves them.
const DefaultTable = "ai_forms"

var (
	// ErrNotFound means no form has that ID in that scope.
	ErrNotFound = errors.New("forms: no such form")
	// ErrBinding means the form was raised in another conversation, or for
	// another visitor, than the one answering it.
	ErrBinding = errors.New("forms: the form belongs to another conversation or visitor")
	// ErrToken means the submit token is not the form's.
	ErrToken = errors.New("forms: the submit token does not match")
	// ErrExpired means the form is past its expiry.
	ErrExpired = errors.New("forms: the form has expired")
	// ErrSubmitted means the form was already answered; a form is answered once.
	ErrSubmitted = errors.New("forms: the form was already answered")
	// ErrCancelled means the form was withdrawn.
	ErrCancelled = errors.New("forms: the form was cancelled")
	// ErrLimit means creating the form would pass one of the store's Limits.
	ErrLimit = errors.New("forms: too many forms")
	// ErrNotAnswered means Answers was asked for a form nobody answered.
	ErrNotAnswered = errors.New("forms: the form has no answers")
)

// Binding is who a form belongs to, all of it opaque to this package and
// taken by the application from authenticated state — never from a model's
// arguments or a request body it has not checked.
type Binding struct {
	// Scope is the tenant or workspace. Every read is scoped by it.
	Scope string
	// Bind is what the form was raised in: a conversation ID. A submission
	// must name the same one.
	Bind string
	// Visitor is the person asked: a visitor's channel token, a user ID.
	// Only its SHA-256 is stored. A submission must present the same value;
	// leave it empty when Bind alone proves who answers.
	Visitor string
}

// Limits bound how many forms a conversation may hold. A zero field takes
// its default; a negative one turns that limit off.
type Limits struct {
	// MaxPending is how many unanswered, unexpired forms one Bind may hold
	// at once. Default 1.
	MaxPending int
	// MaxPerHour is how many forms one Bind may be sent in an hour. Default 3.
	MaxPerHour int
	// TTL is how long a form stays open when Create is given no TTL.
	// Default 30 minutes.
	TTL time.Duration
	// MaxTTL is the longest TTL Create accepts. Default 24 hours.
	MaxTTL time.Duration
}

func (l Limits) withDefaults() Limits {
	if l.MaxPending == 0 {
		l.MaxPending = 1
	}
	if l.MaxPerHour == 0 {
		l.MaxPerHour = 3
	}
	if l.TTL <= 0 {
		l.TTL = 30 * time.Minute
	}
	if l.MaxTTL <= 0 {
		l.MaxTTL = 24 * time.Hour
	}
	return l
}

// Store keeps forms in the application's own database: MySQL (and MariaDB),
// Postgres or SQLite. Create the table from SchemaStatements in a migration.
type Store struct {
	pool      *sql.DB
	dialect   db.Dialect
	table     string
	encrypter *encryption.Encrypter
	policy    Policy
	limits    Limits
	now       func() time.Time
}

// Option configures a Store.
type Option func(*Store)

// WithTable keeps forms in another table.
func WithTable(name string) Option { return func(s *Store) { s.table = name } }

// WithEncrypter encrypts answers with e rather than with the application's
// key (APP_KEY), which is the default.
func WithEncrypter(e *encryption.Encrypter) Option { return func(s *Store) { s.encrypter = e } }

// WithPolicy sets the policy Create checks forms against. See Store.With
// for one policy per tenant.
func WithPolicy(p Policy) Option { return func(s *Store) { s.policy = p } }

// WithLimits sets the store's limits.
func WithLimits(l Limits) Option { return func(s *Store) { s.limits = l } }

// WithClock replaces time.Now, for tests.
func WithClock(now func() time.Time) Option { return func(s *Store) { s.now = now } }

// New is a store over the application's connection.
func New(conn db.Connection, opts ...Option) (*Store, error) {
	if conn == nil || conn.SQLDB() == nil {
		return nil, errors.New("ai/forms: New needs a connection; is a database connector registered?")
	}
	return NewWithPool(conn.SQLDB(), conn.Dialect(), opts...)
}

// NewWithPool is a store over a pool of a known dialect.
func NewWithPool(pool *sql.DB, dialect db.Dialect, opts ...Option) (*Store, error) {
	if pool == nil {
		return nil, errors.New("ai/forms: NewWithPool needs a pool")
	}
	s := &Store{pool: pool, dialect: dialect, table: DefaultTable, now: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if SchemaStatementsFor(s.dialect, s.table) == nil {
		return nil, fmt.Errorf("ai/forms: unsupported dialect %q or invalid table name %q", s.dialect, s.table)
	}
	if s.encrypter == nil {
		encrypter, err := appEncrypter()
		if err != nil {
			return nil, err
		}
		s.encrypter = encrypter
	}
	s.limits = s.limits.withDefaults()
	return s, nil
}

// appEncrypter is the application's encrypter, which panics without an
// APP_KEY; New reports that instead.
func appEncrypter() (e *encryption.Encrypter, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, err = nil, fmt.Errorf("ai/forms: answers are encrypted at rest and there is no key: set APP_KEY or pass WithEncrypter (%v)", r)
		}
	}()
	if e = encryption.Get(); e == nil {
		return nil, errors.New("ai/forms: answers are encrypted at rest and there is no key: set APP_KEY or pass WithEncrypter")
	}
	return e, nil
}

// With is a copy of the store checking forms against p — one policy per
// tenant, from its settings — sharing everything else.
func (s *Store) With(p Policy) *Store {
	copy := *s
	copy.policy = p
	return &copy
}

var bareIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,47}$`)

// SchemaStatements is the DDL for the default table in one dialect, shaped
// for migration.SQLFor:
//
//	var _ = migration.Add("20270101000000_create_ai_forms",
//		migration.SQLFor(forms.SchemaStatements),
//		migration.SQL("DROP TABLE ai_forms"),
//	)
func SchemaStatements(dialect db.Dialect) []string { return SchemaStatementsFor(dialect, DefaultTable) }

// SchemaStatementsFor is the DDL for a table of another name, or nil for an
// unsupported dialect or a name that is not a bare identifier of at most 48
// characters.
//
// Times are Unix milliseconds in a BIGINT, which every database and driver
// reads back alike. On MySQL the identifiers compare as bytes, so a scope or
// binding differing only in case is a different one. answers is base64 of
// AES-GCM ciphertext and never holds the plaintext.
func SchemaStatementsFor(dialect db.Dialect, table string) []string {
	if table == "" {
		table = DefaultTable
	}
	if !bareIdentifier.MatchString(table) {
		return nil
	}
	var create string
	switch dialect {
	case db.MySQL:
		create = `CREATE TABLE %s (
    id           CHAR(36)     COLLATE utf8mb4_bin NOT NULL PRIMARY KEY,
    scope        VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
    bind         VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
    visitor_hash CHAR(64)     NOT NULL,
    form_schema  TEXT         NOT NULL,
    status       VARCHAR(16)  NOT NULL,
    nonce_hash   CHAR(64)     NOT NULL,
    answers      MEDIUMTEXT   NULL,
    created_at   BIGINT       NOT NULL,
    expires_at   BIGINT       NOT NULL,
    submitted_at BIGINT       NULL
)`
	case db.Postgres:
		create = `CREATE TABLE %s (
    id           CHAR(36)     NOT NULL PRIMARY KEY,
    scope        VARCHAR(191) NOT NULL,
    bind         VARCHAR(191) NOT NULL,
    visitor_hash CHAR(64)     NOT NULL,
    form_schema  TEXT         NOT NULL,
    status       VARCHAR(16)  NOT NULL,
    nonce_hash   CHAR(64)     NOT NULL,
    answers      TEXT         NULL,
    created_at   BIGINT       NOT NULL,
    expires_at   BIGINT       NOT NULL,
    submitted_at BIGINT       NULL
)`
	case db.SQLite:
		create = `CREATE TABLE %s (
    id           TEXT    NOT NULL PRIMARY KEY,
    scope        TEXT    NOT NULL,
    bind         TEXT    NOT NULL,
    visitor_hash TEXT    NOT NULL,
    form_schema  TEXT    NOT NULL,
    status       TEXT    NOT NULL,
    nonce_hash   TEXT    NOT NULL,
    answers      TEXT    NULL,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    submitted_at INTEGER NULL
)`
	default:
		return nil
	}
	q := quote(dialect, table)
	return []string{
		fmt.Sprintf(create, q),
		fmt.Sprintf("CREATE INDEX %s ON %s (scope, bind, created_at)", quote(dialect, table+"_bind_idx"), q),
		fmt.Sprintf("CREATE INDEX %s ON %s (status, expires_at)", quote(dialect, table+"_status_idx"), q),
	}
}

func quote(dialect db.Dialect, name string) string {
	if dialect == db.MySQL {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

// Form is a stored form, without its answers.
type Form struct {
	ID          string
	Scope       string
	Bind        string
	Schema      Schema
	Status      parts.FormStatus
	CreatedAt   time.Time
	ExpiresAt   time.Time
	SubmittedAt time.Time
}

// Part is the form as a reply shows it. Pass the submit token only to the
// person asked; with "", the part shows the form without letting anyone
// answer it — to a teammate, in a transcript.
func (f Form) Part(token string) parts.Form {
	return parts.Form{FormID: f.ID, Title: f.Schema.Title, Purpose: f.Schema.Purpose, Fields: f.Schema.Fields,
		Status: f.Status, ExpiresAt: f.ExpiresAt, Token: token}
}

// Submission is a form and its answers.
type Submission struct {
	Form   Form
	Values map[string]string
}

// Answer is one answered field, for display.
type Answer struct {
	Key   string
	Kind  Kind
	Label string
	Value string
}

// Answers lists the answered fields in the form's order, with their labels.
func (s Submission) Answers() []Answer {
	var out []Answer
	for _, field := range s.Form.Schema.Fields {
		if value, ok := s.Values[field.Key]; ok {
			out = append(out, Answer{Key: field.Key, Kind: field.Kind, Label: field.Label, Value: value})
		}
	}
	return out
}

func (s *Store) millis(at time.Time) int64 { return at.UnixMilli() }

func fromMillis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func (s *Store) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	query, args, err := db.Rebind(s.dialect, query, args...)
	if err != nil {
		return nil, err
	}
	return s.pool.ExecContext(ctx, query, args...)
}

func (s *Store) queryRow(ctx context.Context, query string, args ...any) (*sql.Row, error) {
	query, args, err := db.Rebind(s.dialect, query, args...)
	if err != nil {
		return nil, err
	}
	return s.pool.QueryRowContext(ctx, query, args...), nil
}

func (s *Store) t() string { return quote(s.dialect, s.table) }

func hash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// visitorHash is what is stored for a visitor: its SHA-256 under a label of
// this package's own, so the column cannot be matched against another
// table's hashes of the same value.
func visitorHash(visitor string) string { return hash("lemmego.ai.forms.visitor\x00" + visitor) }

func validBinding(b Binding) error {
	for name, value := range map[string]string{"scope": b.Scope, "bind": b.Bind} {
		if strings.TrimSpace(value) == "" || len(value) > 191 {
			return fmt.Errorf("ai/forms: the binding's %s must be 1 to 191 bytes", name)
		}
	}
	return nil
}

// Create stores a form after checking it against the store's policy, and
// returns it with its one-time submit token, which is stored only as a
// hash: put it in the part for the person asked, and nowhere else. A ttl of
// zero is the limits' default; one past MaxTTL is refused.
//
// A schema the policy refuses is an *Error wrapping ErrInvalid or
// ErrDenied; too many forms for the binding is ErrLimit.
func (s *Store) Create(ctx context.Context, b Binding, schema Schema, ttl time.Duration) (Form, string, error) {
	if err := validBinding(b); err != nil {
		return Form{}, "", err
	}
	if ttl == 0 {
		ttl = s.limits.TTL
	}
	if ttl < time.Minute || ttl > s.limits.MaxTTL {
		return Form{}, "", fmt.Errorf("ai/forms: a form stays open from one minute to %s, not %s", s.limits.MaxTTL, ttl)
	}
	checked, err := s.policy.Check(schema)
	if err != nil {
		return Form{}, "", err
	}
	now := s.now().UTC()
	if err := s.checkLimits(ctx, b, now); err != nil {
		return Form{}, "", err
	}
	encoded, err := json.Marshal(checked)
	if err != nil {
		return Form{}, "", err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return Form{}, "", err
	}
	token := base64.RawURLEncoding.EncodeToString(secret)
	form := Form{ID: uuid.NewString(), Scope: b.Scope, Bind: b.Bind, Schema: checked, Status: parts.FormPending,
		CreatedAt: time.UnixMilli(now.UnixMilli()).UTC(), ExpiresAt: time.UnixMilli(now.Add(ttl).UnixMilli()).UTC()}
	_, err = s.exec(ctx, "INSERT INTO "+s.t()+" (id, scope, bind, visitor_hash, form_schema, status, nonce_hash, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		form.ID, form.Scope, form.Bind, visitorHash(b.Visitor), string(encoded), string(parts.FormPending), hash(token), s.millis(form.CreatedAt), s.millis(form.ExpiresAt))
	if err != nil {
		return Form{}, "", fmt.Errorf("ai/forms: create: %w", err)
	}
	return form, token, nil
}

func (s *Store) checkLimits(ctx context.Context, b Binding, now time.Time) error {
	if s.limits.MaxPending > 0 {
		var pending int
		row, err := s.queryRow(ctx, "SELECT COUNT(*) FROM "+s.t()+" WHERE scope = ? AND bind = ? AND status = ? AND expires_at > ?",
			b.Scope, b.Bind, string(parts.FormPending), s.millis(now))
		if err != nil {
			return err
		}
		if err := row.Scan(&pending); err != nil {
			return fmt.Errorf("ai/forms: count pending forms: %w", err)
		}
		if pending >= s.limits.MaxPending {
			return fmt.Errorf("%w: %d form(s) already wait for an answer here", ErrLimit, pending)
		}
	}
	if s.limits.MaxPerHour > 0 {
		var recent int
		row, err := s.queryRow(ctx, "SELECT COUNT(*) FROM "+s.t()+" WHERE scope = ? AND bind = ? AND created_at > ?",
			b.Scope, b.Bind, s.millis(now.Add(-time.Hour)))
		if err != nil {
			return err
		}
		if err := row.Scan(&recent); err != nil {
			return fmt.Errorf("ai/forms: count recent forms: %w", err)
		}
		if recent >= s.limits.MaxPerHour {
			return fmt.Errorf("%w: %d forms were sent here in the last hour", ErrLimit, recent)
		}
	}
	return nil
}

const columns = "id, scope, bind, visitor_hash, form_schema, status, nonce_hash, answers, created_at, expires_at, submitted_at"

type row struct {
	form        Form
	visitorHash string
	nonceHash   string
	answers     sql.NullString
}

func (s *Store) load(ctx context.Context, scope, id string) (row, error) {
	var r row
	if strings.TrimSpace(scope) == "" || strings.TrimSpace(id) == "" {
		return r, ErrNotFound
	}
	query, err := s.queryRow(ctx, "SELECT "+columns+" FROM "+s.t()+" WHERE id = ? AND scope = ?", id, scope)
	if err != nil {
		return r, err
	}
	var schema, status string
	var created, expires int64
	var submitted sql.NullInt64
	err = query.Scan(&r.form.ID, &r.form.Scope, &r.form.Bind, &r.visitorHash, &schema, &status, &r.nonceHash, &r.answers, &created, &expires, &submitted)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, fmt.Errorf("ai/forms: load: %w", err)
	}
	if err := json.Unmarshal([]byte(schema), &r.form.Schema); err != nil {
		return r, fmt.Errorf("ai/forms: decode schema: %w", err)
	}
	r.form.Status = parts.FormStatus(status)
	r.form.CreatedAt, r.form.ExpiresAt = fromMillis(created), fromMillis(expires)
	if submitted.Valid {
		r.form.SubmittedAt = fromMillis(submitted.Int64)
	}
	// A pending form past its expiry is expired, whether or not Expire has
	// run since.
	if r.form.Status == parts.FormPending && !s.now().Before(r.form.ExpiresAt) {
		r.form.Status = parts.FormExpired
	}
	return r, nil
}

// Get reads a form for display, without its answers.
func (s *Store) Get(ctx context.Context, scope, id string) (Form, error) {
	r, err := s.load(ctx, scope, id)
	return r.form, err
}

// Submit answers a form once. The binding must be the one the form was
// created with — the same scope, bind and visitor — and the token the one
// Create returned. The answers are read strictly against the stored
// schema (Schema.Check), encrypted, and written in a single statement that
// changes the form only while it is still pending and unexpired, so of two
// submissions racing, exactly one succeeds and the other gets ErrSubmitted.
//
// It checks, in order: the form exists in the scope (ErrNotFound), the bind
// and visitor (ErrBinding), the token (ErrToken), the status (ErrSubmitted,
// ErrCancelled, ErrExpired), then the answers (*Error wrapping ErrAnswers).
func (s *Store) Submit(ctx context.Context, b Binding, id, token string, answers json.RawMessage) (Submission, error) {
	r, err := s.load(ctx, b.Scope, id)
	if err != nil {
		return Submission{}, err
	}
	bindOK := subtle.ConstantTimeCompare([]byte(r.form.Bind), []byte(b.Bind)) == 1
	visitorOK := subtle.ConstantTimeCompare([]byte(r.visitorHash), []byte(visitorHash(b.Visitor))) == 1
	if !bindOK || !visitorOK {
		return Submission{}, ErrBinding
	}
	if token == "" || subtle.ConstantTimeCompare([]byte(r.nonceHash), []byte(hash(token))) != 1 {
		return Submission{}, ErrToken
	}
	if err := statusError(r.form.Status); err != nil {
		return Submission{}, err
	}
	values, err := r.form.Schema.Check(answers)
	if err != nil {
		return Submission{}, err
	}
	sealed, err := s.seal(r.form.ID, values)
	if err != nil {
		return Submission{}, err
	}
	now := s.now().UTC()
	result, err := s.exec(ctx, "UPDATE "+s.t()+" SET status = ?, answers = ?, submitted_at = ? WHERE id = ? AND scope = ? AND status = ? AND expires_at > ? AND nonce_hash = ?",
		string(parts.FormSubmitted), sealed, s.millis(now), r.form.ID, r.form.Scope, string(parts.FormPending), s.millis(now), r.nonceHash)
	if err != nil {
		return Submission{}, fmt.Errorf("ai/forms: submit: %w", err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		if err != nil {
			return Submission{}, fmt.Errorf("ai/forms: submit: %w", err)
		}
		// Another submission, a cancellation or the clock won: say which.
		again, err := s.load(ctx, b.Scope, id)
		if err != nil {
			return Submission{}, err
		}
		if err := statusError(again.form.Status); err != nil {
			return Submission{}, err
		}
		return Submission{}, ErrSubmitted
	}
	r.form.Status, r.form.SubmittedAt = parts.FormSubmitted, time.UnixMilli(now.UnixMilli()).UTC()
	return Submission{Form: r.form, Values: values}, nil
}

func statusError(status parts.FormStatus) error {
	switch status {
	case parts.FormPending:
		return nil
	case parts.FormSubmitted:
		return ErrSubmitted
	case parts.FormCancelled:
		return ErrCancelled
	default:
		return ErrExpired
	}
}

// sealed is what the answers column holds, before encryption: the form's
// ID beside the values, so a ciphertext copied onto another row does not
// read as that row's answers.
type sealed struct {
	Form   string            `json:"form"`
	Values map[string]string `json:"values"`
}

func (s *Store) seal(id string, values map[string]string) (string, error) {
	plain, err := json.Marshal(sealed{Form: id, Values: values})
	if err != nil {
		return "", err
	}
	return s.encrypter.EncryptString(string(plain))
}

// Answers reads a submitted form's answers, decrypted. It is for the
// application's authorised readers — a teammate's inbox, the agent's next
// turn — and the caller decides who those are; the visitor binding is not
// checked here.
func (s *Store) Answers(ctx context.Context, scope, id string) (Submission, error) {
	r, err := s.load(ctx, scope, id)
	if err != nil {
		return Submission{}, err
	}
	if r.form.Status != parts.FormSubmitted || !r.answers.Valid {
		return Submission{}, ErrNotAnswered
	}
	plain, err := s.encrypter.DecryptString(r.answers.String)
	if err != nil {
		return Submission{}, fmt.Errorf("ai/forms: decrypt answers: %w", err)
	}
	var opened sealed
	if err := json.Unmarshal([]byte(plain), &opened); err != nil || opened.Form != r.form.ID {
		return Submission{}, errors.New("ai/forms: the answers stored on this form belong to another")
	}
	return Submission{Form: r.form, Values: opened.Values}, nil
}

// Cancel withdraws a pending form, so it can no longer be answered. A form
// already answered, expired or cancelled is left as it is, and Cancel says
// which with its error.
func (s *Store) Cancel(ctx context.Context, scope, id string) error {
	result, err := s.exec(ctx, "UPDATE "+s.t()+" SET status = ? WHERE id = ? AND scope = ? AND status = ? AND expires_at > ?",
		string(parts.FormCancelled), id, scope, string(parts.FormPending), s.millis(s.now()))
	if err != nil {
		return fmt.Errorf("ai/forms: cancel: %w", err)
	}
	if changed, _ := result.RowsAffected(); changed == 1 {
		return nil
	}
	r, err := s.load(ctx, scope, id)
	if err != nil {
		return err
	}
	if err := statusError(r.form.Status); err != nil {
		return err
	}
	return ErrExpired
}

// Expire marks every pending form past its expiry as expired, and returns
// how many. A form reads as expired once its time is up whether or not this
// has run; running it on a schedule keeps the status column true for
// queries of the application's own.
func (s *Store) Expire(ctx context.Context) (int64, error) {
	result, err := s.exec(ctx, "UPDATE "+s.t()+" SET status = ? WHERE status = ? AND expires_at <= ?",
		string(parts.FormExpired), string(parts.FormPending), s.millis(s.now()))
	if err != nil {
		return 0, fmt.Errorf("ai/forms: expire: %w", err)
	}
	return result.RowsAffected()
}

// Prune deletes the finished forms created before cutoff — submitted,
// cancelled, or past their expiry — answers and all, and returns how many:
// answers are personal data, kept no longer than the application needs
// them. A form still open is never pruned, however old.
func (s *Store) Prune(ctx context.Context, cutoff time.Time) (int64, error) {
	result, err := s.exec(ctx, "DELETE FROM "+s.t()+" WHERE created_at < ? AND (status <> ? OR expires_at <= ?)",
		s.millis(cutoff), string(parts.FormPending), s.millis(s.now()))
	if err != nil {
		return 0, fmt.Errorf("ai/forms: prune: %w", err)
	}
	return result.RowsAffected()
}
