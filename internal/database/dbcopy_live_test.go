// SPDX-License-Identifier: AGPL-3.0-only
package database

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MagicalWig34653/db-manager/internal/core"
)

// dumpDBCopy writes real engine results for the contract checker when
// DBM_DBCOPY_DUMP names a directory (scripts/test-dbcopy.py).
func dumpDBCopy(t *testing.T, kind string, value any) {
	t.Helper()
	dir := os.Getenv("DBM_DBCOPY_DUMP")
	if dir == "" {
		return
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()) + "." + kind + ".json"
	if err := os.WriteFile(filepath.Join(dir, name), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
}

type dcHarness struct {
	t *testing.T
	e *Engine
	c core.Connection
}

func (h *dcHarness) exec(sql string) {
	h.t.Helper()
	// The text protocol: MySQL cannot prepare CREATE TRIGGER, which Query does.
	ctx := context.Background()
	db, cleanup, err := h.e.open(ctx, h.c)
	if err != nil {
		h.t.Fatal(err)
	}
	defer cleanup()
	if _, err := db.ExecContext(ctx, sql); err != nil {
		h.t.Fatalf("%v (statement: %s)", err, sql)
	}
}
func (h *dcHarness) text(sql string) string {
	h.t.Helper()
	return queryText(h.t, h.e, h.c, sql)
}
func (h *dcHarness) q(parts ...string) string {
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = quoteIdentifier(h.c.Driver, p)
	}
	return strings.Join(out, ".")
}
func (h *dcHarness) req(src, dst string) core.DBCopyRequest {
	return core.DBCopyRequest{Connection: h.c, Source: sp(src), NewName: sp(dst)}
}
func (h *dcHarness) plan(action string, r core.DBCopyRequest) (core.DBCopyPlan, error) {
	return h.e.DatabaseCopyPlan(context.Background(), action, r)
}
func (h *dcHarness) mustPlan(action string, r core.DBCopyRequest) core.DBCopyPlan {
	h.t.Helper()
	p, err := h.plan(action, r)
	if err != nil {
		h.t.Fatalf("plan %s: %v", action, err)
	}
	return p
}
func (h *dcHarness) executeWith(ctx context.Context, action string, r core.DBCopyRequest, p core.DBCopyPlan, confirm core.ObjectOpConfirm) (core.DBCopyResult, error) {
	return h.e.DatabaseCopyExecute(ctx, action, core.DBCopyExecuteRequest{DBCopyRequest: r, Confirm: confirm, ExpectedPlanSHA256: p.PlanSHA256}, nil)
}

// run plans and executes with the correct confirmation.
func (h *dcHarness) run(action string, r core.DBCopyRequest) (core.DBCopyPlan, core.DBCopyResult) {
	h.t.Helper()
	p := h.mustPlan(action, r)
	res, err := h.executeWith(context.Background(), action, r, p, core.ObjectOpConfirm{Action: action, TargetName: p.Confirmation.TargetName, AcknowledgeCurrentDatabase: p.Confirmation.CurrentDatabase})
	if err != nil {
		h.t.Fatalf("execute %s: %v", action, err)
	}
	return p, res
}
func (h *dcHarness) wantCode(err error, code string) {
	h.t.Helper()
	requireMutationCode(h.t, err, code)
}
func (h *dcHarness) completed(res core.DBCopyResult) {
	h.t.Helper()
	if res.Outcome != "completed" || res.Verification.State != "passed" {
		h.t.Fatalf("want completed and verified, got %#v", res)
	}
}
func (h *dcHarness) phaseStatus(res core.DBCopyResult, id string) string {
	for _, p := range res.Phases {
		if p.ID == id {
			return p.Status
		}
	}
	return "missing"
}

func (h *dcHarness) hooks(hooks *dbCopyHooks) { h.e.dcHooks = hooks }

func (h *dcHarness) schemaExists(name string) bool {
	h.t.Helper()
	q := "SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = " + sqlText(name)
	if h.c.Driver == "postgres" {
		q = "SELECT COUNT(*) FROM pg_namespace WHERE nspname = " + sqlText(name)
	}
	return h.text(q) == "1"
}

func (h *dcHarness) count(schema, table string) string {
	h.t.Helper()
	return h.text("SELECT COUNT(*) FROM " + h.q(schema, table))
}

func TestLiveDBCopy(t *testing.T) {
	for _, test := range []struct{ name, driver, variable string }{{"mysql", "mysql", "DBM_TEST_MYSQL_PORT"}, {"maria", "mysql", "DBM_TEST_MARIA_PORT"}, {"postgres", "postgres", "DBM_TEST_POSTGRES_PORT"}} {
		t.Run(test.name, func(t *testing.T) {
			raw := os.Getenv(test.variable)
			if raw == "" {
				t.Skip("OBJ-004 disposable TLS fixture required")
			}
			port, err := strconv.Atoi(raw)
			if err != nil {
				t.Fatal(err)
			}
			e, err := New(t.TempDir(), nil, WithCAFile(os.Getenv("DBM_TEST_CA_FILE")))
			if err != nil {
				t.Fatal(err)
			}
			c := core.Connection{Driver: test.driver, Host: "localhost", Port: port, Database: "probe", Username: "root", Password: "public-b1-fixture"}
			if c.Driver == "postgres" {
				c.Username = "postgres"
			}
			h := &dcHarness{t: t, e: e, c: c}
			if c.Driver == "mysql" {
				t.Run("copy", func(t *testing.T) { dcMySQLCopy(&dcHarness{t: t, e: e, c: c}, test.name == "maria") })
				t.Run("rename", func(t *testing.T) { dcMySQLRename(&dcHarness{t: t, e: e, c: c}) })
				t.Run("guards", func(t *testing.T) { dcMySQLRenameGuards(&dcHarness{t: t, e: e, c: c}) })
				t.Run("mixed", func(t *testing.T) { dcMySQLMixedSchema(&dcHarness{t: t, e: e, c: c}) })
				t.Run("fingerprint", func(t *testing.T) { dcMySQLFingerprint(&dcHarness{t: t, e: e, c: c}, test.name == "maria") })
				t.Run("partial", func(t *testing.T) { dcMySQLPartial(&dcHarness{t: t, e: e, c: c}) })
				t.Run("rights", func(t *testing.T) { dcMySQLRights(&dcHarness{t: t, e: e, c: c}) })
			} else {
				t.Run("schema", func(t *testing.T) { dcPostgresSchema(&dcHarness{t: t, e: e, c: c}) })
				t.Run("database", func(t *testing.T) { dcPostgresDatabase(&dcHarness{t: t, e: e, c: c}) })
				t.Run("rights", func(t *testing.T) { dcPostgresRights(&dcHarness{t: t, e: e, c: c}) })
				t.Run("default-privileges", func(t *testing.T) { dcPostgresDefaultPrivileges(&dcHarness{t: t, e: e, c: c}) })
			}
			_ = h
		})
	}
}

// dcSeedMySQL creates a source database with every object kind.
func dcSeedMySQL(h *dcHarness, name string) {
	h.t.Helper()
	d := h.q(name)
	h.exec("DROP DATABASE IF EXISTS " + d)
	h.exec("CREATE DATABASE " + d + " CHARACTER SET utf8mb4 COLLATE utf8mb4_bin")
	h.exec("CREATE TABLE " + d + ".parent (id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(40) NOT NULL, note TEXT, raw BLOB, UNIQUE KEY uq_name (name)) ENGINE=InnoDB")
	h.exec("CREATE TABLE " + d + ".child (id INT AUTO_INCREMENT PRIMARY KEY, pid INT NOT NULL, qty INT, total INT GENERATED ALWAYS AS (qty * 2) STORED, CONSTRAINT fk_child_parent FOREIGN KEY (pid) REFERENCES " + d + ".parent (id) ON DELETE CASCADE) ENGINE=InnoDB")
	h.exec("CREATE TABLE " + d + ".audit (id INT AUTO_INCREMENT PRIMARY KEY, msg VARCHAR(100)) ENGINE=InnoDB")
	h.exec("CREATE TABLE " + d + ".`odd `` tbl` (v VARCHAR(10)) ENGINE=InnoDB")
	h.exec("INSERT INTO " + d + ".parent (name, note, raw) VALUES ('ä 😀', NULL, X'00FF'), ('b', 'x', NULL), ('c', '', X'')")
	h.exec("INSERT INTO " + d + ".parent (id, name) VALUES (4, 'gap')")
	h.exec("DELETE FROM " + d + ".parent WHERE id = 4")
	h.exec("CREATE TRIGGER " + d + ".tr_child_bi BEFORE INSERT ON " + d + ".child FOR EACH ROW SET NEW.qty = NEW.qty + 100")
	h.exec("INSERT INTO " + d + ".child (pid, qty) VALUES (1, 1), (1, 2), (2, 3), (3, 4)")
	h.exec("INSERT INTO " + d + ".`odd `` tbl` VALUES ('q')")
	h.exec("CREATE VIEW " + d + ".v_sum AS SELECT p.name AS name, COUNT(c.id) AS n FROM " + d + ".parent p LEFT JOIN " + d + ".child c ON c.pid = p.id GROUP BY p.name")
	// v1_dep sorts before v_sum: the retry of dependent views is exercised.
	h.exec("CREATE VIEW " + d + ".v1_dep AS SELECT name FROM " + d + ".v_sum")
	h.exec("CREATE FUNCTION " + d + ".fn_double (x INT) RETURNS INT DETERMINISTIC RETURN x * 2")
	h.exec("CREATE PROCEDURE " + d + ".pr_log (IN m VARCHAR(100)) INSERT INTO audit (msg) VALUES (m)")
	h.exec("CREATE EVENT " + d + ".ev_daily ON SCHEDULE EVERY 1 DAY STARTS CURRENT_TIMESTAMP + INTERVAL 1 DAY DO INSERT INTO audit (msg) VALUES ('event')")
}

