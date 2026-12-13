// Package store is cmod's persistence layer. SQLite is the default (single
// file, zero setup); Postgres is selected with a postgres:// URL. SQL is kept
// portable: text IDs, integer booleans and unix-second timestamps.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // postgres driver
	_ "modernc.org/sqlite"             // pure-Go sqlite driver
)

var ErrNotFound = errors.New("not found")
var ErrConflict = errors.New("conflict")

type Dialect string

const (
	SQLite   Dialect = "sqlite"
	Postgres Dialect = "postgres"
)

type DB struct {
	sql     *sql.DB
	Dialect Dialect
	Now     func() time.Time
}

// Open connects using a URL: sqlite://relative/or/absolute/path.db,
// sqlite://:memory: (tests), or postgres://user@host/db.
func Open(url string) (*DB, error) {
	switch {
	case strings.HasPrefix(url, "sqlite://"):
		path := strings.TrimPrefix(url, "sqlite://")
		var dsn string
		if path == ":memory:" {
			dsn = "file:cmod-" + NewID() + "?mode=memory&cache=shared"
		} else {
			if dir := filepath.Dir(path); dir != "." {
				if err := os.MkdirAll(dir, 0o750); err != nil {
					return nil, err
				}
			}
			dsn = "file:" + path
		}
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		dsn += sep + "_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_txlock=immediate"
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1) // one writer; keeps SQLite free of lock errors
		return &DB{sql: db, Dialect: SQLite, Now: time.Now}, nil
	case strings.HasPrefix(url, "postgres://"), strings.HasPrefix(url, "postgresql://"):
		db, err := sql.Open("pgx", url)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(20)
		return &DB{sql: db, Dialect: Postgres, Now: time.Now}, nil
	}
	return nil, fmt.Errorf("unsupported database URL scheme (use sqlite:// or postgres://)")
}

func (d *DB) Close() error                   { return d.sql.Close() }
func (d *DB) Ping(ctx context.Context) error { return d.sql.PingContext(ctx) }
func (d *DB) unix() int64                    { return d.Now().Unix() }

// rebind turns ? placeholders into $n for Postgres.
func (d *DB) rebind(q string) string {
	if d.Dialect != Postgres {
		return q
	}
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (d *DB) exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return d.sql.ExecContext(ctx, d.rebind(q), args...)
}
func (d *DB) query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return d.sql.QueryContext(ctx, d.rebind(q), args...)
}
func (d *DB) row(ctx context.Context, q string, args ...any) *sql.Row {
	return d.sql.QueryRowContext(ctx, d.rebind(q), args...)
}

// Tx runs fn in a transaction.
func (d *DB) Tx(ctx context.Context, fn func(tx *Tx) error) error {
	t, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(&Tx{t: t, d: d}); err != nil {
		_ = t.Rollback()
		return err
	}
	return t.Commit()
}

type Tx struct {
	t *sql.Tx
	d *DB
}

func (x *Tx) exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return x.t.ExecContext(ctx, x.d.rebind(q), args...)
}
func (x *Tx) row(ctx context.Context, q string, args ...any) *sql.Row {
	return x.t.QueryRowContext(ctx, x.d.rebind(q), args...)
}

// NewID returns 16 random bytes as hex.
func NewID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func isUnique(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "unique") || strings.Contains(s, "duplicate key")
}

func nullInt(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	x := v.Int64
	return &x
}
