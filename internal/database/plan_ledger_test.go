// SPDX-License-Identifier: AGPL-3.0-only
package database

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MagicalWig34653/db-manager/internal/core"
	"github.com/MagicalWig34653/db-manager/internal/sqlitesandbox"
)

// The single-use plan ledger must survive a restart and be shared by every
// instance that uses the same data directory (or the same server state).

func openTestLedger(t *testing.T, path string) *FilePlanLedger {
	t.Helper()
	l, err := OpenPlanLedgerFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func mustConsume(t *testing.T, l PlanLedger, key string) bool {
	t.Helper()
	ok, err := l.Consume(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestPlanLedgerFileSingleUseRearmAndExpiry(t *testing.T) {
	l := openTestLedger(t, filepath.Join(t.TempDir(), "ledger.sqlite"))
	now := time.Unix(1_700_000_000, 0)
	l.now = func() time.Time { return now }
	ctx := context.Background()
	if !mustConsume(t, l, "a") {
		t.Fatal("fresh digest refused")
	}
	if mustConsume(t, l, "a") {
		t.Fatal("replay accepted")
	}
	if used, err := l.Consumed(ctx, "a"); err != nil || !used {
		t.Fatalf("consumed digest not reported: %v %v", used, err)
	}
	if err := l.Arm(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if used, _ := l.Consumed(ctx, "a"); used {
		t.Fatal("arm did not release")
	}
	if !mustConsume(t, l, "a") {
		t.Fatal("re-armed digest refused")
	}
	now = now.Add(PlanLedgerTTL - time.Second)
	if mustConsume(t, l, "a") {
		t.Fatal("digest released before the TTL")
	}
	now = now.Add(2 * time.Second)
	if used, _ := l.Consumed(ctx, "a"); used {
		t.Fatal("expired digest still reported as consumed")
	}
	if !mustConsume(t, l, "a") {
		t.Fatal("expired entry still blocks")
	}
	// Expired rows are purged, the table does not grow without bound.
	for i := 0; i < 50; i++ {
		mustConsume(t, l, fmt.Sprintf("old%d", i))
	}
	now = now.Add(2 * PlanLedgerTTL)
	mustConsume(t, l, "fresh")
	var n int
	if err := l.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM plan_ledger").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expired entries not purged: %d rows left", n)
	}
}

// Restart: a new ledger handle on the same file still refuses the consumed digest.
func TestPlanLedgerFileSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	first, err := OpenPlanLedgerFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !mustConsume(t, first, "import:x") {
		t.Fatal("fresh digest refused")
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	second := openTestLedger(t, path)
	if mustConsume(t, second, "import:x") {
		t.Fatal("consumed digest accepted again after reopen")
	}
}

// Two handles on one file race for the same digests: exactly one winner each.
func TestPlanLedgerFileRaceSingleWinnerAcrossHandles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	handles := []*FilePlanLedger{openTestLedger(t, path), openTestLedger(t, path)}
	for round := 0; round < 40; round++ {
		key := fmt.Sprintf("k%d", round)
		var wins atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func(l *FilePlanLedger) {
				defer wg.Done()
				ok, err := l.Consume(context.Background(), key)
				if err != nil {
					t.Error(err)
				}
				if ok {
					wins.Add(1)
				}
			}(handles[i%2])
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("round %d: %d winners for one digest", round, wins.Load())
		}
	}
}

// A slow writer elsewhere (another instance on the same data volume, under
// heavy machine load) holds the lock for longer than a short busy timeout: the
// waiting instance still consumes the digest once the lock is released, while
// a caller deadline still ends the wait early and fails closed.
func TestPlanLedgerFileWaitsForSlowWriterButHonoursDeadline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	holder, waiter := openTestLedger(t, path), openTestLedger(t, path)
	tx, err := holder.db.BeginTx(context.Background(), nil) // BEGIN IMMEDIATE
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec("DELETE FROM plan_ledger WHERE plan_key = 'none'"); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if ok, err := waiter.Consume(short, "slow"); err == nil || ok {
		t.Fatalf("consume under a held lock past the caller deadline: %v %v", ok, err)
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Fatalf("caller deadline ignored: waited %v", waited)
	}
	const held = 12 * time.Second
	go func() {
		time.Sleep(held)
		_ = tx.Rollback()
	}()
	if ok, err := waiter.Consume(context.Background(), "slow"); err != nil || !ok {
		t.Fatalf("waiting instance gave up while the writer held the lock for %v: %v %v", held, ok, err)
	}
}

// ledgerHelperEnv makes the test binary act as a second process that consumes keys.
const ledgerHelperEnv = "DBM_PLAN_LEDGER_HELPER"

func TestMain(m *testing.M) {
	if spec := os.Getenv(ledgerHelperEnv); spec != "" {
		os.Exit(runLedgerHelper(spec))
	}
	// The suite makes thousands of single-row SQLite commits; fsync made it take
	// minutes and overran the default 10 minute test timeout under machine load.
	sqlitesandbox.DisableFsyncForTests()
	os.Exit(m.Run())
}

