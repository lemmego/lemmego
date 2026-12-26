package sqlbind

import (
	"errors"
	"strings"
	"testing"
)

// A slot of the address-keyed front of the memo answers only for the text
// it holds. A slot holding another statement — two texts at addresses that
// share a slot, or a text freed and its memory reused for a different one —
// is passed over for the memo itself.
func TestRecentSlotAnswersOnlyForItsText(t *testing.T) {
	const query = "SELECT id FROM recent_slot_test WHERE a = ? AND b = ?"
	if out, _, err := Rebind(Postgres, query, []any{1, 2}); err != nil || out != "SELECT id FROM recent_slot_test WHERE a = $1 AND b = $2" {
		t.Fatalf("first rewrite = %q, %v", out, err)
	}

	// Plant another statement's entry in this text's slot.
	m := &memos[Postgres]
	slot := &m.recent[recentSlot(query)]
	slot.Store(&memoEntry{text: "SELECT 1 WHERE x = ?", out: "SELECT 1 WHERE x = $1", params: 1})

	out, _, err := Rebind(Postgres, query, []any{1, 2})
	if err != nil || out != "SELECT id FROM recent_slot_test WHERE a = $1 AND b = $2" {
		t.Fatalf("with a foreign entry in the slot = %q, %v", out, err)
	}
	if got := slot.Load(); got == nil || got.text != query {
		t.Fatalf("the slot was not refilled from the memo: %+v", got)
	}

	// The same text at another address finds the same entry, and its
	// argument count is still checked.
	copied := strings.Clone(query)
	if _, _, err := Rebind(Postgres, copied, []any{1}); !errors.Is(err, ErrArgumentCount) {
		t.Fatalf("a copy with one argument = %v, want ErrArgumentCount", err)
	}
	if out, _, err := Rebind(Postgres, copied, []any{1, 2}); err != nil || out != "SELECT id FROM recent_slot_test WHERE a = $1 AND b = $2" {
		t.Fatalf("a copy = %q, %v", out, err)
	}
}

// A statement with no ? and no arguments is returned as it is without being
// scanned or remembered.
func TestRebindWithoutPlaceholdersSkipsTheMemo(t *testing.T) {
	const query = "SELECT count(*) FROM no_placeholder_test -- nothing to bind"
	before := memos[Postgres].size.Load()
	out, args, err := Rebind(Postgres, query, nil)
	if err != nil || out != query || args != nil {
		t.Fatalf("Rebind = %q, %v, %v", out, args, err)
	}
	if after := memos[Postgres].size.Load(); after != before {
		t.Fatalf("the memo grew from %d to %d for a statement with nothing to rewrite", before, after)
	}
	// With an argument and no ?, the count still disagrees.
	if _, _, err := Rebind(Postgres, query, []any{1}); !errors.Is(err, ErrArgumentCount) {
		t.Fatalf("one argument and no ? = %v, want ErrArgumentCount", err)
	}
}
