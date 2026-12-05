package sqldriver

import (
	"strings"
	"testing"
	"time"
)

func TestDialectsExposeTheirClaimAndPlaceholderSemantics(t *testing.T) {
	cases := []struct {
		name        string
		dialect     Dialect
		placeholder string
		arrayType   string
		skipLocked  bool
		claimParts  []string
	}{
		{"postgres", &postgresDialect{}, "$3", "TEXT[]", true, []string{"FOR UPDATE SKIP LOCKED", "array_append", "jobs"}},
		{"mysql", &mysqlDialect{}, "?", "JSON", true, []string{"FOR UPDATE SKIP LOCKED", "LIMIT ?", "jobs"}},
		{"sqlite", &sqliteDialect{}, "?", "TEXT", false, []string{"RETURNING id", "attempted_by = ?", "jobs"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := tc.dialect
			if got := d.Placeholder(3); got != tc.placeholder {
				t.Errorf("Placeholder(3) = %q, want %q", got, tc.placeholder)
			}
			if got := d.ArrayType(); got != tc.arrayType {
				t.Errorf("ArrayType() = %q, want %q", got, tc.arrayType)
			}
			if got := d.SupportsSkipLocked(); got != tc.skipLocked {
				t.Errorf("SupportsSkipLocked() = %t, want %t", got, tc.skipLocked)
			}
			if got := d.ILike(); got == "" {
				t.Error("ILike() is empty")
			}
			if now := d.Now(); now.SQL == "" && now.Value == nil {
				t.Error("Now() supplied neither SQL nor an argument")
			}
			if tc.name == "sqlite" {
				if _, ok := d.Now().Value.(time.Time); !ok {
					t.Errorf("SQLite Now() value has type %T, want time.Time", d.Now().Value)
				}
			}
			query := d.ClaimQuery("jobs")
			for _, part := range tc.claimParts {
				if !strings.Contains(query, part) {
					t.Errorf("ClaimQuery() does not contain %q: %s", part, query)
				}
			}
		})
	}
}
