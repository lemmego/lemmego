package orm

import (
	"context"
	"testing"
)

type pointerKind struct {
	ID   int `orm:"primaryKey;autoIncrement"`
	Name string
}

type pointerEntry struct {
	ID            int `orm:"primaryKey;autoIncrement"`
	PostID        int
	PointerKindID *int
	PointerKind   *pointerKind `orm:"belongsTo:PointerKindID"`
}

type pointerPost struct {
	ID      int `orm:"primaryKey;autoIncrement"`
	Title   string
	Entries []*pointerEntry `orm:"hasMany:PostID"`
	Labels  []*pointerLabel `orm:"many2many:pointer_post_labels"`
}

type pointerLabel struct {
	ID   int `orm:"primaryKey;autoIncrement"`
	Name string
}

// A relation declared as a slice of pointers loads like one of values. It
// panicked in reflect.Append — "value of type pointerEntry is not
// assignable to type *pointerEntry" — through a nested path as well.
func TestRelationsLoadIntoSlicesOfPointers(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	if _, err := db.Exec(ctx, `CREATE TABLE pointer_kinds (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT);
		CREATE TABLE pointer_entries (id INTEGER PRIMARY KEY AUTOINCREMENT, post_id INTEGER, pointer_kind_id INTEGER);
		CREATE TABLE pointer_posts (id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT);
		CREATE TABLE pointer_labels (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT);
		CREATE TABLE pointer_post_labels (pointer_post_id INTEGER, pointer_label_id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	kind := &pointerKind{Name: "Added"}
	post := &pointerPost{Title: "Release"}
	label := &pointerLabel{Name: "go"}
	for _, create := range []func() error{
		func() error { _, err := db.Model[pointerKind]().Create(ctx, kind); return err },
		func() error { _, err := db.Model[pointerPost]().Create(ctx, post); return err },
		func() error { _, err := db.Model[pointerLabel]().Create(ctx, label); return err },
	} {
		if err := create(); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := db.Model[pointerEntry]().Create(ctx, &pointerEntry{PostID: post.ID, PointerKindID: &kind.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Relation[pointerPost, pointerLabel](post, "Labels").Attach(ctx, label); err != nil {
		t.Fatal(err)
	}

	loaded, err := db.Model[pointerPost]().With("Entries.PointerKind", "Labels").All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || len(loaded[0].Entries) != 2 {
		t.Fatalf("loaded = %#v, want one post with two entries", loaded)
	}
	for _, entry := range loaded[0].Entries {
		if entry == nil || entry.PointerKind == nil || entry.PointerKind.Name != "Added" {
			t.Fatalf("entry = %#v, want its kind loaded", entry)
		}
	}
	if len(loaded[0].Labels) != 1 || loaded[0].Labels[0] == nil || loaded[0].Labels[0].Name != "go" {
		t.Fatalf("labels = %#v, want the attached label", loaded[0].Labels)
	}
}
