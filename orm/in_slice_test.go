package orm

import (
	"reflect"
	"testing"
)

// orm.In("id", ids) with ids a []string compiled to one placeholder bound to
// the whole slice, which the driver refused at run time. A lone slice is the
// list it looks like.
func TestInSpreadsALoneSliceArgument(t *testing.T) {
	ids := []string{"a", "b", "c"}
	query, args := testDB(SQLite()).Model[User]().Where(In("id", ids)).SQL()
	want := `SELECT "id", "email_address", "created_at" FROM "users" WHERE "id" IN (?, ?, ?)`
	if query != want {
		t.Fatalf("got  %s\nwant %s", query, want)
	}
	if !reflect.DeepEqual(args, []any{"a", "b", "c"}) {
		t.Fatalf("args = %#v, want the slice's elements", args)
	}
}

func TestNotInSpreadsALoneSliceArgument(t *testing.T) {
	query, args := testDB(SQLite()).Model[User]().Where(NotIn("id", []int{4, 5})).SQL()
	want := `SELECT "id", "email_address", "created_at" FROM "users" WHERE "id" NOT IN (?, ?)`
	if query != want {
		t.Fatalf("got  %s\nwant %s", query, want)
	}
	if !reflect.DeepEqual(args, []any{4, 5}) {
		t.Fatalf("args = %#v, want the slice's elements", args)
	}
}

// An empty slice is an empty list, which matches nothing, as In with no
// values does.
func TestInWithAnEmptySliceMatchesNothing(t *testing.T) {
	query, args := testDB(SQLite()).Model[User]().Where(In("id", []string{})).SQL()
	if query != `SELECT "id", "email_address", "created_at" FROM "users" WHERE 1 = 0` {
		t.Fatalf("unexpected query: %s", query)
	}
	if len(args) != 0 {
		t.Fatalf("unexpected args: %#v", args)
	}
}

// A []byte is a binary column's value, not a list of bytes.
func TestInKeepsAByteSliceAsOneValue(t *testing.T) {
	_, args := testDB(SQLite()).Model[User]().Where(In("id", []byte("key"))).SQL()
	if len(args) != 1 {
		t.Fatalf("args = %#v, want the []byte as one value", args)
	}
}
