// SPDX-License-Identifier: AGPL-3.0-only
package serverstate

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MagicalWig34653/db-manager/internal/core"
	"github.com/MagicalWig34653/db-manager/internal/database"
	"github.com/MagicalWig34653/db-manager/internal/dbplan"
)

// The single-use plan ledger in the shared server state: several replicas and
// restarts see the same consumed digests. Live tests need DBM_TEST_STATE_PORT
// (scripts/test-config-store.py); the unreachable test always runs.

var _ database.PlanLedger = (*PlanLedger)(nil)

func consume(t *testing.T, l *PlanLedger, key string) bool {
	t.Helper()
	ok, err := l.Consume(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestPlanLedgerSharedByReplicasAndSurvivesRestart(t *testing.T) {
	f := newFixture(t)
	cfg := f.migrated(t)
	a, b := openStore(t, cfg).PlanLedger(), openStore(t, cfg).PlanLedger()
	ctx := context.Background()
	if !consume(t, a, "import:one") {
		t.Fatal("fresh digest refused")
	}
	if consume(t, b, "import:one") {
		t.Fatal("second replica executed a consumed plan")
	}
	if used, err := b.Consumed(ctx, "import:one"); err != nil || !used {
		t.Fatalf("second replica does not see the consumed digest: %v %v", used, err)
	}
	// Restart: a freshly opened store (new process) still refuses it.
	restarted, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if consume(t, restarted.PlanLedger(), "import:one") {
		t.Fatal("consumed digest accepted after restart")
	}
	_ = restarted.Close()
	// A new preview on one replica re-arms the digest for all of them.
	if err = b.Arm(ctx, "import:one"); err != nil {
		t.Fatal(err)
	}
	if used, _ := a.Consumed(ctx, "import:one"); used {
		t.Fatal("re-arm not visible on the first replica")
	}
	if !consume(t, a, "import:one") {
		t.Fatal("re-armed digest refused")
	}
}

func TestPlanLedgerConcurrentReplicasSingleWinner(t *testing.T) {
	f := newFixture(t)
	cfg := f.migrated(t)
	ledgers := []*PlanLedger{openStore(t, cfg).PlanLedger(), openStore(t, cfg).PlanLedger(), openStore(t, cfg).PlanLedger()}
	for round := 0; round < 30; round++ {
		key := fmt.Sprintf("bulk:%d", round)
		var wins atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func(l *PlanLedger) {
				defer wg.Done()
				<-start
				ok, err := l.Consume(context.Background(), key)
				if err != nil {
					t.Error(err)
				}
				if ok {
					wins.Add(1)
				}
			}(ledgers[i%len(ledgers)])
		}
		close(start)
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("round %d: %d replicas executed one digest", round, wins.Load())
		}
	}
}

// Expiry is driven by the database clock, so the test backdates the rows
// instead of waiting for a short TTL: a wall-clock margin of a few seconds
// broke under load (a stall between two statements expired fresh rows).
func TestPlanLedgerExpiresAndPurges(t *testing.T) {
	f := newFixture(t)
	cfg := f.migrated(t)
	store := openStore(t, cfg)
	l := store.PlanLedger()
	consume(t, l, "old0")
	if consume(t, l, "old0") {
		t.Fatal("digest released before the TTL")
	}
	for i := 1; i < 20; i++ {
		consume(t, l, fmt.Sprintf("old%d", i))
	}
	age := fmt.Sprintf("UPDATE plan_ledger SET consumed_at = UTC_TIMESTAMP(6) - INTERVAL %d MICROSECOND", (l.ttl + time.Minute).Microseconds())
	if _, err := store.db.Exec(age); err != nil {
		t.Fatal(err)
	}
	if used, _ := l.Consumed(context.Background(), "old0"); used {
		t.Fatal("expired digest still reported as consumed")
	}
	if !consume(t, l, "old0") {
		t.Fatal("expired digest still blocks")
	}
	l.lastPurge.Store(0)
	consume(t, l, "fresh")
	var n int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM plan_ledger").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("expired rows not purged: %d left", n)
	}
}

// Two replicas with separate local data volumes share only the server state:
// a confirmed import executed on one is refused on the other.
func TestPlanLedgerEngineReplicasRefuseReplay(t *testing.T) {
	f := newFixture(t)
	cfg := f.migrated(t)
	c := core.Connection{Driver: "sqlite", Database: "probe"}
	replica := func() *database.Engine {
		e, err := database.New(t.TempDir(), nil, database.WithPlanLedger(openStore(t, cfg).PlanLedger()))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.Query(context.Background(), core.QueryRequest{Connection: c, SQL: "CREATE TABLE ledger_replica (id INTEGER, value TEXT)"}); err != nil {
			t.Fatal(err)
		}
		return e
	}
	a, b := replica(), replica()
	r := core.ImportRequest{Connection: c, Format: "csv", Table: core.TableRef{Name: "ledger_replica"}, CSV: core.CSVImportOptions{Columns: []string{"id", "value"}}}
	file := []byte("1,a\n2,b\n")
	p, err := a.PlanImport(context.Background(), r, core.ImportBytes(file))
	if err != nil {
		t.Fatal(err)
	}
	r.Confirm = &dbplan.Confirmation{Action: "import_csv"}
	r.ExpectedPlanSHA256 = p.SHA256
	if got, err := a.ExecuteImport(context.Background(), r, core.ImportBytes(file), nil); err != nil || got.Outcome != "completed" {
		t.Fatalf("first replica: %#v %v", got, err)
	}
	if _, err = b.ExecuteImport(context.Background(), r, core.ImportBytes(file), nil); err == nil || !strings.Contains(err.Error(), "verbraucht") {
		t.Fatalf("second replica must refuse the consumed plan, got %v", err)
	}
}

// Without a reachable state database the ledger reports an error (the engine
// then fails closed) instead of claiming the digest is unused.
func TestPlanLedgerUnreachableReturnsError(t *testing.T) {
	store, err := Open(Config{Host: "127.0.0.1", Port: 1, Database: "x", User: "x", Password: "x", ServerKey: bytes.Repeat([]byte{7}, KeySize), TLSDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	l := store.PlanLedger()
	ctx := context.Background()
	if ok, err := l.Consume(ctx, "k"); err == nil || ok {
		t.Fatalf("consume without database: %v %v", ok, err)
	}
	if _, err := l.Consumed(ctx, "k"); err == nil {
		t.Fatal("consumed check without database succeeded")
	}
	if err := l.Arm(ctx, "k"); err == nil {
		t.Fatal("arm without database succeeded")
	}
}
