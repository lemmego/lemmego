package migrations

import "lemmego.org/migration"

// The users table. ID is the auto-incrementing big-integer key a ForeignID
// column references; Timestamps are created_at and updated_at, which the ORM
// stamps on insert and update.
var _ = migration.Add("20250903034025_create_users_table",
	migration.Create("users", func(t *migration.Table) {
		t.ID()
		t.String("email", 255).Unique()
		t.Text("name")
		t.Text("password")
		t.Timestamps()
	}),
	migration.Drop("users"),
)
