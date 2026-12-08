package sqlstore

import (
	"strings"
	"testing"
)

func TestCreateTableSQLSupportsRegisteredDialects(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres", "mysql"} {
		query, err := createTableSQL(dialect)
		if err != nil || !strings.Contains(query, tableName) || !strings.Contains(query, "PRIMARY KEY (scope_hash, id)") {
			t.Errorf("createTableSQL(%q) = %q, %v", dialect, query, err)
		}
	}
	for _, dialect := range []string{"unknown", "sqlserver"} {
		if _, err := createTableSQL(dialect); err == nil {
			t.Fatal("createTableSQL accepted an unsupported dialect")
		}
	}
}

func TestBindUsesDialectPlaceholders(t *testing.T) {
	query := "SELECT * FROM t WHERE a = ? AND b = ?"
	for _, tc := range []struct{ dialect, want string }{
		{"sqlite", "SELECT * FROM t WHERE a = ? AND b = ?"},
		{"mysql", "SELECT * FROM t WHERE a = ? AND b = ?"},
		{"postgres", "SELECT * FROM t WHERE a = $1 AND b = $2"},
		{"sqlserver", "SELECT * FROM t WHERE a = @p1 AND b = @p2"},
	} {
		store := &Store{dialect: tc.dialect}
		if got := store.bind(query); got != tc.want {
			t.Errorf("bind(%q) = %q, want %q", tc.dialect, got, tc.want)
		}
	}
}
