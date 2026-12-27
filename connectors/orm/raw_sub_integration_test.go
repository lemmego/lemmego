package ormconnector

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"lemmego.org/orm"
)

// A query built with orm.Model[T]() written into hand-written SQL with
// orm.Sub: rendered when the statement runs, on its connection or in its
// transaction, with its tenant, and its arguments numbered among the
// statement's — PostgreSQL's $N run on through it.

type RawSubAnswer struct {
	ID       int64 `orm:"primaryKey;autoIncrement"`
	TenantID string
	SurveyID int64
	Score    int
}

func (RawSubAnswer) TableName() string { return "rawsub_answers" }

// RawSubTenantAnswer is the same table, tenant-scoped.
type RawSubTenantAnswer struct {
	ID       int64  `orm:"primaryKey;autoIncrement"`
	TenantID string `orm:"tenantKey"`
	SurveyID int64
	Score    int
}

func (RawSubTenantAnswer) TableName() string { return "rawsub_answers" }

type rawSubSurveyRow struct {
	ID      int64
	Title   string
	Answers int64
}

type rawSubIDRow struct{ SurveyID int64 }

var rawSubDDL = map[string][]string{
	"sqlite": {`DROP TABLE IF EXISTS rawsub_answers`, `DROP TABLE IF EXISTS rawsub_surveys`,
		`CREATE TABLE rawsub_surveys (id INTEGER PRIMARY KEY, title TEXT NOT NULL)`,
		`CREATE TABLE rawsub_answers (id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id TEXT NOT NULL, survey_id INTEGER NOT NULL, score INTEGER NOT NULL)`},
	"postgres": {`DROP TABLE IF EXISTS rawsub_answers`, `DROP TABLE IF EXISTS rawsub_surveys`,
		`CREATE TABLE rawsub_surveys (id INTEGER PRIMARY KEY, title TEXT NOT NULL)`,
		`CREATE TABLE rawsub_answers (id SERIAL PRIMARY KEY, tenant_id TEXT NOT NULL, survey_id INTEGER NOT NULL, score INTEGER NOT NULL)`},
	"mysql": {`DROP TABLE IF EXISTS rawsub_answers`, `DROP TABLE IF EXISTS rawsub_surveys`,
		`CREATE TABLE rawsub_surveys (id INT PRIMARY KEY, title VARCHAR(100) NOT NULL) ENGINE=InnoDB`,
		`CREATE TABLE rawsub_answers (id INT AUTO_INCREMENT PRIMARY KEY, tenant_id VARCHAR(20) NOT NULL, survey_id INT NOT NULL, score INT NOT NULL) ENGINE=InnoDB`},
}

