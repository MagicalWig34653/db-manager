// SPDX-License-Identifier: AGPL-3.0-only
package database

import (
	"context"
	"database/sql"
	"net/url"
	"time"

	sqlite "github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
)

const (
	// PlanLedgerTTL is how long a consumed plan stays consumed without a new preview.
	PlanLedgerTTL = time.Hour
	// planLedgerFileName lives in the data directory. The leading dot keeps it out
	// of the user database namespace (ids must start with a letter or digit).
	planLedgerFileName = ".plan-ledger.sqlite"
	// planLedgerBusy bounds the wait for another instance's write lock. SQLite's
	// busy wait is not fair, so under heavy load one waiter can lose many times
	// in a row; the limit is generous and the caller's context ends it earlier.
	planLedgerBusy = 30 * time.Second
)

// PlanLedger makes confirmed plans single-use. A plan digest is deterministic,
// so a fresh preview (plan call) re-arms the digest while every execute call
// consumes it before the first write. Replaying the same confirmed request
// (for example a network retry after a lost response) is refused instead of
// duplicating data. Implementations are persistent and shared: a restart or a
// second instance on the same store sees the same consumed digests, and
// Consume reports true to exactly one caller per digest.
type PlanLedger interface {
	// Arm releases the digest after a preview was produced for it.
	Arm(ctx context.Context, key string) error
	// Consume marks the digest used; false means it was already consumed.
	Consume(ctx context.Context, key string) (bool, error)
	// Consumed reports, without changing state, whether the digest is used up.
	Consumed(ctx context.Context, key string) (bool, error)
}

// WithPlanLedger replaces the default file ledger, for example by the shared
// server state for several replicas.
func WithPlanLedger(l PlanLedger) Option {
	return func(e *Engine) error {
		e.plans = l
		return nil
	}
}

// FilePlanLedger keeps the ledger in a local SQLite file. SQLite file locks
// (OFD locks on Linux and macOS) serialize writers across connections and
// processes, so every instance that shares the data directory on one host
// shares the ledger. Like the SQLite user databases (ADR-0004) the file must
// be on a local volume, not on NFS; replicas on several hosts use the server
// state ledger instead.
type FilePlanLedger struct {
	db  *sql.DB
	now func() time.Time
}

// OpenPlanLedgerFile prepares the ledger; the file is created on first use.
func OpenPlanLedgerFile(path string) (*FilePlanLedger, error) {
	dsn := (&url.URL{Scheme: "file", OmitHost: true, Path: path, RawQuery: "_txlock=immediate"}).String()
	db, err := driver.Open(dsn, func(conn *sqlite.Conn) error {
		if err := conn.BusyTimeout(planLedgerBusy); err != nil {
			return err
		}
		return conn.Exec("CREATE TABLE IF NOT EXISTS plan_ledger (" +
			"plan_key TEXT NOT NULL PRIMARY KEY, consumed_at INTEGER NOT NULL) WITHOUT ROWID; " +
			"CREATE INDEX IF NOT EXISTS plan_ledger_consumed ON plan_ledger (consumed_at);")
	})
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(time.Minute)
	return &FilePlanLedger{db: db, now: time.Now}, nil
}

// Close releases the file handles.
func (l *FilePlanLedger) Close() error { return l.db.Close() }

func (l *FilePlanLedger) cutoff() int64 { return l.now().Add(-PlanLedgerTTL).UnixNano() }

func (l *FilePlanLedger) Arm(ctx context.Context, key string) error {
	_, err := l.db.ExecContext(ctx, "DELETE FROM plan_ledger WHERE plan_key = ?", key)
	return err
}

func (l *FilePlanLedger) Consume(ctx context.Context, key string) (bool, error) {
	tx, err := l.db.BeginTx(ctx, nil) // BEGIN IMMEDIATE: one writer at a time
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM plan_ledger WHERE consumed_at <= ?", l.cutoff()); err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, "INSERT INTO plan_ledger (plan_key, consumed_at) VALUES (?, ?) ON CONFLICT (plan_key) DO NOTHING", key, l.now().UnixNano())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return n == 1, nil
}

func (l *FilePlanLedger) Consumed(ctx context.Context, key string) (bool, error) {
	var one int
	err := l.db.QueryRowContext(ctx, "SELECT 1 FROM plan_ledger WHERE plan_key = ? AND consumed_at > ?", key, l.cutoff()).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// ledgerUnavailable fails closed: without a reachable ledger no plan is armed
// or executed. The existing plan error code keeps the API contract unchanged.
func ledgerUnavailable(ctx context.Context, code string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return public(code, "Einmal-Plan-Speicher ist nicht erreichbar; der Plan wird nicht ausgeführt. Später erneut versuchen.")
}
