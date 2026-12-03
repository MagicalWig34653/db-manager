// SPDX-License-Identifier: AGPL-3.0-only
package serverstate

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	mysql "github.com/go-sql-driver/mysql"
)

const (
	// planLedgerTTL matches database.PlanLedgerTTL.
	planLedgerTTL     = time.Hour
	planLedgerTimeout = 5 * time.Second
	planPurgeEvery    = time.Minute
)

// PlanLedger is the single-use ledger for confirmed plans in the shared server
// state (implements database.PlanLedger). The primary key on plan_key decides
// the single winner across replicas; times come from the database clock, so
// clock skew between replicas does not matter. Every error fails closed.
type PlanLedger struct {
	s         *Store
	ttl       time.Duration
	lastPurge atomic.Int64 // unix nanos of the last purge of expired rows
}

// PlanLedger returns the ledger on this store.
func (s *Store) PlanLedger() *PlanLedger { return &PlanLedger{s: s, ttl: planLedgerTTL} }

func (l *PlanLedger) Arm(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, planLedgerTimeout)
	defer cancel()
	_, err := l.s.db.ExecContext(ctx, "DELETE FROM plan_ledger WHERE plan_key = ?", key)
	return classify(err)
}

func (l *PlanLedger) Consume(ctx context.Context, key string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, planLedgerTimeout)
	defer cancel()
	ttl := l.ttl.Microseconds()
	if _, err := l.s.db.ExecContext(ctx, "DELETE FROM plan_ledger WHERE plan_key = ? AND consumed_at <= UTC_TIMESTAMP(6) - INTERVAL ? MICROSECOND", key, ttl); err != nil {
		return false, classify(err)
	}
	_, err := l.s.db.ExecContext(ctx, "INSERT INTO plan_ledger (plan_key, consumed_at) VALUES (?, UTC_TIMESTAMP(6))", key)
	var server *mysql.MySQLError
	if errors.As(err, &server) && server.Number == 1062 {
		return false, nil
	}
	if err != nil {
		return false, classify(err)
	}
	l.purge(ctx, ttl)
	return true, nil
}

// purge removes expired rows at most once a minute per replica. It is best
// effort: a failure leaves rows that the TTL check already ignores.
func (l *PlanLedger) purge(ctx context.Context, ttl int64) {
	now, last := time.Now().UnixNano(), l.lastPurge.Load()
	if now-last < int64(planPurgeEvery) || !l.lastPurge.CompareAndSwap(last, now) {
		return
	}
	_, _ = l.s.db.ExecContext(ctx, "DELETE FROM plan_ledger WHERE consumed_at <= UTC_TIMESTAMP(6) - INTERVAL ? MICROSECOND LIMIT 1000", ttl)
}

func (l *PlanLedger) Consumed(ctx context.Context, key string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, planLedgerTimeout)
	defer cancel()
	var n int
	err := l.s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM plan_ledger WHERE plan_key = ? AND consumed_at > UTC_TIMESTAMP(6) - INTERVAL ? MICROSECOND", key, l.ttl.Microseconds()).Scan(&n)
	if err != nil {
		return false, classify(err)
	}
	return n > 0, nil
}

// verifyPlanLedger confirms the migrated plan_ledger definition; a different,
// pre-existing table is not silently accepted.
func verifyPlanLedger(ctx context.Context, q queryer) error {
	rows, err := q.QueryContext(ctx, "SELECT column_name, column_type, IFNULL(collation_name, ''), is_nullable, column_key FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'plan_ledger' ORDER BY column_name")
	if err != nil {
		return err
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var name, typ, collation, nullable, key string
		if err := rows.Scan(&name, &typ, &collation, &nullable, &key); err != nil {
			return err
		}
		got = append(got, strings.Join([]string{name, strings.ToLower(typ), collation, nullable, key}, " "))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	want := "consumed_at datetime(6)  NO MUL|plan_key varchar(80) ascii_bin NO PRI"
	if strings.Join(got, "|") != want {
		return ErrMigrationFailed
	}
	return nil
}
