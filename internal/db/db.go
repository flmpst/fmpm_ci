// Package db opens the ForgeCI database (SQLite or PostgreSQL), applies
// embedded migrations and exposes the Store for CRUD access.
package db

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	_ "github.com/lib/pq" // postgres driver
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// DB wraps *sql.DB and rewrites ? placeholders to $1..$n for PostgreSQL so
// the whole code base can use portable SQL.
type DB struct {
	*sql.DB
	driver string
}

func (d *DB) rebind(q string) string {
	if d.driver != "postgres" {
		return q
	}
	return Rebind(q)
}

// Exec implements the subset of *sql.DB used by the Store.
func (d *DB) Exec(query string, args ...interface{}) (sql.Result, error) {
	return d.DB.Exec(d.rebind(query), args...)
}

// Query implements the subset of *sql.DB used by the Store.
func (d *DB) Query(query string, args ...interface{}) (*sql.Rows, error) {
	return d.DB.Query(d.rebind(query), args...)
}

// QueryRow implements the subset of *sql.DB used by the Store.
func (d *DB) QueryRow(query string, args ...interface{}) *sql.Row {
	return d.DB.QueryRow(d.rebind(query), args...)
}

// Begin starts a transaction whose queries are also rebound.
func (d *DB) Begin() (*Tx, error) {
	tx, err := d.DB.Begin()
	if err != nil {
		return nil, err
	}
	return &Tx{Tx: tx, driver: d.driver}, nil
}

// Tx wraps sql.Tx with placeholder rebinding.
type Tx struct {
	*sql.Tx
	driver string
}

func (t *Tx) rebind(q string) string {
	if t.driver != "postgres" {
		return q
	}
	return Rebind(q)
}

func (t *Tx) Exec(query string, args ...interface{}) (sql.Result, error) {
	return t.Tx.Exec(t.rebind(query), args...)
}

func (t *Tx) Query(query string, args ...interface{}) (*sql.Rows, error) {
	return t.Tx.Query(t.rebind(query), args...)
}

func (t *Tx) QueryRow(query string, args ...interface{}) *sql.Row {
	return t.Tx.QueryRow(t.rebind(query), args...)
}

func (t *Tx) Prepare(query string) (*sql.Stmt, error) {
	return t.Tx.Prepare(t.rebind(query))
}

// Rebind converts ? placeholders to PostgreSQL $n placeholders while
// respecting single-quoted literals and double-quoted identifiers.
func Rebind(q string) string {
	var b strings.Builder
	b.Grow(len(q) + 8)
	n := 0
	inSingle, inDouble := false, false
	for i := 0; i < len(q); i++ {
		c := q[i]
		switch {
		case c == '\'' && !inDouble:
			// handle escaped '' inside literals
			if inSingle && i+1 < len(q) && q[i+1] == '\'' {
				b.WriteByte(c)
				b.WriteByte(q[i+1])
				i++
				continue
			}
			inSingle = !inSingle
			b.WriteByte(c)
		case c == '"' && !inSingle:
			inDouble = !inDouble
			b.WriteByte(c)
		case c == '?' && !inSingle && !inDouble:
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// Open opens the database according to driver/dsn and runs all pending
// migrations.
func Open(driver, dsn string) (*DB, error) {
	switch driver {
	case "", "sqlite":
		if dsn == "" {
			dsn = "data/forgeci.db"
		}
		if dir := filepath.Dir(dsn); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create data dir: %w", err)
			}
		}
		raw, err := sql.Open("sqlite", dsn+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(ON)")
		if err != nil {
			return nil, err
		}
		// SQLite handles one writer at a time; serialize access.
		raw.SetMaxOpenConns(1)
		d := &DB{DB: raw, driver: "sqlite"}
		if err := Migrate(d); err != nil {
			raw.Close()
			return nil, err
		}
		return d, nil
	case "postgres":
		if dsn == "" {
			return nil, fmt.Errorf("postgres dsn required")
		}
		raw, err := sql.Open("postgres", dsn)
		if err != nil {
			return nil, err
		}
		d := &DB{DB: raw, driver: "postgres"}
		if err := Migrate(d); err != nil {
			raw.Close()
			return nil, err
		}
		return d, nil
	default:
		return nil, fmt.Errorf("unsupported database driver %q", driver)
	}
}

// Migrate applies all embedded migrations that have not run yet, each in
// its own transaction. It is safe to call on every startup.
func Migrate(db *DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	for _, name := range names {
		verStr := strings.SplitN(strings.TrimSuffix(name, ".sql"), "_", 2)[0]
		ver, err := strconv.Atoi(verStr)
		if err != nil {
			return fmt.Errorf("bad migration filename %s: %w", name, err)
		}
		var applied int
		row := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, ver)
		if err := row.Scan(&applied); err != nil {
			return fmt.Errorf("check migration %d: %w", ver, err)
		}
		if applied > 0 {
			continue
		}
		content, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(string(content)); err != nil {
			tx.Rollback()
			return fmt.Errorf("apply migration %s: %w", name, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
			ver, nowRFC3339()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