func TestIntegrationRawWithASubquery(t *testing.T) {
	for _, b := range ambientBackends {
		t.Run(b.name, func(t *testing.T) {
			db := openRawBackend(t, b)
			base := context.Background()
			for _, statement := range rawSubDDL[b.family] {
				if _, err := db.Exec(base, statement); err != nil {
					t.Fatalf("%s: %v", statement, err)
				}
			}
			if _, err := db.Exec(base, "INSERT INTO rawsub_surveys (id, title) VALUES (1, 'one'), (2, 'two'), (3, 'three'), (4, 'skipped')"); err != nil {
				t.Fatal(err)
			}
			// acme: survey 1 scored 1, 3, 5; survey 2 scored 4. globex: survey 3 scored 5.
			if _, err := db.Exec(base, "INSERT INTO rawsub_answers (tenant_id, survey_id, score) VALUES "+
				"('acme', 1, 1), ('acme', 1, 3), ('acme', 1, 5), ('acme', 2, 4), ('globex', 3, 5)"); err != nil {
				t.Fatal(err)
			}
			ctx := orm.WithConnection(base, db)

			// A LEFT JOIN to a subquery, with an argument before it, its
			// own, and one after it.
			const joined = `SELECT s.id, s.title, COUNT(x.id) AS answers
				FROM (SELECT id, title FROM rawsub_surveys WHERE title <> ?) s
				LEFT JOIN (?) x ON x.survey_id = s.id
				WHERE s.id <= ?
				GROUP BY s.id, s.title ORDER BY s.id`
			atLeast := func(score int) *orm.Query[RawSubAnswer] {
				return orm.Model[RawSubAnswer]().Select("id", "survey_id").Where(orm.Gte("score", score))
			}
			want := "1 one 2|2 two 1|3 three 1"
			if got := surveyRows(t)(orm.Raw[rawSubSurveyRow](joined, "skipped", orm.Sub(atLeast(3)), 3).All(ctx)); got != want {
				t.Errorf("orm.Raw LEFT JOIN (?): %s, want %s", got, want)
			}
			if got := surveyRows(t)(db.Raw[rawSubSurveyRow](joined, "skipped", orm.Sub(atLeast(3)), 3).All(base)); got != want {
				t.Errorf("DB.Raw LEFT JOIN (?): %s, want %s", got, want)
			}
			if got := surveyRows(t)(orm.Raw[rawSubSurveyRow](joined, "skipped", orm.Sub(atLeast(3)), 3).On(db).All(base)); got != want {
				t.Errorf("orm.Raw(...).On(db) LEFT JOIN (?): %s, want %s", got, want)
			}

			// IN (sub) inside a SELECT, and a projection's query.
			const in = "SELECT COUNT(*) AS n FROM rawsub_surveys WHERE id IN (?) AND title <> ?"
			scored := orm.Model[RawSubAnswer]().Select("survey_id").Where(orm.Gte("score", 4))
			if n := rawSubCount(t)(orm.Raw[rawCount](in, orm.Sub(scored), "two").First(ctx)); n != 2 {
				t.Errorf("IN (?): %d surveys, want 2 (1 and 3)", n)
			}
			if n := rawSubCount(t)(orm.Raw[rawCount](in, orm.SubProjection(scored.As[rawSubIDRow]()), "x").First(ctx)); n != 3 {
				t.Errorf("IN (?) with a projection: %d surveys, want 3", n)
			}

			// A UNION of two subqueries, bare: SQLite takes no parentheses
			// around a compound's parts.
			const union = "SELECT COUNT(*) AS n FROM (? UNION ?) u WHERE u.survey_id <> ?"
			low := orm.Model[RawSubAnswer]().Select("survey_id").Where(orm.Lte("score", 1))
			high := orm.Model[RawSubAnswer]().Select("survey_id").Where(orm.Gte("score", 4))
			if n := rawSubCount(t)(orm.Raw[rawCount](union, orm.Sub(low), orm.Sub(high), 2).First(ctx)); n != 2 {
				t.Errorf("? UNION ?: %d survey ids, want 2 (1 and 3)", n)
			}

			// Exec, on the context and on a connection.
			if _, err := orm.Exec(ctx, "UPDATE rawsub_surveys SET title = ? WHERE id IN (?) AND id <> ?", "hot", orm.Sub(scored), 3); err != nil {
				t.Fatalf("orm.Exec with a subquery: %v", err)
			}
			if _, err := db.Exec(base, "UPDATE rawsub_surveys SET title = ? WHERE id IN (?)", "low", orm.Sub(low)); err != nil {
				t.Fatalf("DB.Exec with a subquery: %v", err)
			}
			if n := rawSubCount(t)(db.Raw[rawCount]("SELECT COUNT(*) AS n FROM rawsub_surveys WHERE title = 'low' OR (title = 'hot' AND id = 2)").First(base)); n != 2 {
				t.Errorf("Exec updated %d of surveys 1 (low) and 2 (hot)", n)
			}

			// Inside a transaction: the subquery sees the row the
			// transaction wrote, and the statement nothing outside it.
			err := orm.Transaction(ctx, func(ctx context.Context) error {
				if _, err := orm.Model[RawSubAnswer]().Create(ctx, &RawSubAnswer{TenantID: "acme", SurveyID: 4, Score: 9}); err != nil {
					return err
				}
				nines := orm.Model[RawSubAnswer]().Select("survey_id").Where(orm.Gte("score", 9))
				if n := rawSubCount(t)(orm.Raw[rawCount]("SELECT COUNT(*) AS n FROM rawsub_surveys WHERE id IN (?)", orm.Sub(nines)).First(ctx)); n != 1 {
					t.Errorf("in a transaction: %d surveys with a nine, want 1", n)
				}
				tx, _ := orm.TxFrom(ctx)
				if _, err := tx.Exec(ctx, "UPDATE rawsub_surveys SET title = ? WHERE id IN (?)", "nine", orm.Sub(nines)); err != nil {
					t.Errorf("Tx.Exec with a subquery: %v", err)
				}
				return errors.New("roll back")
			})
			if err == nil || err.Error() != "roll back" {
				t.Fatalf("transaction: %v", err)
			}
			if n := rawSubCount(t)(db.Raw[rawCount]("SELECT COUNT(*) AS n FROM rawsub_surveys WHERE title = 'nine'").First(base)); n != 0 {
				t.Errorf("the rolled-back update is visible: %d", n)
			}

			// A tenant-scoped subquery takes the statement's tenant, and
			// one with no tenant to take fails closed.
			tenantScored := orm.Model[RawSubTenantAnswer]().Select("survey_id").Where(orm.Gte("score", 5))
			err = db.TenantTx(base, "acme", func(tx *orm.Tx) error {
				if n := rawSubCount(t)(tx.Raw[rawCount](in, orm.Sub(tenantScored), "x").First(base)); n != 1 {
					t.Errorf("Tx.Raw in acme's transaction: %d surveys, want 1 (survey 1; survey 3 is globex's)", n)
				}
				inTx := orm.WithTx(base, tx)
				if n := rawSubCount(t)(orm.Raw[rawCount](in, orm.Sub(tenantScored), "x").First(inTx)); n != 1 {
					t.Errorf("orm.Raw in acme's transaction: %d surveys, want 1", n)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := orm.Raw[rawCount](in, orm.Sub(tenantScored), "x").First(ctx); !errors.Is(err, orm.ErrNoTenant) {
				t.Errorf("a tenant-scoped subquery outside a tenant transaction: %v, want ErrNoTenant", err)
			}

			// SQLOf renders a query built with orm.Model for the context's
			// connection.
			sql, args, err := orm.SQLOf(ctx, scored)
			if err != nil {
				t.Fatal(err)
			}
			placeholder := "?"
			if b.family == "postgres" {
				placeholder = "$1"
			}
			if !strings.Contains(sql, placeholder) || len(args) != 1 || args[0] != 4 {
				t.Errorf("SQLOf: %q %v", sql, args)
			}
			if _, _, err := orm.SQLOf(base, scored); !errors.Is(err, orm.ErrNoConnection) {
				t.Errorf("SQLOf with no connection: %v", err)
			}

			if _, err := orm.Raw[rawCount]("SELECT COUNT(*) AS n FROM (?) x", orm.Sub(scored).As("x")).First(ctx); err == nil {
				t.Error("a subquery with an alias was accepted")
			}
			if _, err := orm.Raw[rawCount]("SELECT COUNT(*) AS n FROM (?) x WHERE 1 = ?", orm.Sub(scored)).First(ctx); !errors.Is(err, orm.ErrArgumentCount) {
				t.Errorf("one argument short beside a subquery: %v", err)
			}
		})
	}
}

func surveyRows(t *testing.T) func([]rawSubSurveyRow, error) string {
	t.Helper()
	return func(rows []rawSubSurveyRow, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(rows))
		for i, row := range rows {
			parts[i] = fmt.Sprint(row.ID, " ", row.Title, " ", row.Answers)
		}
		return strings.Join(parts, "|")
	}
}

func rawSubCount(t *testing.T) func(*rawCount, error) int64 {
	t.Helper()
	return func(row *rawCount, err error) int64 {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return row.N
	}
}