// runLedgerHelper consumes key0..keyN-1 on the file and prints the won keys.
func runLedgerHelper(spec string) int {
	path, count, _ := strings.Cut(spec, "|")
	n, err := strconv.Atoi(count)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	l, err := OpenPlanLedgerFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	defer l.Close()
	for i := 0; i < n; i++ {
		ok, err := l.Consume(context.Background(), fmt.Sprintf("key%d", i))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if ok {
			fmt.Printf("won key%d\n", i)
		}
	}
	return 0
}

// helperDeadline bounds the helper processes: generous under heavy load, but
// short of the test binary deadline so a hang fails readably.
func helperDeadline(t *testing.T) (context.Context, context.CancelFunc) {
	wait := 5 * time.Minute
	if deadline, ok := t.Deadline(); ok {
		wait = max(min(time.Until(deadline)-15*time.Second, wait), time.Second)
	}
	return context.WithTimeout(context.Background(), wait)
}

// Separate operating system processes on one data directory: every digest is
// executed by exactly one of them. The processes start in any order and at any
// speed; only the final tally counts, there is no timing assumption.
func TestPlanLedgerFileTwoProcessesNoDoubleExecution(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	const keys, processes = 60, 4
	ctx, cancel := helperDeadline(t)
	defer cancel()
	var mu sync.Mutex
	wins := map[string]int{}
	var wg sync.WaitGroup
	for p := 0; p < processes; p++ {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(), ledgerHelperEnv+"="+path+"|"+strconv.Itoa(keys))
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			scanner := bufio.NewScanner(out)
			for scanner.Scan() {
				mu.Lock()
				wins[strings.TrimPrefix(scanner.Text(), "won ")]++
				mu.Unlock()
			}
			if err := cmd.Wait(); err != nil {
				t.Errorf("helper process: %v (deadline: %v) %s", err, ctx.Err(), stderr.String())
			}
		}()
	}
	wg.Wait()
	for i := 0; i < keys; i++ {
		if got := wins[fmt.Sprintf("key%d", i)]; got != 1 {
			t.Errorf("key%d executed %d times across processes", i, got)
		}
	}
}

