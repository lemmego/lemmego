package audit_test

import (
	"testing"

	"lemmego.org/audit"
)

func TestDiff(t *testing.T) {
	before := map[string]any{"name": "Bugs", "public": true, "count": 1, "tags": []any{"a", "b"}, "gone": "x"}
	after := map[string]any{"name": "Bug reports", "public": true, "count": 1.0, "tags": []string{"a", "b"}, "new": "y", "empty": nil}
	changes := audit.Diff(before, after)
	want := map[string]audit.Change{
		"name": {From: "Bugs", To: "Bug reports"},
		"gone": {From: "x", To: nil},
		"new":  {From: nil, To: "y"},
	}
	if len(changes) != len(want) {
		t.Fatalf("changes = %v; want %v (1 and 1.0, and the same items as []any and []string, are equal; a new nil is no change)", changes, want)
	}
	for key, change := range want {
		if changes[key] != change {
			t.Errorf("%s: %v, want %v", key, changes[key], change)
		}
	}
}

func TestMatchesAction(t *testing.T) {
	for action, want := range map[string]bool{"feedback": true, "feedback.deleted": true, "feedbacks.imported": false} {
		if got := audit.MatchesAction(action, "feedback"); got != want {
			t.Errorf("%s under feedback: %v, want %v", action, got, want)
		}
	}
}
