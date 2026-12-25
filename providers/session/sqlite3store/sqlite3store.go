// Package sqlite3store once registered the scs sqlite3 store for
// SESSION_DRIVER=database. It does nothing now.
//
// Deprecated: SESSION_DRIVER=database keeps sessions with
// lemmego.org/session/sqlstore on every database, on the same sessions table,
// with no import. Remove the blank import; this package is removed in v0.9.0.
package sqlite3store
