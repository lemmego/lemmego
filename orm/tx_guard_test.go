package orm_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"lemmego.org/orm"
)

// blockingValue holds a read in its scan until told to go on: the read's
// statement is running, as far as its transaction is concerned, until its
// rows are closed.
type blockingValue struct {
	scanning chan struct{}
	proceed  chan struct{}
}

var heldScan struct {
	sync.Mutex
	value *blockingValue
}

type blockingScan struct{ V int64 }

func (b *blockingScan) Scan(src any) error {
	heldScan.Lock()
	value := heldScan.value
	heldScan.Unlock()
	close(value.scanning)
	<-value.proceed
	b.V = 1
	return nil
}

type heldRow struct {
	V blockingScan `orm:"column:v"`
}

// TestASecondStatementOnABusyTransactionIsRefused: while one statement of a
// transaction runs — here a read held in the scan of its rows — a statement
// another goroutine starts on it is refused with ErrConcurrentTx before
// anything is sent, whether it is an Exec, a builder read, a raw read or a
// write; once the first has finished, the transaction runs statements again
// and commits what it was given.
func TestASecondStatementOnABusyTransactionIsRefused(t *testing.T) {
	db := openAmbientDB(t, "guard")
	ctx := context.Background()
	err := db.Transaction(ctx, func(tx *orm.Tx) error {
		value := &blockingValue{scanning: make(chan struct{}), proceed: make(chan struct{})}
		heldScan.Lock()
		heldScan.value = value
		heldScan.Unlock()
		done := make(chan error, 1)
		go func() {
			_, err := tx.Raw[heldRow]("SELECT 1 AS v").All(ctx)
			done <- err
		}()
		select {
		case <-value.scanning:
		case <-time.After(5 * time.Second):
			t.Fatal("the held read never reached its scan")
		}

		inTx := orm.WithTx(ctx, tx)
		if _, err := tx.Exec(ctx, "INSERT INTO ambient_notes (body) VALUES (?)", "refused"); !errors.Is(err, orm.ErrConcurrentTx) {
			t.Errorf("Tx.Exec during a read: %v, want ErrConcurrentTx", err)
		}
		if _, err := orm.Model[ambientNote]().All(inTx); !errors.Is(err, orm.ErrConcurrentTx) {
			t.Errorf("a builder read during a read: %v, want ErrConcurrentTx", err)
		}
		if _, err := orm.Raw[ambientNote]("SELECT * FROM ambient_notes").All(inTx); !errors.Is(err, orm.ErrConcurrentTx) {
			t.Errorf("a raw read during a read: %v, want ErrConcurrentTx", err)
		}
		if _, err := orm.Model[ambientNote]().Create(inTx, &ambientNote{Body: "refused"}); !errors.Is(err, orm.ErrConcurrentTx) {
			t.Errorf("Create during a read: %v, want ErrConcurrentTx", err)
		}

		close(value.proceed)
		if err := <-done; err != nil {
			t.Errorf("the held read: %v", err)
		}
		if _, err := orm.Model[ambientNote]().Create(inTx, &ambientNote{Body: "kept"}); err != nil {
			t.Errorf("Create once the read finished: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	notes, err := orm.Model[ambientNote]().On(db).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0].Body != "kept" {
		t.Fatalf("committed %+v, want the one note written once the read finished", notes)
	}
}

// TestATransactionUsedFromManyGoroutinesDoesNotRace: goroutines writing and
// reading on one transaction at once — the misuse ErrConcurrentTx names —
// each either run or are refused, the bookkeeping the commit reads (the
// changes it announces, the AfterCommit callbacks) is not raced on, and
// what was written and only that is announced. Run under -race.
func TestATransactionUsedFromManyGoroutinesDoesNotRace(t *testing.T) {
	db := openAmbientDB(t, "guard_race")
	var announced sync.Map
	db.Observe(func(_ context.Context, change orm.Change) {
		if note, ok := change.Entity.(*ambientNote); ok {
			announced.Store(note.Body, true)
		}
	})
	ctx := context.Background()
	var written sync.Map
	var refused, callbacks int64
	var mu sync.Mutex
	err := orm.Transaction(orm.WithConnection(ctx, db), func(ctx context.Context) error {
		tx, _ := orm.TxFrom(ctx)
		var wg sync.WaitGroup
		for i := range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := range 10 {
					body := string(rune('a'+i)) + string(rune('a'+j))
					_, err := orm.Model[ambientNote]().Create(ctx, &ambientNote{Body: body})
					switch {
					case errors.Is(err, orm.ErrConcurrentTx):
						mu.Lock()
						refused++
						mu.Unlock()
					case err != nil:
						t.Errorf("Create: %v", err)
					default:
						written.Store(body, true)
					}
					_ = tx.AfterCommit(func(context.Context) error {
						mu.Lock()
						callbacks++
						mu.Unlock()
						return nil
					})
					if _, err := orm.Model[ambientNote]().Count(ctx); err != nil && !errors.Is(err, orm.ErrConcurrentTx) {
						t.Errorf("Count: %v", err)
					}
				}
			}()
		}
		wg.Wait()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if callbacks != 160 {
		t.Errorf("%d AfterCommit callbacks ran, want 160", callbacks)
	}
	written.Range(func(body, _ any) bool {
		if _, ok := announced.Load(body); !ok {
			t.Errorf("%v was written and not announced", body)
		}
		return true
	})
	announced.Range(func(body, _ any) bool {
		if _, ok := written.Load(body); !ok {
			t.Errorf("%v was announced and not written", body)
		}
		return true
	})
	t.Logf("%d of 160 writes refused with ErrConcurrentTx", refused)
}