func newEngineAt(t *testing.T, dir string, options ...Option) *Engine {
	t.Helper()
	e, err := New(dir, nil, options...)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func ledgerCSV(t *testing.T, e *Engine, c core.Connection, table string) (core.ImportRequest, []byte) {
	t.Helper()
	execute(t, e, c, "CREATE TABLE "+table+" (id INTEGER, value TEXT)")
	r := core.ImportRequest{Connection: c, Format: "csv", Table: core.TableRef{Name: table}, CSV: core.CSVImportOptions{Columns: []string{"id", "value"}}}
	file := []byte("1,a\n2,b\n")
	p, err := e.PlanImport(context.Background(), r, core.ImportBytes(file))
	if err != nil {
		t.Fatal(err)
	}
	return importConfirm(r, p), file
}

func ledgerRows(t *testing.T, e *Engine, c core.Connection, table string) string {
	t.Helper()
	return execute(t, e, c, "SELECT COUNT(*) FROM "+table).Results[0].Rows[0][0].Value
}

// Restart: a confirmed import replayed against a freshly started engine on the
// same data directory is refused and inserts nothing.
func TestPlanLedgerImportReplayRefusedAfterRestart(t *testing.T) {
	dir, c := t.TempDir(), sqliteConnection()
	first := newEngineAt(t, dir)
	req, file := ledgerCSV(t, first, c, "ledger_restart")
	if got, err := first.ExecuteImport(context.Background(), req, core.ImportBytes(file), nil); err != nil || got.Outcome != "completed" {
		t.Fatalf("first run: %#v %v", got, err)
	}
	restarted := newEngineAt(t, dir)
	preview := req
	preview.Confirm, preview.ExpectedPlanSHA256 = nil, ""
	if _, err := restarted.PlanImport(core.WithPlanPreflight(context.Background()), preview, core.ImportBytes(file)); err == nil || !strings.Contains(err.Error(), "verbraucht") {
		t.Fatalf("execute pre-check after restart must refuse the consumed plan, got %v", err)
	}
	if _, err := restarted.ExecuteImport(context.Background(), req, core.ImportBytes(file), nil); err == nil || !strings.Contains(err.Error(), "verbraucht") {
		t.Fatalf("replay after restart must be refused, got %v", err)
	}
	if n := ledgerRows(t, restarted, c, "ledger_restart"); n != "2" {
		t.Fatalf("replay after restart inserted rows: %s", n)
	}
}

// Two instances: consumed on one, refused on the other; a fresh preview on the
// second re-arms the digest for both.
func TestPlanLedgerBulkCopySharedByTwoInstances(t *testing.T) {
	dir, c := t.TempDir(), sqliteConnection()
	a, b := newEngineAt(t, dir), newEngineAt(t, dir)
	execute(t, a, c, "CREATE TABLE ledger_copy (id INTEGER PRIMARY KEY, label TEXT)")
	execute(t, a, c, "INSERT INTO ledger_copy (label) VALUES ('orig')")
	ref := core.TableRef{Name: "ledger_copy"}
	req := confirmBulk(t, a, core.RowsBulkRequest{Connection: c, Table: ref, Action: "copy", Rows: bulkSnapshots(t, a, c, ref)})
	if _, err := a.RowsBulkExecute(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := b.RowsBulkExecute(context.Background(), req); err == nil || !strings.Contains(err.Error(), "verbraucht") {
		t.Fatalf("replay on the second instance must be refused, got %v", err)
	}
	if n := ledgerRows(t, a, c, "ledger_copy"); n != "2" {
		t.Fatalf("replay on the second instance copied again: %s rows", n)
	}
	// A deliberate new preview (same content) on instance B releases the digest.
	again := confirmBulk(t, b, core.RowsBulkRequest{Connection: c, Table: ref, Action: "copy", Rows: req.Rows})
	if again.ExpectedPlanSHA256 != req.ExpectedPlanSHA256 {
		t.Fatal("preview of the same rows produced a different digest")
	}
	if _, err := a.RowsBulkExecute(context.Background(), again); err != nil {
		t.Fatalf("re-armed plan refused on instance A: %v", err)
	}
}

// Concurrency: the same confirmed import sent at once to two instances runs once.
func TestPlanLedgerConcurrentExecuteOnTwoInstancesRunsOnce(t *testing.T) {
	dir, c := t.TempDir(), sqliteConnection()
	a, b := newEngineAt(t, dir), newEngineAt(t, dir)
	req, file := ledgerCSV(t, a, c, "ledger_race")
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(e *Engine) {
			defer wg.Done()
			<-start
			got, err := e.ExecuteImport(context.Background(), req, core.ImportBytes(file), nil)
			if err == nil && got.Outcome == "completed" {
				wins.Add(1)
			}
		}([]*Engine{a, b}[i%2])
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d instances executed the same confirmed import", wins.Load())
	}
	if n := ledgerRows(t, a, c, "ledger_race"); n != "2" {
		t.Fatalf("concurrent replay inserted %s rows (want 2)", n)
	}
}

type brokenLedger struct{}

func (brokenLedger) Arm(context.Context, string) error { return errors.New("ledger down") }
func (brokenLedger) Consume(context.Context, string) (bool, error) {
	return false, errors.New("ledger down")
}
func (brokenLedger) Consumed(context.Context, string) (bool, error) {
	return false, errors.New("ledger down")
}

// An unreachable ledger fails closed: no preview is armed and nothing is written.
func TestPlanLedgerUnavailableFailsClosed(t *testing.T) {
	dir, c := t.TempDir(), sqliteConnection()
	good := newEngineAt(t, dir)
	req, file := ledgerCSV(t, good, c, "ledger_down")
	broken := newEngineAt(t, dir, WithPlanLedger(brokenLedger{}))
	if _, err := broken.PlanImport(context.Background(), req, core.ImportBytes(file)); err == nil {
		t.Fatal("preview armed a plan without a reachable ledger")
	}
	if _, err := broken.ExecuteImport(context.Background(), req, core.ImportBytes(file), nil); err == nil {
		t.Fatal("execute ran without a reachable ledger")
	}
	if n := ledgerRows(t, good, c, "ledger_down"); n != "0" {
		t.Fatalf("rows written without ledger: %s", n)
	}
	ref := core.TableRef{Name: "ledger_down_copy"}
	execute(t, good, c, "CREATE TABLE ledger_down_copy (id INTEGER PRIMARY KEY, label TEXT)")
	execute(t, good, c, "INSERT INTO ledger_down_copy (label) VALUES ('x')")
	bulk := core.RowsBulkRequest{Connection: c, Table: ref, Action: "copy", Rows: bulkSnapshots(t, good, c, ref)}
	if _, err := broken.RowsBulkPlan(context.Background(), bulk); err == nil {
		t.Fatal("bulk preview armed a plan without a reachable ledger")
	}
	bulk = confirmBulk(t, good, bulk)
	if _, err := broken.RowsBulkExecute(context.Background(), bulk); err == nil {
		t.Fatal("bulk execute ran without a reachable ledger")
	}
	if n := ledgerRows(t, good, c, "ledger_down_copy"); n != "1" {
		t.Fatalf("bulk rows written without ledger: %s", n)
	}
}

// The ledger file is not addressable as a user SQLite database.
func TestPlanLedgerFileIsNotAUserDatabase(t *testing.T) {
	dir := t.TempDir()
	e := newEngineAt(t, dir)
	req, file := ledgerCSV(t, e, sqliteConnection(), "ledger_hidden")
	if _, err := e.ExecuteImport(context.Background(), req, core.ImportBytes(file), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, planLedgerFileName)); err != nil {
		t.Fatalf("ledger file missing in the data directory: %v", err)
	}
	name := strings.TrimSuffix(planLedgerFileName, ".sqlite")
	if _, err := e.Query(context.Background(), core.QueryRequest{Connection: core.Connection{Driver: "sqlite", Database: name}, SQL: "SELECT * FROM plan_ledger"}); err == nil {
		t.Fatal("ledger file is readable as a user database")
	}
}