func (h *dcHarness) myEventStatus(schema, name string) string {
	return h.text("SELECT COALESCE(MAX(STATUS), 'none') FROM information_schema.EVENTS WHERE EVENT_SCHEMA = " + sqlText(schema) + " AND EVENT_NAME = " + sqlText(name))
}

func dcMySQLCopy(h *dcHarness, maria bool) {
	t := h.t
	dcSeedMySQL(h, "dc_src")
	for _, n := range []string{"dc_dst", "dc_struct", "dc_noviews"} {
		h.exec("DROP DATABASE IF EXISTS " + h.q(n))
	}
	srcAudit := h.count("dc_src", "audit")

	// Validation and plan errors, nothing is written.
	_, err := h.plan(core.OpDatabaseCopy, core.DBCopyRequest{Connection: h.c, Source: sp("dc_src")})
	h.wantCode(err, "invalid_object_op")
	for _, bad := range []string{"mysql", "information_schema", "a/b", "a.b", " lead", strings.Repeat("x", 65), ""} {
		_, err = h.plan(core.OpDatabaseCopy, h.req("dc_src", bad))
		h.wantCode(err, "invalid_object_op")
	}
	_, err = h.plan(core.OpDatabaseCopy, h.req("dc_missing", "dc_dst"))
	h.wantCode(err, "object_not_found")
	_, err = h.plan(core.OpDatabaseCopy, h.req("dc_src", "dc_src"))
	h.wantCode(err, "invalid_object_op")
	_, err = h.plan(core.OpDatabaseCopy, h.req("dc_src", "probe"))
	h.wantCode(err, "object_exists")
	bad := h.req("dc_src", "dc_dst")
	bad.Scope = sp("schema")
	_, err = h.plan(core.OpDatabaseCopy, bad)
	h.wantCode(err, "invalid_object_op")
	bad = h.req("dc_src", "dc_dst")
	bad.Content = sp("data")
	_, err = h.plan(core.OpDatabaseCopy, bad)
	h.wantCode(err, "invalid_object_op")
	bad = h.req("dc_src", "dc_dst")
	bad.Resume = bp(true)
	_, err = h.plan(core.OpDatabaseCopy, bad) // resume needs an existing target
	h.wantCode(err, "object_not_found")
	bad = h.req("dc_src", "dc_dst")
	bad.Include = &core.DBCopyInclude{Views: bp(false)}
	if _, err = h.plan(core.OpDatabaseRename, bad); err == nil {
		t.Fatal("rename accepted include")
	}

	// The plan: exact statements, deterministic digest, no write.
	p := h.mustPlan(core.OpDatabaseCopy, h.req("dc_src", "dc_dst"))
	p2 := h.mustPlan(core.OpDatabaseCopy, h.req("dc_src", "dc_dst"))
	if p.PlanSHA256 != p2.PlanSHA256 || !p.Executable || p.Atomic || p.Confirmation.Destructive || p.Confirmation.TargetName != "" {
		t.Fatalf("plan %#v", p)
	}
	if h.schemaExists("dc_dst") {
		t.Fatal("plan created the target")
	}
	joined := strings.Join(p.Statements, "\n")
	for _, want := range []string{"CREATE DATABASE `dc_dst`", "CREATE TABLE `dc_dst`.`parent` LIKE `dc_src`.`parent`", "ADD CONSTRAINT `fk_child_parent`", "REFERENCES `dc_dst`.`parent`", "VIEW `dc_dst`.`v_sum` AS", "`dc_dst`.`v_sum`", dcAutoIncrement} {
		if !strings.Contains(joined, want) {
			t.Fatalf("plan lacks %q:\n%s", want, joined)
		}
	}
	if strings.Contains(strings.Join(p.Statements[1:], "\n"), "`dc_src`.`v") {
		t.Fatal("a view still points to the source")
	}
	if p.Estimate.Tables != 4 || p.Estimate.Views != 2 || p.Estimate.Routines != 2 || p.Estimate.Triggers != 1 || p.Estimate.Events != 1 || len(p.Warnings) < 3 {
		t.Fatalf("estimate %#v", p.Estimate)
	}
	dumpDBCopy(t, "plan", p)

	// Confirmation and digest are enforced before anything is written.
	r := h.req("dc_src", "dc_dst")
	_, err = h.executeWith(context.Background(), core.OpDatabaseCopy, r, p, core.ObjectOpConfirm{Action: core.OpDatabaseRename})
	h.wantCode(err, "confirmation_mismatch")
	wrong := p
	wrong.PlanSHA256 = strings.Repeat("0", 64)
	_, err = h.executeWith(context.Background(), core.OpDatabaseCopy, r, wrong, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	h.wantCode(err, "plan_mismatch")
	wrong.PlanSHA256 = "xyz"
	_, err = h.executeWith(context.Background(), core.OpDatabaseCopy, r, wrong, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	h.wantCode(err, "invalid_object_op")
	if h.schemaExists("dc_dst") {
		t.Fatal("a refused request created the target")
	}

	// Busy guard: a second writer on the same names is refused without burning the plan.
	keys := dcBusyKeys(h.c, &dcState{driver: "mysql", scope: "database", source: "dc_src", target: "dc_dst"})
	if !h.e.copying.acquire(keys...) {
		t.Fatal("busy acquire")
	}
	_, err = h.executeWith(context.Background(), core.OpDatabaseCopy, r, p, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	h.wantCode(err, "database_busy")
	h.e.copying.release(keys...)

	// Execute.
	res, err := h.executeWith(context.Background(), core.OpDatabaseCopy, r, p, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	if err != nil {
		t.Fatal(err)
	}
	h.completed(res)
	dumpDBCopy(t, "result", res)
	if res.TargetState != "complete" || res.SourceState != "intact" || res.Atomic || res.CanResume || res.StatementsExecuted != res.StatementsTotal || res.StatementsTotal != len(p.Statements) {
		t.Fatalf("result %#v", res)
	}
	for _, id := range []string{"create_database", "tables", "data", "foreign_keys", "routines", "views", "triggers", "events", "verify"} {
		if h.phaseStatus(res, id) != "done" {
			t.Fatalf("phase %s: %#v", id, res.Phases)
		}
	}
	if res.Verification.TablesCompared != 4 || len(res.Verification.Mismatches) != 0 {
		t.Fatalf("verification %#v", res.Verification)
	}
	for _, table := range []string{"parent", "child", "audit", "odd ` tbl"} {
		if h.count("dc_src", table) != h.count("dc_dst", table) {
			t.Fatalf("row count of %s differs", table)
		}
	}
	if h.text("SELECT DEFAULT_COLLATION_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = 'dc_dst'") != "utf8mb4_bin" {
		t.Fatal("collation not copied")
	}
	if h.text("SELECT COUNT(*) FROM information_schema.TABLE_CONSTRAINTS WHERE TABLE_SCHEMA = 'dc_dst' AND CONSTRAINT_TYPE = 'FOREIGN KEY'") != "1" ||
		h.text("SELECT REFERENCED_TABLE_SCHEMA FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA = 'dc_dst' AND CONSTRAINT_NAME = 'fk_child_parent'") != "dc_dst" {
		t.Fatal("foreign key not rebuilt against the copy")
	}
	if h.text("SELECT name FROM "+h.q("dc_dst", "parent")+" WHERE id = 1") != "ä 😀" || h.text("SELECT HEX(raw) FROM "+h.q("dc_dst", "parent")+" WHERE id = 1") != "00FF" {
		t.Fatal("data not byte exact")
	}
	if h.text("SELECT total FROM "+h.q("dc_dst", "child")+" WHERE id = 2") != "204" {
		t.Fatal("generated column")
	}
	if h.text("SELECT COUNT(*) FROM "+h.q("dc_dst", "v1_dep")) != "3" || h.text("SELECT "+h.q("dc_dst", "fn_double")+"(4)") != "8" {
		t.Fatal("views or function")
	}
	if h.text("SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = 'dc_dst'") != "2" {
		t.Fatal("routines")
	}
	// The trigger of the copy is attached to the copy's table.
	h.exec("INSERT INTO " + h.q("dc_dst", "child") + " (pid, qty) VALUES (1, 9)")
	if h.text("SELECT qty FROM "+h.q("dc_dst", "child")+" WHERE id = 5") != "109" || h.count("dc_src", "child") != "4" || h.count("dc_src", "audit") != srcAudit {
		t.Fatal("trigger of the copy")
	}
	// The event of the copy is disabled, the source event is untouched.
	if h.myEventStatus("dc_dst", "ev_daily") != "DISABLED" || h.myEventStatus("dc_src", "ev_daily") != "ENABLED" {
		t.Fatal("event state")
	}
	// The AUTO_INCREMENT counter continues after the gap of the source.
	h.exec("INSERT INTO " + h.q("dc_dst", "parent") + " (name) VALUES ('next')")
	if h.text("SELECT id FROM "+h.q("dc_dst", "parent")+" WHERE name = 'next'") != "5" {
		t.Fatal("auto increment counter")
	}
	// The plan is single use, also after success.
	_, err = h.executeWith(context.Background(), core.OpDatabaseCopy, r, p, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	if err == nil {
		t.Fatal("a consumed plan ran again")
	}

	// Structure only.
	sr := h.req("dc_src", "dc_struct")
	sr.Content = sp("structure")
	sp1, sres := h.run(core.OpDatabaseCopy, sr)
	h.completed(sres)
	if sp1.Content != "structure" || h.count("dc_struct", "parent") != "0" || h.phaseStatus(sres, "data") != "missing" {
		t.Fatalf("structure copy %#v", sres)
	}
	h.exec("INSERT INTO " + h.q("dc_struct", "parent") + " (name) VALUES ('first')")
	if h.text("SELECT id FROM "+h.q("dc_struct", "parent")+" WHERE name = 'first'") != "1" {
		t.Fatal("structure copy keeps the counter")
	}

	// Object kinds can be left out.
	nr := h.req("dc_src", "dc_noviews")
	nr.Include = &core.DBCopyInclude{Views: bp(false), Events: bp(false), Triggers: bp(false)}
	np, nres := h.run(core.OpDatabaseCopy, nr)
	h.completed(nres)
	if h.text("SELECT COUNT(*) FROM information_schema.VIEWS WHERE TABLE_SCHEMA = 'dc_noviews'") != "0" || h.myEventStatus("dc_noviews", "ev_daily") != "none" ||
		h.text("SELECT COUNT(*) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = 'dc_noviews'") != "0" || h.text("SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = 'dc_noviews'") != "2" {
		t.Fatal("include options")
	}
	skipped := 0
	for _, o := range np.Objects {
		if o.Action == "skip_option" {
			skipped++
		}
	}
	if skipped != 4 {
		t.Fatalf("skipped objects %d", skipped)
	}

	// An unchanged source stays unchanged.
	if h.count("dc_src", "parent") != "3" || h.myEventStatus("dc_src", "ev_daily") != "ENABLED" {
		t.Fatal("source changed by a copy")
	}
	for _, n := range []string{"dc_dst", "dc_struct", "dc_noviews", "dc_src"} {
		h.exec("DROP DATABASE " + h.q(n))
	}
	_ = maria
}

func dcMySQLRename(h *dcHarness) {
	t := h.t
	for _, n := range []string{"dc_ren", "dc_ren2", "dc_ren3", "dc_ren_to"} {
		h.exec("DROP DATABASE IF EXISTS " + h.q(n))
	}
	dcSeedMySQL(h, "dc_ren")
	r := h.req("dc_ren", "dc_ren_to")
	p := h.mustPlan(core.OpDatabaseRename, r)
	if !p.Confirmation.Destructive || p.Confirmation.TargetName != "dc_ren" || p.Confirmation.CurrentDatabase || !p.Executable {
		t.Fatalf("rename plan %#v", p)
	}
	all := strings.Join(p.Statements, "\n")
	if !strings.Contains(all, "LOCK TABLES") || !strings.Contains(all, "DROP DATABASE `dc_ren`") || !strings.Contains(all, "ALTER EVENT `dc_ren_to`.`ev_daily` ENABLE") {
		t.Fatalf("rename statements %v", p.Statements)
	}
	dumpDBCopy(t, "plan-rename", p)

	// The typed source name is required; nothing happens without it.
	_, err := h.executeWith(context.Background(), core.OpDatabaseRename, r, p, core.ObjectOpConfirm{Action: core.OpDatabaseRename})
	h.wantCode(err, "confirmation_mismatch")
	_, err = h.executeWith(context.Background(), core.OpDatabaseRename, r, p, core.ObjectOpConfirm{Action: core.OpDatabaseRename, TargetName: "dc_ren_to"})
	h.wantCode(err, "confirmation_mismatch")
	if h.schemaExists("dc_ren_to") || !h.schemaExists("dc_ren") {
		t.Fatal("a refused rename changed state")
	}

	// A concurrent write between verification and the lock is detected: source stays, nothing is dropped.
	h.hooks(&dbCopyHooks{beforeLock: func() { h.exec("INSERT INTO " + h.q("dc_ren", "parent") + " (name) VALUES ('late')") }})
	_, res := h.run(core.OpDatabaseRename, r)
	h.hooks(nil)
	if res.Outcome != "partial" || res.SourceState != "intact" || res.TargetState == "renamed" || res.Verification.State != "failed" || !h.schemaExists("dc_ren") || h.count("dc_ren", "parent") != "4" {
		t.Fatalf("late write: %#v", res)
	}
	dumpDBCopy(t, "result-partial", res)
	if h.phaseStatus(res, "drop_source") != "failed" || h.phaseStatus(res, "enable_events") != "not_started" && h.phaseStatus(res, "enable_events") != "skipped" {
		t.Fatalf("phases %#v", res.Phases)
	}
	if h.text("SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = 'dc_ren'") == "0" {
		t.Fatal("source tables were dropped")
	}
	if h.myEventStatus("dc_ren_to", "ev_daily") != "DISABLED" {
		t.Fatal("events of the incomplete target must stay disabled")
	}
	h.exec("DROP DATABASE " + h.q("dc_ren_to"))

	// A new object in the source after planning is detected as a source change.
	h.hooks(&dbCopyHooks{beforeLock: func() {
		h.exec("CREATE TABLE " + h.q("dc_ren", "late_table") + " (id INT)")
	}})
	_, res = h.run(core.OpDatabaseRename, r)
	h.hooks(nil)
	if res.Outcome != "partial" || res.Reason != "source_changed" || res.SourceState != "intact" || res.TargetState != "complete" || !h.schemaExists("dc_ren") {
		t.Fatalf("source change: %#v", res)
	}
	h.exec("DROP TABLE " + h.q("dc_ren", "late_table"))
	h.exec("DROP DATABASE " + h.q("dc_ren_to"))

	// The real rename.
	p, res = h.run(core.OpDatabaseRename, r)
	h.completed(res)
	dumpDBCopy(t, "result-rename", res)
	if res.TargetState != "renamed" || res.SourceState != "removed" || !res.Verification.Checksums || res.Verification.TablesCompared != 4 || res.CanResume {
		t.Fatalf("rename result %#v", res)
	}
	for _, id := range []string{"create_database", "tables", "data", "foreign_keys", "routines", "views", "triggers", "events", "verify", "drop_source", "enable_events"} {
		if h.phaseStatus(res, id) != "done" {
			t.Fatalf("phase %s: %#v", id, res.Phases)
		}
	}
	if h.schemaExists("dc_ren") || !h.schemaExists("dc_ren_to") {
		t.Fatal("rename left the wrong databases")
	}
	if h.count("dc_ren_to", "parent") != "4" || h.count("dc_ren_to", "child") != "4" || h.text("SELECT COUNT(*) FROM "+h.q("dc_ren_to", "v1_dep")) != "4" {
		t.Fatal("renamed data")
	}
	// The event of the source was enabled and is enabled again in the renamed database.
	if h.myEventStatus("dc_ren_to", "ev_daily") != "ENABLED" {
		t.Fatal("event not enabled after rename")
	}
	h.exec("DROP DATABASE " + h.q("dc_ren_to"))

	// A cross database foreign key into the source blocks the rename in the plan.
	dcSeedMySQL(h, "dc_ren2")
	h.exec("DROP DATABASE IF EXISTS dc_ren3")
	h.exec("CREATE DATABASE dc_ren3")
	h.exec("CREATE TABLE dc_ren3.refs (pid INT, FOREIGN KEY (pid) REFERENCES " + h.q("dc_ren2", "parent") + " (id)) ENGINE=InnoDB")
	bp2 := h.mustPlan(core.OpDatabaseRename, h.req("dc_ren2", "dc_ren_to"))
	if bp2.Executable || len(bp2.Blockers) == 0 || len(bp2.Dependencies) == 0 {
		t.Fatalf("blockers %#v", bp2)
	}
	res, err = h.executeWith(context.Background(), core.OpDatabaseRename, h.req("dc_ren2", "dc_ren_to"), bp2, core.ObjectOpConfirm{Action: core.OpDatabaseRename, TargetName: "dc_ren2"})
	if err != nil || res.Outcome != "rejected" || res.Reason != "blocked" || h.schemaExists("dc_ren_to") {
		t.Fatalf("blocked rename %#v %v", res, err)
	}
	// The same database can be copied in spite of the foreign key.
	cp, cres := h.run(core.OpDatabaseCopy, h.req("dc_ren2", "dc_ren_to"))
	h.completed(cres)
	if !cp.Executable {
		t.Fatal("copy blocked")
	}
	for _, n := range []string{"dc_ren3", "dc_ren2", "dc_ren_to"} {
		h.exec("DROP DATABASE IF EXISTS " + h.q(n))
	}
}

// dcMySQLPartial proves honest partial states: failed objects, resume, cancellation, unknown outcome.
func dcMySQLPartial(h *dcHarness) {
	t := h.t
	for _, n := range []string{"dc_part", "dc_part_to", "dc_part_ren"} {
		h.exec("DROP DATABASE IF EXISTS " + h.q(n))
	}
	dcSeedMySQL(h, "dc_part")
	r := h.req("dc_part", "dc_part_to")

	// A table that disappears from the target makes the views fail: partial, with the cause per object.
	h.hooks(&dbCopyHooks{beforeStep: func(phase, kind, name string) {
		if phase == "views" && name == "v_sum" {
			h.exec("DROP TABLE " + h.q("dc_part_to", "child"))
		}
	}})
	_, res := h.run(core.OpDatabaseCopy, r)
	h.hooks(nil)
	if res.Outcome != "partial" || res.Reason != "objects_failed" || res.TargetState != "partial" || res.SourceState != "intact" || !res.CanResume || len(res.Failures) < 2 {
		t.Fatalf("partial result %#v", res)
	}
	dumpDBCopy(t, "result-partial-objects", res)
	if h.phaseStatus(res, "views") != "failed" || h.phaseStatus(res, "tables") != "done" || h.phaseStatus(res, "verify") != "done" && h.phaseStatus(res, "verify") != "failed" {
		t.Fatalf("phases %#v", res.Phases)
	}
	if res.Verification.State != "failed" {
		t.Fatalf("verification of a broken copy %#v", res.Verification)
	}
	for _, f := range res.Failures {
		if f.Reason == "" || f.Message == "" || strings.Contains(f.Message, "dc_part_to") {
			t.Fatalf("failure %#v", f)
		}
	}

	// Resume completes the missing parts without touching the finished ones.
	rr := r
	rr.Resume = bp(true)
	rp := h.mustPlan(core.OpDatabaseCopy, rr)
	if !rp.Resume || !rp.Executable {
		t.Fatalf("resume plan %#v", rp)
	}
	skip := 0
	for _, o := range rp.Objects {
		if o.Action == "skip_complete" {
			skip++
		}
	}
	if skip < 2 {
		t.Fatalf("resume plan reuses nothing: %#v", rp.Objects)
	}
	rres, err := h.executeWith(context.Background(), core.OpDatabaseCopy, rr, rp, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	if err != nil {
		t.Fatal(err)
	}
	h.completed(rres)
	if h.count("dc_part_to", "child") != "4" || h.text("SELECT COUNT(*) FROM "+h.q("dc_part_to", "v1_dep")) != "3" {
		t.Fatalf("resumed copy %#v", rres)
	}
	dumpDBCopy(t, "result-resumed", rres)

	// A rename whose copy is incomplete never drops the source.
	h.exec("DROP DATABASE " + h.q("dc_part_to"))
	h.hooks(&dbCopyHooks{beforeStep: func(phase, kind, name string) {
		if phase == "views" && name == "v_sum" {
			h.exec("DROP TABLE " + h.q("dc_part_ren", "child"))
		}
	}})
	rn := h.req("dc_part", "dc_part_ren")
	_, res = h.run(core.OpDatabaseRename, rn)
	h.hooks(nil)
	if res.Outcome != "partial" || res.SourceState != "intact" || h.phaseStatus(res, "drop_source") != "skipped" || !h.schemaExists("dc_part") || h.count("dc_part", "child") != "4" {
		t.Fatalf("rename with failed objects %#v", res)
	}
	h.exec("DROP DATABASE " + h.q("dc_part_ren"))

	// Cancellation between steps: partial, reported per phase, nothing is retried.
	ctx, cancel := context.WithCancel(context.Background())
	h.hooks(&dbCopyHooks{beforeStep: func(phase, kind, name string) {
		if phase == "data" && name == "child" {
			cancel()
		}
	}})
	cp := h.mustPlan(core.OpDatabaseCopy, r)
	res, err = h.executeWith(ctx, core.OpDatabaseCopy, r, cp, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	h.hooks(nil)
	if err != nil || res.Outcome != "partial" || res.Reason != "canceled" || res.TargetState != "partial" || !res.CanResume || h.phaseStatus(res, "data") != "failed" || h.phaseStatus(res, "views") != "not_started" {
		t.Fatalf("canceled copy %#v %v", res, err)
	}
	dumpDBCopy(t, "result-canceled", res)
	if h.schemaExists("dc_part_to") && h.count("dc_part_to", "child") != "0" {
		t.Fatal("child was filled after cancel")
	}
	// A consumed plan cannot be replayed after a partial run.
	_, err = h.executeWith(context.Background(), core.OpDatabaseCopy, r, cp, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	if err == nil {
		t.Fatal("consumed plan accepted again")
	}
	h.exec("DROP DATABASE IF EXISTS " + h.q("dc_part_to"))

	// A time limit in the middle of a statement leaves the outcome unknown (a slow trigger keeps the copy busy).
	h.exec("DROP DATABASE IF EXISTS dc_slow")
	h.exec("DROP DATABASE IF EXISTS dc_slow_to")
	h.exec("CREATE DATABASE dc_slow")
	h.exec("CREATE TABLE dc_slow.t (id INT PRIMARY KEY, v VARCHAR(20)) ENGINE=InnoDB")
	h.exec("INSERT INTO dc_slow.t VALUES " + strings.TrimSuffix(strings.Repeat("(1, 'x'),", 1), ",") + ", (2, 'x'), (3, 'x'), (4, 'x'), (5, 'x'), (6, 'x'), (7, 'x'), (8, 'x'), (9, 'x'), (10, 'x')")
	slow := h.req("dc_slow", "dc_slow_to")
	sp2 := h.mustPlan(core.OpDatabaseCopy, slow)
	slow.TimeoutMS = 1500
	h.hooks(&dbCopyHooks{beforeStep: func(phase, kind, name string) {
		if phase == "data" {
			h.exec("CREATE TRIGGER dc_slow_to.slowtrg BEFORE INSERT ON dc_slow_to.t FOR EACH ROW SET NEW.v = IF(SLEEP(1) = 0, NEW.v, NEW.v)")
		}
	}})
	started := time.Now()
	res, err = h.executeWith(context.Background(), core.OpDatabaseCopy, slow, sp2, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	h.hooks(nil)
	if err != nil || res.Outcome != "outcome_unknown" || res.Reason != "timeout" || res.SourceState != "intact" || res.TargetState != "unknown" || h.phaseStatus(res, "data") != "unknown" || time.Since(started) > 10*time.Second {
		t.Fatalf("time limit: %#v %v", res, err)
	}
	dumpDBCopy(t, "result-timeout", res)
	time.Sleep(time.Second)
	h.exec("DROP DATABASE IF EXISTS dc_slow_to")
	h.exec("DROP DATABASE IF EXISTS dc_slow")
	h.exec("DROP DATABASE IF EXISTS " + h.q("dc_part"))
}

func dcMySQLRights(h *dcHarness) {
	t := h.t
	dcSeedMySQL(h, "dc_rights")
	h.exec("DROP USER IF EXISTS 'dc_ro'@'%'")
	h.exec("CREATE USER 'dc_ro'@'%' IDENTIFIED BY 'public-dc-fixture'")
	h.exec("GRANT SELECT ON `dc_rights`.* TO 'dc_ro'@'%'")
	limited := h
	lc := h.c
	lc.Username, lc.Password, lc.Database = "dc_ro", "public-dc-fixture", "dc_rights"
	limited = &dcHarness{t: t, e: h.e, c: lc}
	r := limited.req("dc_rights", "dc_rights_to")
	p, err := limited.plan(core.OpDatabaseCopy, r)
	if err != nil {
		t.Fatal(err)
	}
	res, err := limited.executeWith(context.Background(), core.OpDatabaseCopy, r, p, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	if err != nil || res.Outcome != "rejected" || res.Reason != "permission_denied" || h.schemaExists("dc_rights_to") {
		t.Fatalf("limited user %#v %v", res, err)
	}
	if strings.Contains(res.Message, "dc_ro") || strings.Contains(res.Message, "public-dc-fixture") {
		t.Fatal("message leaks account data")
	}
	dumpDBCopy(t, "result-rejected", res)
	h.exec("DROP USER 'dc_ro'@'%'")
	h.exec("DROP DATABASE `dc_rights`")
}

const dcPGSeed = `
CREATE TABLE %[1]s.parent (id serial PRIMARY KEY, name text NOT NULL UNIQUE, note text, raw bytea, CHECK (length(name) > 0));
CREATE TABLE %[1]s.child (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, pid integer NOT NULL REFERENCES %[1]s.parent (id) ON DELETE CASCADE, qty integer, total integer GENERATED ALWAYS AS (qty * 2) STORED);
CREATE TABLE %[1]s.audit (id serial PRIMARY KEY, msg text);
CREATE TABLE %[1]s."odd "" tbl" (v text);
CREATE FUNCTION %[1]s.fn_double(x integer) RETURNS integer LANGUAGE sql IMMUTABLE AS 'SELECT x * 2';
CREATE FUNCTION %[1]s.bump() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.qty := NEW.qty + 100; RETURN NEW; END $$;
CREATE TRIGGER tr_child_bi BEFORE INSERT ON %[1]s.child FOR EACH ROW EXECUTE FUNCTION %[1]s.bump();
INSERT INTO %[1]s.parent (name, note, raw) VALUES ('ä 😀', NULL, '\x00ff'), ('b', 'x', NULL), ('c', '', '\x');
INSERT INTO %[1]s.parent (id, name) VALUES (10, 'gap');
DELETE FROM %[1]s.parent WHERE id = 10;
INSERT INTO %[1]s.child (pid, qty) VALUES (1, 1), (1, 2), (2, 3), (3, 4);
INSERT INTO %[1]s."odd "" tbl" VALUES ('q');
CREATE VIEW %[1]s.v_sum AS SELECT p.name, count(c.id) AS n FROM %[1]s.parent p LEFT JOIN %[1]s.child c ON c.pid = p.id GROUP BY p.name;
CREATE VIEW %[1]s.v1_dep AS SELECT name FROM %[1]s.v_sum;
`

func dcSeedPostgres(h *dcHarness, name string) {
	h.t.Helper()
	q := h.q(name)
	h.exec("DROP SCHEMA IF EXISTS " + q + " CASCADE")
	h.exec("CREATE SCHEMA " + q)
	stmts := strings.Split(strings.TrimSpace(strings.ReplaceAll(dcPGSeed, "%[1]s", q)), ";\n")
	// $$ bodies contain semicolons: re-join the function with the plpgsql body.
	var joined []string
	for _, s := range stmts {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if len(joined) > 0 && strings.Count(joined[len(joined)-1], "$$")%2 == 1 {
			joined[len(joined)-1] += ";\n" + s
			continue
		}
		joined = append(joined, s)
	}
	for _, s := range joined {
		h.exec(strings.TrimSuffix(s, ";"))
	}
}

func dcPostgresSchema(h *dcHarness) {
	t := h.t
	for _, n := range []string{"dc_src", "dc_dst", "dc_struct", "dc_ren", "dc_typed"} {
		h.exec("DROP SCHEMA IF EXISTS " + h.q(n) + " CASCADE")
	}
	dcSeedPostgres(h, "dc_src")
	req := func(src, dst string) core.DBCopyRequest {
		r := h.req(src, dst)
		r.Scope = sp("schema")
		return r
	}
	_, err := h.plan(core.OpDatabaseCopy, req("dc_missing", "dc_dst"))
	h.wantCode(err, "object_not_found")
	_, err = h.plan(core.OpDatabaseCopy, req("dc_src", "public"))
	h.wantCode(err, "object_exists")
	for _, bad := range []string{"pg_x", "information_schema", ""} {
		_, err = h.plan(core.OpDatabaseCopy, req("dc_src", bad))
		h.wantCode(err, "invalid_object_op")
	}
	bad := req("dc_src", "dc_dst")
	bad.Resume = bp(true)
	_, err = h.plan(core.OpDatabaseCopy, bad)
	h.wantCode(err, "invalid_object_op")

	p := h.mustPlan(core.OpDatabaseCopy, req("dc_src", "dc_dst"))
	if !p.Executable || !p.Atomic || p.Scope != "schema" || p.Confirmation.Destructive || len(p.Blockers) != 0 {
		t.Fatalf("plan %#v", p)
	}
	if h.schemaExists("dc_dst") {
		t.Fatal("plan created the schema")
	}
	dumpDBCopy(t, "plan", p)
	r := req("dc_src", "dc_dst")
	_, err = h.executeWith(context.Background(), core.OpDatabaseCopy, r, p, core.ObjectOpConfirm{Action: "other"})
	h.wantCode(err, "confirmation_mismatch")

	res, err := h.executeWith(context.Background(), core.OpDatabaseCopy, r, p, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	if err != nil {
		t.Fatal(err)
	}
	h.completed(res)
	dumpDBCopy(t, "result", res)
	if !res.Atomic || res.TargetState != "complete" || res.SourceState != "intact" || res.Verification.TablesCompared != 4 || !res.Verification.Checksums {
		t.Fatalf("result %#v", res)
	}
	for _, table := range []string{"parent", "child", "audit", "odd \" tbl"} {
		if h.count("dc_src", table) != h.count("dc_dst", table) {
			t.Fatalf("row count of %s", table)
		}
	}
	if h.text("SELECT name FROM "+h.q("dc_dst", "parent")+" WHERE id = 1") != "ä 😀" || h.text("SELECT encode(raw, 'hex') FROM "+h.q("dc_dst", "parent")+" WHERE id = 1") != "00ff" {
		t.Fatal("data not exact")
	}
	if h.text("SELECT total FROM "+h.q("dc_dst", "child")+" WHERE id = 2") != "204" || h.text("SELECT "+h.q("dc_dst", "fn_double")+"(4)") != "8" || h.text("SELECT count(*) FROM "+h.q("dc_dst", "v1_dep")) != "3" {
		t.Fatal("generated column, function or views")
	}
	if h.text("SELECT count(*) FROM pg_constraint c JOIN pg_namespace n ON n.oid = c.connamespace WHERE n.nspname = 'dc_dst' AND c.contype = 'f' AND c.confrelid = 'dc_dst.parent'::regclass") != "1" {
		t.Fatal("foreign key points to the source")
	}
	// Triggers and sequences of the copy are independent of the source.
	h.exec("INSERT INTO " + h.q("dc_dst", "child") + " (pid, qty) VALUES (1, 9)")
	h.exec("INSERT INTO " + h.q("dc_dst", "parent") + " (name) VALUES ('next')")
	if h.text("SELECT qty FROM "+h.q("dc_dst", "child")+" WHERE id = 5") != "109" || h.count("dc_src", "child") != "4" || h.text("SELECT id FROM "+h.q("dc_dst", "parent")+" WHERE name = 'next'") != "4" || h.text("SELECT max(id) FROM "+h.q("dc_dst", "child")) != "5" {
		t.Fatal("trigger or counters of the copy")
	}

	// Structure only.
	sr := req("dc_src", "dc_struct")
	sr.Content = sp("structure")
	_, sres := h.run(core.OpDatabaseCopy, sr)
	h.completed(sres)
	if h.count("dc_struct", "parent") != "0" || h.text("SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'dc_struct'") != "2" {
		t.Fatal("structure copy")
	}

	// A conflicting schema appearing before the first statement is a definite refusal: nothing changes.
	h.hooks(&dbCopyHooks{beforeStep: func(phase, kind, name string) {
		if phase == "create_schema" {
			h.exec("CREATE SCHEMA " + h.q("dc_race"))
		}
	}})
	h.exec("DROP SCHEMA IF EXISTS dc_race")
	_, res = h.run(core.OpDatabaseCopy, req("dc_src", "dc_race"))
	h.hooks(nil)
	if res.Outcome != "rejected" || res.TargetState != "absent" || res.SourceState != "intact" || !res.Atomic || h.phaseStatus(res, "create_schema") != "failed" || h.phaseStatus(res, "tables") != "not_started" {
		t.Fatalf("race %#v", res)
	}
	dumpDBCopy(t, "result-rejected", res)
	h.exec("DROP SCHEMA dc_race CASCADE")

	// Cancel in the middle of the transaction: nothing remains, the outcome is not claimed to be known.
	ctx, cancel := context.WithCancel(context.Background())
	h.hooks(&dbCopyHooks{beforeStep: func(phase, kind, name string) {
		if phase == "data" && name == "child" {
			cancel()
		}
	}})
	cr := req("dc_src", "dc_cancel")
	cp := h.mustPlan(core.OpDatabaseCopy, cr)
	res, err = h.executeWith(ctx, core.OpDatabaseCopy, cr, cp, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	h.hooks(nil)
	if err != nil || res.Outcome != "outcome_unknown" || res.Reason != "canceled" {
		t.Fatalf("cancel %#v %v", res, err)
	}
	dumpDBCopy(t, "result-unknown", res)
	if h.schemaExists("dc_cancel") {
		t.Fatal("a canceled transaction left the schema behind")
	}

	// User defined types block the plan, an execute request is rejected without changes.
	h.exec("CREATE SCHEMA dc_typed")
	h.exec("CREATE TYPE dc_typed.mood AS ENUM ('a', 'b')")
	h.exec("CREATE TABLE dc_typed.t (m dc_typed.mood)")
	tp := h.mustPlan(core.OpDatabaseCopy, req("dc_typed", "dc_typed_to"))
	if tp.Executable || len(tp.Blockers) == 0 {
		t.Fatalf("typed plan %#v", tp)
	}
	res, err = h.executeWith(context.Background(), core.OpDatabaseCopy, req("dc_typed", "dc_typed_to"), tp, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	if err != nil || res.Outcome != "rejected" || res.Reason != "blocked" || h.schemaExists("dc_typed_to") {
		t.Fatalf("typed execute %#v %v", res, err)
	}

	// The schema public is not renamed (blocker) and copying it warns.
	pp := h.mustPlan(core.OpDatabaseRename, req("public", "dc_pub"))
	if pp.Executable || len(pp.Blockers) == 0 {
		t.Fatalf("public rename %#v", pp)
	}
	pc := h.mustPlan(core.OpDatabaseCopy, req("public", "dc_pub"))
	warned := false
	for _, w := range pc.Warnings {
		warned = warned || strings.Contains(w, "public")
	}
	if !warned {
		t.Fatalf("public copy lacks a warning %#v", pc.Warnings)
	}

	// Rename: one transactional statement.
	rp := h.mustPlan(core.OpDatabaseRename, req("dc_src", "dc_ren"))
	if !rp.Confirmation.Destructive || rp.Confirmation.TargetName != "dc_src" || !rp.Atomic || len(rp.Statements) != 1 || !strings.HasPrefix(rp.Statements[0], "ALTER SCHEMA") {
		t.Fatalf("rename plan %#v", rp)
	}
	dumpDBCopy(t, "plan-rename", rp)
	_, err = h.executeWith(context.Background(), core.OpDatabaseRename, req("dc_src", "dc_ren"), rp, core.ObjectOpConfirm{Action: core.OpDatabaseRename})
	h.wantCode(err, "confirmation_mismatch")
	if !h.schemaExists("dc_src") {
		t.Fatal("refused rename changed the schema")
	}
	res, err = h.executeWith(context.Background(), core.OpDatabaseRename, req("dc_src", "dc_ren"), rp, core.ObjectOpConfirm{Action: core.OpDatabaseRename, TargetName: "dc_src"})
	if err != nil {
		t.Fatal(err)
	}
	h.completed(res)
	dumpDBCopy(t, "result-rename", res)
	if res.TargetState != "renamed" || res.SourceState != "removed" || !res.Atomic || h.schemaExists("dc_src") || h.count("dc_ren", "parent") != "3" || h.text("SELECT count(*) FROM "+h.q("dc_ren", "v1_dep")) != "3" {
		t.Fatalf("rename %#v", res)
	}
	for _, n := range []string{"dc_dst", "dc_struct", "dc_ren", "dc_typed"} {
		h.exec("DROP SCHEMA IF EXISTS " + h.q(n) + " CASCADE")
	}
	_ = t
}

func dcPostgresDatabase(h *dcHarness) {
	t := h.t
	for _, n := range []string{"dc_dbsrc", "dc_dbcopy", "dc_dbren"} {
		h.exec("DROP DATABASE IF EXISTS " + h.q(n) + " WITH (FORCE)")
	}
	h.exec("CREATE DATABASE dc_dbsrc")
	srcConn := h.c
	srcConn.Database = "dc_dbsrc"
	sh := &dcHarness{t: t, e: h.e, c: srcConn}
	sh.exec("CREATE TABLE items (id serial PRIMARY KEY, name text)")
	sh.exec("INSERT INTO items (name) VALUES ('a'), ('b')")
	req := func(src, dst string) core.DBCopyRequest {
		r := h.req(src, dst)
		r.Scope = sp("database")
		return r
	}
	for _, bad := range []string{"postgres", "template0", "template1", "dc/x" + strings.Repeat("x", 70)} {
		_, err := h.plan(core.OpDatabaseCopy, req("dc_dbsrc", bad))
		h.wantCode(err, "invalid_object_op")
	}
	sr := req("dc_dbsrc", "dc_dbcopy")
	sr.Content = sp("structure")
	_, err := h.plan(core.OpDatabaseCopy, sr)
	h.wantCode(err, "invalid_object_op")
	sr = req("dc_dbsrc", "dc_dbcopy")
	sr.Include = &core.DBCopyInclude{Views: bp(false)}
	_, err = h.plan(core.OpDatabaseCopy, sr)
	h.wantCode(err, "invalid_object_op")
	_, err = h.plan(core.OpDatabaseCopy, req("dc_missing_db", "dc_dbcopy"))
	h.wantCode(err, "object_not_found")
	_, err = h.plan(core.OpDatabaseCopy, req("dc_dbsrc", "probe"))
	h.wantCode(err, "object_exists")

	p := h.mustPlan(core.OpDatabaseCopy, req("dc_dbsrc", "dc_dbcopy"))
	if !p.Executable || p.Scope != "database" || len(p.Statements) != 1 || !strings.Contains(p.Statements[0], "TEMPLATE") {
		t.Fatalf("plan %#v", p)
	}
	dumpDBCopy(t, "plan-database", p)

	// An open session on the source blocks the plan; the engine does not wait or kill.
	db, cleanup, err := h.e.open(context.Background(), srcConn)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	blocked := h.mustPlan(core.OpDatabaseCopy, req("dc_dbsrc", "dc_dbcopy"))
	if blocked.Executable || len(blocked.Blockers) == 0 {
		t.Fatalf("session did not block %#v", blocked)
	}
	res, err := h.executeWith(context.Background(), core.OpDatabaseCopy, req("dc_dbsrc", "dc_dbcopy"), blocked, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	if err != nil || res.Outcome != "rejected" || res.Reason != "blocked" {
		t.Fatalf("blocked execute %#v %v", res, err)
	}
	conn.Close()
	cleanup()
	// The server closes the backend asynchronously.
	for i := 0; i < 50 && h.text("SELECT count(*) FROM pg_stat_activity WHERE datname = 'dc_dbsrc'") != "0"; i++ {
		time.Sleep(100 * time.Millisecond)
	}

	r := req("dc_dbsrc", "dc_dbcopy")
	_, res = h.run(core.OpDatabaseCopy, r)
	h.completed(res)
	dumpDBCopy(t, "result-database", res)
	if res.TargetState != "complete" || res.SourceState != "intact" || res.Atomic || h.phaseStatus(res, "create_database") != "done" {
		t.Fatalf("result %#v", res)
	}
	cc := h.c
	cc.Database = "dc_dbcopy"
	ch := &dcHarness{t: t, e: h.e, c: cc}
	if ch.text("SELECT count(*) FROM items") != "2" || sh.text("SELECT count(*) FROM items") != "2" {
		t.Fatal("copied database content")
	}

	rr := req("dc_dbsrc", "dc_dbren")
	rp := h.mustPlan(core.OpDatabaseRename, rr)
	if !rp.Confirmation.Destructive || rp.Confirmation.TargetName != "dc_dbsrc" || !rp.Executable || !strings.HasPrefix(rp.Statements[0], "ALTER DATABASE") {
		t.Fatalf("rename plan %#v", rp)
	}
	_, err = h.executeWith(context.Background(), core.OpDatabaseRename, rr, rp, core.ObjectOpConfirm{Action: core.OpDatabaseRename})
	h.wantCode(err, "confirmation_mismatch")
	res, err = h.executeWith(context.Background(), core.OpDatabaseRename, rr, rp, core.ObjectOpConfirm{Action: core.OpDatabaseRename, TargetName: "dc_dbsrc"})
	if err != nil {
		t.Fatal(err)
	}
	h.completed(res)
	dumpDBCopy(t, "result-rename-database", res)
	if res.TargetState != "renamed" || res.SourceState != "removed" {
		t.Fatalf("rename %#v", res)
	}
	rc := h.c
	rc.Database = "dc_dbren"
	if (&dcHarness{t: t, e: h.e, c: rc}).text("SELECT count(*) FROM items") != "2" {
		t.Fatal("renamed database content")
	}
	// The connection database cannot be copied or renamed: the plan says so.
	cur := h.c
	cur.Database = "dc_dbren"
	curp, err := h.e.DatabaseCopyPlan(context.Background(), core.OpDatabaseRename, core.DBCopyRequest{Connection: cur, Source: sp("dc_dbren"), NewName: sp("dc_dbren2"), Scope: sp("database")})
	if err != nil || curp.Executable {
		t.Fatalf("connection database %#v %v", curp, err)
	}
	for _, n := range []string{"dc_dbsrc", "dc_dbcopy", "dc_dbren"} {
		h.exec("DROP DATABASE IF EXISTS " + h.q(n) + " WITH (FORCE)")
	}
}

// dcMySQLRenameGuards proves that definition changes and late objects keep the source (review W-1)
// and that a drop that has begun cannot be canceled halfway (review H-1, H-2).
func dcMySQLRenameGuards(h *dcHarness) {
	t := h.t
	reset := func() {
		for _, n := range []string{"dc_g", "dc_g_to"} {
			h.exec("DROP DATABASE IF EXISTS " + h.q(n))
		}
		dcSeedMySQL(h, "dc_g")
	}
	r := h.req("dc_g", "dc_g_to")
	kept := func(res core.DBCopyResult, reason string) {
		t.Helper()
		if res.Outcome != "partial" || res.Reason != reason || res.SourceState != "intact" || res.TargetState != "complete" || res.CanResume ||
			res.Verification.State != "failed" && reason == "source_changed" || strings.Contains(res.NextStep, "resume=true") || !h.schemaExists("dc_g") || h.count("dc_g", "parent") != "3" {
			t.Fatalf("source must stay: %#v", res)
		}
		if h.phaseStatus(res, "drop_source") != "failed" && h.phaseStatus(res, "drop_source") != "skipped" {
			t.Fatalf("phases %#v", res.Phases)
		}
	}
	for name, change := range map[string]func(){
		"index":  func() { h.exec("ALTER TABLE " + h.q("dc_g", "parent") + " ADD INDEX ix_note (note(10))") },
		"column": func() { h.exec("ALTER TABLE " + h.q("dc_g", "parent") + " MODIFY name VARCHAR(41) NOT NULL") },
		"procedure": func() {
			h.exec("DROP PROCEDURE " + h.q("dc_g", "pr_log"))
			h.exec("CREATE PROCEDURE " + h.q("dc_g", "pr_log") + " (IN m VARCHAR(100)) SELECT 2")
		},
		"view": func() {
			h.exec("ALTER VIEW " + h.q("dc_g", "v_sum") + " AS SELECT name, 0 AS n FROM " + h.q("dc_g", "parent"))
		},
		"trigger": func() {
			h.exec("DROP TRIGGER " + h.q("dc_g", "tr_child_bi"))
			h.exec("CREATE TRIGGER " + h.q("dc_g", "tr_child_bi") + " BEFORE INSERT ON " + h.q("dc_g", "child") + " FOR EACH ROW SET NEW.qty = NEW.qty + 1")
		},
		"event":         func() { h.exec("ALTER EVENT " + h.q("dc_g", "ev_daily") + " ON SCHEDULE EVERY 2 DAY") },
		"table_options": func() { h.exec("ALTER TABLE " + h.q("dc_g", "audit") + " COMMENT = 'changed'") },
	} {
		reset()
		change := change
		h.hooks(&dbCopyHooks{beforeLock: change})
		_, res := h.run(core.OpDatabaseRename, r)
		h.hooks(nil)
		if res.Reason != "source_changed" {
			t.Fatalf("%s: %#v", name, res)
		}
		kept(res, "source_changed")
		dumpDBCopy(t, "result-source-changed-"+name, res)
	}
	// A change after the first check, before the lock is taken: caught under the lock.
	reset()
	h.hooks(&dbCopyHooks{beforeStep: func(phase, kind, name string) {
		if phase == "drop_source" && kind == "tables" {
			h.exec("ALTER TABLE " + h.q("dc_g", "child") + " ADD INDEX ix_q (qty)")
		}
	}})
	_, res := h.run(core.OpDatabaseRename, r)
	h.hooks(nil)
	kept(res, "source_changed")
	// A table created in the window is never dropped with the database.
	reset()
	h.hooks(&dbCopyHooks{beforeStep: func(phase, kind, name string) {
		if phase == "drop_source" && kind == "tables" {
			h.exec("CREATE TABLE " + h.q("dc_g", "late") + " (id INT)")
			h.exec("INSERT INTO " + h.q("dc_g", "late") + " VALUES (1)")
		}
	}})
	_, res = h.run(core.OpDatabaseRename, r)
	h.hooks(nil)
	if res.Reason != "source_changed" || res.SourceState != "intact" || h.count("dc_g", "late") != "1" {
		t.Fatalf("late table: %#v", res)
	}
	// After the base tables are gone the last check still protects the database and what it holds.
	reset()
	h.hooks(&dbCopyHooks{beforeStep: func(phase, kind, name string) {
		if phase == "drop_source" && kind == "database" {
			h.exec("CREATE TABLE " + h.q("dc_g", "late2") + " (id INT)")
		}
	}})
	_, res = h.run(core.OpDatabaseRename, r)
	h.hooks(nil)
	if res.Outcome != "partial" || res.Reason != "source_changed" || res.SourceState != "partially_removed" || res.TargetState != "complete" || res.CanResume ||
		!h.schemaExists("dc_g") || h.count("dc_g", "late2") != "0" || strings.Contains(res.NextStep, "resume=true") && !strings.Contains(res.NextStep, "Kein resume") {
		t.Fatalf("late table before DROP DATABASE: %#v", res)
	}
	dumpDBCopy(t, "result-source-partially-removed", res)
	reset()
	h.hooks(&dbCopyHooks{beforeStep: func(phase, kind, name string) {
		if phase == "drop_source" && kind == "database" {
			h.exec("DROP FUNCTION " + h.q("dc_g", "fn_double"))
			h.exec("CREATE FUNCTION " + h.q("dc_g", "fn_double") + " (x INT) RETURNS INT DETERMINISTIC RETURN x * 3")
		}
	}})
	_, res = h.run(core.OpDatabaseRename, r)
	h.hooks(nil)
	if res.Reason != "source_changed" || res.SourceState != "partially_removed" || !h.schemaExists("dc_g") {
		t.Fatalf("changed routine before DROP DATABASE: %#v", res)
	}
	// Cancel before the drop starts: partial/canceled, source intact, no resume advice.
	reset()
	ctx, cancel := context.WithCancel(context.Background())
	h.hooks(&dbCopyHooks{beforeDrop: cancel})
	p := h.mustPlan(core.OpDatabaseRename, r)
	res, err := h.executeWith(ctx, core.OpDatabaseRename, r, p, core.ObjectOpConfirm{Action: core.OpDatabaseRename, TargetName: "dc_g"})
	h.hooks(nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != "partial" || res.Reason != "canceled" || res.SourceState != "intact" || res.TargetState != "complete" || res.CanResume || strings.Contains(res.NextStep, "resume=true") || !h.schemaExists("dc_g") {
		t.Fatalf("cancel before the drop: %#v", res)
	}
	// Cancel once the drop has begun: it runs to its end.
	reset()
	ctx, cancel = context.WithCancel(context.Background())
	h.hooks(&dbCopyHooks{beforeStep: func(phase, kind, name string) {
		if phase == "drop_source" && kind == "database" {
			cancel()
		}
	}})
	p = h.mustPlan(core.OpDatabaseRename, r)
	res, err = h.executeWith(ctx, core.OpDatabaseRename, r, p, core.ObjectOpConfirm{Action: core.OpDatabaseRename, TargetName: "dc_g"})
	h.hooks(nil)
	if err != nil || res.Outcome != "completed" || res.SourceState != "removed" || h.schemaExists("dc_g") || !h.schemaExists("dc_g_to") {
		t.Fatalf("cancel during the drop: %#v %v", res, err)
	}
	for _, n := range []string{"dc_g", "dc_g_to"} {
		h.exec("DROP DATABASE IF EXISTS " + h.q(n))
	}
}

// dcMySQLFingerprint covers the definition gaps of the first fingerprint (re-review N-1) and the
// changes that must not raise a false alarm.
func dcMySQLFingerprint(h *dcHarness, maria bool) {
	t := h.t
	reset := func() {
		for _, n := range []string{"dc_f", "dc_f_to"} {
			h.exec("DROP DATABASE IF EXISTS " + h.q(n))
		}
		dcSeedMySQL(h, "dc_f")
	}
	r := h.req("dc_f", "dc_f_to")
	invisible := "ALTER TABLE " + h.q("dc_f", "child") + " ALTER INDEX ix_q INVISIBLE"
	if maria {
		invisible = "ALTER TABLE " + h.q("dc_f", "child") + " ALTER INDEX ix_q IGNORED"
	}
	audit := h.q("dc_f", "audit")
	for name, c := range map[string]struct{ setup, change string }{
		"partition":        {"", "ALTER TABLE " + audit + " PARTITION BY HASH(id) PARTITIONS 2"},
		"check_expression": {"ALTER TABLE " + audit + " ADD CONSTRAINT ck_msg CHECK (CHAR_LENGTH(msg) > 0)", "ALTER TABLE " + audit + " DROP CONSTRAINT ck_msg, ADD CONSTRAINT ck_msg CHECK (CHAR_LENGTH(msg) > 1)"},
		"index_direction":  {"ALTER TABLE " + h.q("dc_f", "child") + " ADD INDEX ix_q (qty ASC)", "ALTER TABLE " + h.q("dc_f", "child") + " DROP INDEX ix_q, ADD INDEX ix_q (qty DESC)"},
		"index_invisible":  {"ALTER TABLE " + h.q("dc_f", "child") + " ADD INDEX ix_q (qty)", invisible},
		"routine_comment":  {"", "ALTER FUNCTION " + h.q("dc_f", "fn_double") + " COMMENT 'changed'"},
		"event_comment":    {"", "ALTER EVENT " + h.q("dc_f", "ev_daily") + " COMMENT 'changed'"},
		"database_charset": {"", "ALTER DATABASE " + h.q("dc_f") + " CHARACTER SET latin1 COLLATE latin1_bin"},
	} {
		reset()
		if c.setup != "" {
			h.exec(c.setup)
		}
		change := c.change
		h.hooks(&dbCopyHooks{beforeLock: func() { h.exec(change) }})
		_, res := h.run(core.OpDatabaseRename, r)
		h.hooks(nil)
		if res.Outcome != "partial" || res.Reason != "source_changed" || res.SourceState != "intact" || !h.schemaExists("dc_f") {
			t.Fatalf("%s: not detected: %#v", name, res)
		}
	}
	// No false alarms: statistics, insert and delete of the same row, a no-op.
	for name, change := range map[string]func(){
		"analyze": func() { h.exec("ANALYZE TABLE " + h.q("dc_f", "parent")) },
		"insert_delete": func() {
			h.exec("INSERT INTO " + h.q("dc_f", "audit") + " (msg) VALUES ('tmp')")
			h.exec("DELETE FROM " + h.q("dc_f", "audit") + " WHERE msg = 'tmp'")
		},
		"noop": func() { h.exec("ALTER TABLE " + h.q("dc_f", "audit") + " COMMENT = ''") },
	} {
		reset()
		change := change
		h.hooks(&dbCopyHooks{beforeLock: change})
		_, res := h.run(core.OpDatabaseRename, r)
		h.hooks(nil)
		if res.Outcome != "completed" || h.schemaExists("dc_f") {
			t.Fatalf("%s: false alarm: %#v", name, res)
		}
	}
	h.exec("DROP DATABASE IF EXISTS " + h.q("dc_f_to"))
}

// dcMariaMixedSchema isolates the trigger error seen in the review probe (re-review N-2).
func dcMySQLMixedSchema(h *dcHarness) {
	t := h.t
	for _, n := range []string{"dc_m", "dc_m_to"} {
		h.exec("DROP DATABASE IF EXISTS " + h.q(n))
	}
	d := h.q("dc_m")
	h.exec("CREATE DATABASE " + d)
	h.exec("CREATE TABLE " + d + ".t (id INT NOT NULL, v INT, w INT, CONSTRAINT ck CHECK (v >= 0)) ENGINE=InnoDB")
	h.exec("CREATE TABLE " + d + ".p (id INT NOT NULL, d DATE) ENGINE=InnoDB PARTITION BY RANGE (id) (PARTITION p0 VALUES LESS THAN (10), PARTITION p1 VALUES LESS THAN MAXVALUE)")
	h.exec("CREATE TRIGGER " + d + ".tr BEFORE INSERT ON " + d + ".t FOR EACH ROW SET NEW.w = 1")
	h.exec("CREATE EVENT " + d + ".ev ON SCHEDULE EVERY 1 DAY DO SELECT 1")
	h.exec("INSERT INTO " + d + ".t (id, v) VALUES (1, 1)")
	_, res := h.run(core.OpDatabaseCopy, h.req("dc_m", "dc_m_to"))
	h.completed(res)
	if h.text("SELECT w FROM "+h.q("dc_m_to", "t")) != "1" || h.text("SELECT COUNT(*) FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = 'dc_m_to'") != "1" {
		t.Fatalf("mixed schema copy %#v", res)
	}
	for _, n := range []string{"dc_m", "dc_m_to"} {
		h.exec("DROP DATABASE IF EXISTS " + h.q(n))
	}
}

// dcPostgresRights proves with two roles that a schema copy, made by a stronger
// account than the owner of the source objects, hands out no additional rights.
func dcPostgresRights(h *dcHarness) {
	t := h.t
	reset := func() {
		for _, n := range []string{"rg_own", "rg_own_to", "rg_foreign", "rg_foreign_to", "rg_views", "rg_views_to", "rg_secret"} {
			h.exec("DROP SCHEMA IF EXISTS " + n + " CASCADE")
		}
		h.exec("DROP ROLE IF EXISTS rg_weak")
		h.exec("DROP ROLE IF EXISTS rg_reader")
	}
	reset()
	defer reset()
	h.exec("CREATE ROLE rg_weak LOGIN PASSWORD 'public-b1-fixture'")
	h.exec("CREATE ROLE rg_reader LOGIN PASSWORD 'public-b1-fixture'")
	h.exec("CREATE SCHEMA rg_secret")
	h.exec("CREATE TABLE rg_secret.t (v text)")
	h.exec("INSERT INTO rg_secret.t VALUES ('secret')")
	req := func(src string) core.DBCopyRequest {
		r := h.req(src, src+"_to")
		r.Scope = sp("schema")
		return r
	}
	can := func(role, fn string) string {
		return h.text("SELECT has_function_privilege('" + role + "', '" + fn + "', 'EXECUTE')::text")
	}

	// Routines of the connected account: copied, but not executable for everyone.
	h.exec("CREATE SCHEMA rg_own")
	h.exec("CREATE FUNCTION rg_own.priv(x integer) RETURNS integer LANGUAGE sql SECURITY DEFINER AS 'SELECT x'")
	h.exec("CREATE FUNCTION rg_own.priv(x text) RETURNS text LANGUAGE sql AS 'SELECT x'")
	h.exec(`CREATE PROCEDURE rg_own."Do It"(IN x integer) LANGUAGE sql SECURITY DEFINER AS 'SELECT x'`)
	h.exec("REVOKE EXECUTE ON ALL ROUTINES IN SCHEMA rg_own FROM PUBLIC")
	p, res := h.run(core.OpDatabaseCopy, req("rg_own"))
	h.completed(res)
	for _, fn := range []string{"rg_own_to.priv(integer)", "rg_own_to.priv(text)", `rg_own_to."Do It"(integer)`} {
		if can("rg_reader", fn) != "false" {
			t.Fatalf("copy of %s is executable for everyone; plan %v", fn, p.Statements)
		}
	}
	warned := false
	for _, w := range p.Warnings {
		warned = warned || strings.Contains(w, "PUBLIC")
	}
	if !warned {
		t.Fatalf("plan does not say that EXECUTE is revoked: %v", p.Warnings)
	}

	// SECURITY DEFINER of a weaker role would run with the rights of the copier: refused.
	h.exec("CREATE SCHEMA rg_foreign")
	h.exec("GRANT USAGE, CREATE ON SCHEMA rg_foreign TO rg_weak")
	h.exec("CREATE FUNCTION rg_foreign.peek() RETURNS text LANGUAGE sql SECURITY DEFINER AS 'SELECT v FROM rg_secret.t'")
	h.exec("ALTER FUNCTION rg_foreign.peek() OWNER TO rg_weak")
	p = h.mustPlan(core.OpDatabaseCopy, req("rg_foreign"))
	if p.Executable || !strings.Contains(strings.Join(p.Blockers, " "), "peek()") {
		t.Fatalf("definer function of another role is not blocked: %#v", p)
	}
	if !strings.Contains(strings.Join(p.Blockers, " "), "Nächster Schritt:") {
		t.Fatalf("blocker names no way out: %v", p.Blockers)
	}
	if strings.Contains(strings.Join(p.Blockers, " "), "Eigentümer bzw.") {
		t.Fatalf("blocker suggests a way that hands out the rights again: %v", p.Blockers)
	}
	res, err := h.executeWith(context.Background(), core.OpDatabaseCopy, req("rg_foreign"), p, core.ObjectOpConfirm{Action: core.OpDatabaseCopy})
	if err != nil || res.Outcome != "rejected" || res.Reason != "blocked" || h.schemaExists("rg_foreign_to") {
		t.Fatalf("blocked copy ran: %#v %v", res, err)
	}

	// Views: one of a weaker role and one with security_invoker keep reading with the caller's rights.
	h.exec("CREATE SCHEMA rg_views")
	h.exec("GRANT USAGE, CREATE ON SCHEMA rg_views TO rg_weak")
	h.exec("CREATE VIEW rg_views.foreign_owned AS SELECT v FROM rg_secret.t")
	h.exec("ALTER VIEW rg_views.foreign_owned OWNER TO rg_weak")
	h.exec("CREATE VIEW rg_views.invoker WITH (security_invoker = true, security_barrier = true) AS SELECT v FROM rg_secret.t")
	h.exec("CREATE VIEW rg_views.plain AS SELECT v FROM rg_secret.t")
	p, res = h.run(core.OpDatabaseCopy, req("rg_views"))
	h.completed(res)
	h.exec("GRANT USAGE ON SCHEMA rg_views_to TO rg_reader")
	h.exec("GRANT SELECT ON ALL TABLES IN SCHEMA rg_views_to TO rg_reader")
	reader := h.c
	reader.Username = "rg_reader"
	db, cleanup, err := h.e.open(context.Background(), reader)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	for _, view := range []string{"foreign_owned", "invoker"} {
		var v string
		if err := db.QueryRowContext(context.Background(), "SELECT v FROM rg_views_to."+view).Scan(&v); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("copied view %s reads with foreign rights: %q %v", view, v, err)
		}
	}
	options := func(view string) string {
		return h.text("SELECT COALESCE(array_to_string(reloptions, ','), '') FROM pg_class WHERE oid = 'rg_views_to." + view + "'::regclass")
	}
	if o := options("invoker"); !strings.Contains(o, "security_barrier=true") || !strings.Contains(o, "security_invoker=true") {
		t.Fatalf("view options lost: %q", o)
	}
	if o := options("plain"); o != "" {
		t.Fatalf("own view changed: %q", o)
	}
}

// dcPostgresDefaultPrivileges: ALTER DEFAULT PRIVILEGES of the copying account
// must not give the copy rights the source does not have.
func dcPostgresDefaultPrivileges(h *dcHarness) {
	t := h.t
	reset := func() {
		h.exec("DO $$ BEGIN IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'dp_Reader') THEN " +
			`ALTER DEFAULT PRIVILEGES REVOKE ALL ON TABLES FROM "dp_Reader", PUBLIC; ` +
			`ALTER DEFAULT PRIVILEGES REVOKE ALL ON SEQUENCES FROM "dp_Reader"; ` +
			`ALTER DEFAULT PRIVILEGES REVOKE ALL ON FUNCTIONS FROM "dp_Reader"; ` +
			`ALTER DEFAULT PRIVILEGES REVOKE ALL ON SCHEMAS FROM "dp_Reader"; END IF; END $$`)
		for _, n := range []string{"dp_src", "dp_full", "dp_struct", "dp_late"} {
			h.exec("DROP SCHEMA IF EXISTS " + n + " CASCADE")
		}
		h.exec(`DROP ROLE IF EXISTS "dp_Reader"`)
	}
	reset()
	defer reset()
	h.exec(`CREATE ROLE "dp_Reader"`)
	// The source exists before the default privileges, so only its owner has rights.
	h.exec("CREATE SCHEMA dp_src")
	h.exec("CREATE SEQUENCE dp_src.numbers")
	h.exec("CREATE TABLE dp_src.orders (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, nr serial, item text)")
	h.exec("INSERT INTO dp_src.orders (item) VALUES ('chair'), ('desk')")
	h.exec("CREATE VIEW dp_src.items AS SELECT item FROM dp_src.orders")
	h.exec("CREATE FUNCTION dp_src.twice(x integer) RETURNS integer LANGUAGE sql AS 'SELECT x * 2'")
	h.exec("REVOKE EXECUTE ON FUNCTION dp_src.twice(integer) FROM PUBLIC")
	h.exec(`ALTER DEFAULT PRIVILEGES GRANT SELECT, INSERT ON TABLES TO "dp_Reader"`)
	h.exec("ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC")
	h.exec(`ALTER DEFAULT PRIVILEGES GRANT USAGE ON SEQUENCES TO "dp_Reader"`)
	h.exec(`ALTER DEFAULT PRIVILEGES GRANT EXECUTE ON FUNCTIONS TO "dp_Reader"`)
	h.exec(`ALTER DEFAULT PRIVILEGES GRANT USAGE ON SCHEMAS TO "dp_Reader"`)

	// Every right of anyone but the owner on the schema and its objects.
	rights := func(schema string) string {
		return h.text(`SELECT COALESCE(string_agg(x.obj || ':' || COALESCE(r.rolname, 'PUBLIC') || ':' || a.privilege_type, ', ' ORDER BY 1), '') FROM (
			SELECT 'schema' AS obj, nspacl AS acl, nspowner AS owner FROM pg_namespace WHERE nspname = ` + sqlText(schema) + `
			UNION ALL SELECT relname, relacl, relowner FROM pg_class WHERE relnamespace = to_regnamespace(` + sqlText(schema) + `)
			UNION ALL SELECT proname, proacl, proowner FROM pg_proc WHERE pronamespace = to_regnamespace(` + sqlText(schema) + `)
		) x CROSS JOIN LATERAL aclexplode(x.acl) a LEFT JOIN pg_roles r ON r.oid = a.grantee WHERE a.grantee <> x.owner`)
	}
	if got := rights("dp_src"); got != "" {
		t.Fatalf("the source must have owner rights only: %s", got)
	}
	for _, c := range []struct{ target, content string }{{"dp_full", "structure_and_data"}, {"dp_struct", "structure"}} {
		r := h.req("dp_src", c.target)
		r.Scope, r.Content = sp("schema"), sp(c.content)
		p, res := h.run(core.OpDatabaseCopy, r)
		h.completed(res)
		if got := rights(c.target); got != "" {
			t.Fatalf("%s has rights the source does not have: %s", c.target, got)
		}
		warnings := strings.Join(p.Warnings, " ")
		if !strings.Contains(warnings, "dp_Reader") || !strings.Contains(warnings, "PUBLIC") {
			t.Fatalf("plan does not name whose rights are revoked: %v", p.Warnings)
		}
	}

	// Default privileges added after the preview: the copy is discarded, never committed with them.
	h.exec("ALTER DEFAULT PRIVILEGES REVOKE ALL ON TABLES FROM PUBLIC")
	h.exec(`ALTER DEFAULT PRIVILEGES REVOKE ALL ON TABLES FROM "dp_Reader"`)
	h.exec(`ALTER DEFAULT PRIVILEGES REVOKE ALL ON SEQUENCES FROM "dp_Reader"`)
	h.exec(`ALTER DEFAULT PRIVILEGES REVOKE ALL ON FUNCTIONS FROM "dp_Reader"`)
	h.exec(`ALTER DEFAULT PRIVILEGES REVOKE ALL ON SCHEMAS FROM "dp_Reader"`)
	added := false
	h.hooks(&dbCopyHooks{beforeStep: func(string, string, string) {
		if !added {
			added = true
			h.exec(`ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO "dp_Reader"`)
		}
	}})
	defer h.hooks(nil)
	r := h.req("dp_src", "dp_late")
	r.Scope = sp("schema")
	_, res := h.run(core.OpDatabaseCopy, r)
	if res.Outcome != "rejected" || res.Reason != "verification_failed" || h.schemaExists("dp_late") {
		t.Fatalf("copy with late default privileges was not discarded: %#v", res)
	}
}
