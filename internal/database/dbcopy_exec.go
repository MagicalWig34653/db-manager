// SPDX-License-Identifier: AGPL-3.0-only
package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MagicalWig34653/db-manager/internal/core"
	"github.com/MagicalWig34653/db-manager/internal/dbplan"
)

// Execution of database copy and rename plans (OBJ-004).
//
// Outcome rules (the contract is contracts/DBCOPY-API.md):
//   - rejected: the server refused before anything was written; nothing changed.
//   - partial: some changes were made; every phase and object reports its state,
//     the source is still intact unless the drop phase started.
//   - outcome_unknown: a statement was in flight when the connection, the time
//     limit or the caller gave up. Never retried automatically.
//   - completed: everything done and verified.

// dbCopyBusy serializes copy and rename requests that touch the same database
// names on the same server (one writer per name; a plan is single use anyway).
type dbCopyBusy struct {
	mu   sync.Mutex
	keys map[string]struct{}
}

func (b *dbCopyBusy) acquire(keys ...string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, k := range keys {
		if _, ok := b.keys[k]; ok {
			return false
		}
	}
	if b.keys == nil {
		b.keys = map[string]struct{}{}
	}
	for _, k := range keys {
		b.keys[k] = struct{}{}
	}
	return true
}

func (b *dbCopyBusy) release(keys ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, k := range keys {
		delete(b.keys, k)
	}
}

func dcBusyKeys(c core.Connection, st *dcState) []string {
	prefix := fmt.Sprintf("%s|%s|%d|%s|", c.Driver, strings.ToLower(c.Host), c.Port, st.scope)
	norm := func(name string) string {
		if st.driver == "mysql" {
			return strings.ToLower(name)
		}
		return name
	}
	return []string{prefix + norm(st.source), prefix + norm(st.target)}
}

const dcPartial = "partial"

const (
	haltNone     = ""
	haltFailed   = "failed"   // the server refused a step that must not fail
	haltUnknown  = "unknown"  // a statement was in flight when the call ended
	haltCanceled = "canceled" // the call ended between two steps
)

func (d *dcRun) hook(phase string, step dcStep) {
	if d.e.dcHooks != nil && d.e.dcHooks.beforeStep != nil {
		d.e.dcHooks.beforeStep(phase, step.kind, step.name)
	}
}

func (d *dcRun) isWrite(stmt string) bool {
	upper := strings.ToUpper(strings.TrimSpace(stmt))
	for _, p := range []string{"SET ", "USE ", "LOCK ", "UNLOCK ", "BEGIN", "SELECT "} {
		if strings.HasPrefix(upper, p) {
			return false
		}
	}
	return true
}

func ctxReason(ctx context.Context) string {
	if ctx.Err() == context.DeadlineExceeded {
		return "timeout"
	}
	return "canceled"
}

// stopPhase records why the run stops and the state of the current phase.
func (d *dcRun) stopPhase(pr *core.DBCopyPhaseResult, halt, status, reason string) {
	d.halt, d.haltReason = halt, reason
	if pr != nil {
		pr.Status, pr.Reason = status, reason
		pr.Message = dcReasonText(reason)
	}
}

// ---------------------------------------------------------------- MySQL / MariaDB

func (d *dcRun) mysql(ctx context.Context) core.DBCopyResult {
	st := d.st
	d.res = dcNewResult(st)
	d.captureMySQLSession(ctx)
	if st.rename {
		// Definition fingerprint of the source, compared again before anything is dropped.
		fp, err := d.myFingerprint(ctx)
		if err != nil {
			reason, _ := dcClassify(ctx, err)
			d.halt, d.haltReason = haltFailed, reason
		}
		d.fp = fp
	}
	for _, ph := range st.phases {
		pr := d.phase(ph.id)
		if d.halt != haltNone || d.skipRest {
			if d.skipRest && pr.Status == "not_started" {
				pr.Status, pr.Reason = "skipped", d.skipReason
				pr.Message = dcReasonText(d.skipReason)
			}
			continue
		}
		switch ph.id {
		case "verify":
			d.mysqlVerify(ctx, pr)
		case "drop_source":
			if d.e.dcHooks != nil && d.e.dcHooks.beforeDrop != nil {
				d.e.dcHooks.beforeDrop()
			}
			if err := ctx.Err(); err != nil {
				// Nothing was sent yet: the source stays, the copy is complete.
				reason := ctxReason(ctx)
				pr.Status, pr.Reason, pr.Message = "skipped", reason, dcReasonText(reason)+" Die Quelle wurde nicht gelöscht."
				d.skipDrop(reason)
				continue
			}
			// From here on the caller can no longer cancel: a drop either never starts or runs to its end.
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), dcDropTimeout)
			defer cancel()
			d.mysqlDropSource(ctx, pr)
		default:
			d.runPhase(ctx, ph, pr)
		}
	}
	return d.mysqlFinish()
}

// dcDropTimeout bounds the drop phase and the following event activation once they are detached from the caller.
const dcDropTimeout = 10 * time.Minute

type dcRestore struct {
	query string
	args  []any
}

func (d *dcRun) captureMySQLSession(ctx context.Context) {
	var mode, coll, tz sql.NullString
	err := d.env.sess.QueryRowContext(ctx, "SELECT @@SESSION.sql_mode, @@SESSION.collation_connection, @@SESSION.time_zone").Scan(&mode, &coll, &tz)
	if err != nil {
		return
	}
	d.restore = []dcRestore{{"SET SESSION sql_mode = ?", []any{mode.String}}}
	if coll.Valid && dcCollateRE.MatchString(coll.String) {
		d.restore = append(d.restore, dcRestore{"SET SESSION collation_connection = ?", []any{coll.String}})
	}
	if tz.Valid && dcTZRE.MatchString(tz.String) {
		d.restore = append(d.restore, dcRestore{"SET SESSION time_zone = ?", []any{tz.String}})
	}
}

func (d *dcRun) restoreSession(ctx context.Context) {
	for _, r := range d.restore {
		if ctx.Err() != nil {
			return
		}
		_, _ = d.env.sess.exec(ctx, r.query, r.args...)
	}
}

// execStep runs the statements of one step on the pinned connection.
func (d *dcRun) execStep(ctx context.Context, step dcStep) error {
	if step.restore {
		defer d.restoreSession(ctx)
	}
	for _, stmt := range step.stmts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.Contains(stmt, dcAutoIncrement) {
			var next sql.NullInt64
			if err := d.env.sess.QueryRowContext(ctx, "SELECT AUTO_INCREMENT FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?", step.aiSchema, step.aiTable).Scan(&next); err != nil {
				return err
			}
			if !next.Valid || next.Int64 < 1 {
				d.executed++
				continue
			}
			stmt = strings.Replace(stmt, dcAutoIncrement, strconv.FormatInt(next.Int64, 10), 1)
		}
		if _, err := d.env.sess.exec(ctx, stmt); err != nil {
			return err
		}
		d.executed++
		if d.isWrite(stmt) {
			d.wrote = true
		}
	}
	return nil
}

// runPhase runs the steps of a generic phase. Tolerated failures are recorded
// and the phase goes on; views are retried while that makes progress.
func (d *dcRun) runPhase(ctx context.Context, ph dcPhase, pr *core.DBCopyPhaseResult) {
	var steps []dcStep
	for _, step := range d.st.steps {
		if step.phase == ph.id {
			steps = append(steps, step)
		}
	}
	var retry []dcStep
	lastReason := map[string]string{}
	failed := 0
	pr.Status = "done"
	for _, step := range steps {
		if err := ctx.Err(); err != nil {
			d.stopPhase(pr, haltCanceled, "unknown", ctxReason(ctx))
			pr.Status = "failed"
			return
		}
		d.hook(ph.id, step)
		if ctx.Err() != nil {
			d.stopPhase(pr, haltCanceled, "failed", ctxReason(ctx))
			return
		}
		before := d.executed
		err := d.execStep(ctx, step)
		if err == nil {
			pr.ObjectsDone++
			d.report(ph.id)
			continue
		}
		reason, definite := dcClassify(ctx, err)
		if !definite {
			d.fail(ph.id, step, reason)
			d.stopPhase(pr, haltUnknown, "unknown", reason)
			return
		}
		if step.retry {
			d.executed = before // the preparatory statements run again with the retry
			retry = append(retry, step)
			lastReason[step.name] = reason
			continue
		}
		d.fail(ph.id, step, reason)
		failed++
		if !step.tolerate {
			d.stopPhase(pr, haltFailed, "failed", reason)
			return
		}
	}
	for len(retry) > 0 {
		var next []dcStep
		for _, step := range retry {
			if ctx.Err() != nil {
				d.stopPhase(pr, haltCanceled, "failed", ctxReason(ctx))
				return
			}
			before := d.executed
			err := d.execStep(ctx, step)
			if err == nil {
				pr.ObjectsDone++
				d.report(ph.id)
				continue
			}
			reason, definite := dcClassify(ctx, err)
			if !definite {
				d.fail(ph.id, step, reason)
				d.stopPhase(pr, haltUnknown, "unknown", reason)
				return
			}
			d.executed = before
			lastReason[step.name] = reason
			next = append(next, step)
		}
		if len(next) == len(retry) {
			for _, step := range next {
				d.fail(ph.id, step, lastReason[step.name])
				failed++
			}
			break
		}
		retry = next
	}
	if failed > 0 {
		pr.Status, pr.Reason = "failed", "objects_failed"
		pr.Message = fmt.Sprintf("%d von %d Objekten konnten nicht angelegt werden; Einzelheiten stehen in failures.", failed, pr.ObjectsTotal)
	}
}

var dcKindLabels = map[string]string{"table": "table", "fk": "foreign_key", "view": "view", "procedure": "procedure", "function": "function", "trigger": "trigger", "event": "event", "sequence": "sequence", "schema": "schema", "database": "database"}

func (d *dcRun) mismatch(kind, name, reason string) {
	v := &d.res.Verification
	if len(v.Mismatches) >= core.DBCopyMaxFailures {
		v.MismatchesTruncated = true
		return
	}
	label := dcKindLabels[kind]
	if label == "" {
		label = kind
	}
	v.Mismatches = append(v.Mismatches, core.DBCopyMismatch{Kind: label, Name: strings.ReplaceAll(name, "\x00", "."), Reason: reason})
}

func (d *dcRun) myTableNames(ctx context.Context, schema string) (map[string]bool, int, error) {
	out := map[string]bool{}
	other := 0
	err := dcRows(ctx, d.env.sess, "SELECT TABLE_NAME, TABLE_TYPE FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? LIMIT 100000", []any{schema}, func(r *sql.Rows) error {
		var n, t string
		if err := r.Scan(&n, &t); err != nil {
			return err
		}
		switch t {
		case "BASE TABLE":
			out[n] = true
		case "VIEW":
		default:
			other++
		}
		return nil
	})
	return out, other, err
}

func (d *dcRun) myCount(ctx context.Context, schema, table string) (int64, error) {
	q := &dcQuoter{driver: "mysql"}
	var n int64
	err := d.env.sess.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+q.id(schema, table)).Scan(&n)
	return n, err
}

func (d *dcRun) myChecksum(ctx context.Context, schema, table string) (sql.NullInt64, error) {
	q := &dcQuoter{driver: "mysql"}
	var name string
	var sum sql.NullInt64
	err := d.env.sess.QueryRowContext(ctx, "CHECKSUM TABLE "+q.id(schema, table)).Scan(&name, &sum)
	return sum, err
}

// mysqlVerify reads the target back: expected objects exist and, with data,
// row counts equal those of the source.
func (d *dcRun) mysqlVerify(ctx context.Context, pr *core.DBCopyPhaseResult) {
	st := d.st
	v := &d.res.Verification
	v.State = "passed"
	v.Mismatches = []core.DBCopyMismatch{}
	unavailable := func(err error) {
		reason, _ := dcClassify(ctx, err)
		v.State = "unavailable"
		pr.Status, pr.Reason, pr.Message = "failed", reason, "Die Kopie konnte nicht zurückgelesen werden: "+dcReasonText(reason)
	}
	tables, _, err := d.myTableNames(ctx, st.target)
	if err != nil {
		unavailable(err)
		return
	}
	sets, err := myTargetSets(ctx, d.env.sess, st.target)
	if err != nil {
		unavailable(err)
		return
	}
	sets["table"] = tables
	missing := map[string]bool{}
	for _, kind := range []string{"table", "fk", "procedure", "function", "view", "trigger", "event"} {
		for _, name := range st.expect[kind] {
			if !sets[kind][name] {
				d.mismatch(kind, name, "missing")
				if kind == "table" {
					missing[name] = true
				}
			}
		}
	}
	if st.withData {
		for _, name := range st.tables {
			if missing[name] {
				continue
			}
			if err = ctx.Err(); err != nil {
				unavailable(err)
				return
			}
			a, errA := d.myCount(ctx, st.source, name)
			b, errB := d.myCount(ctx, st.target, name)
			if errA != nil || errB != nil {
				if errA == nil {
					errA = errB
				}
				unavailable(errA)
				return
			}
			v.TablesCompared++
			if a != b {
				d.mismatch("table", name, "row_count_differs")
			}
		}
	} else {
		v.TablesCompared = len(st.tables)
	}
	if len(v.Mismatches) > 0 {
		v.State = "failed"
		pr.Status, pr.Reason = "failed", "verification_failed"
		pr.Message = dcReasonText("verification_failed")
		return
	}
	pr.Status = "done"
	pr.ObjectsDone = pr.ObjectsTotal
	d.verified = true
}

func (d *dcRun) skipDrop(reason string) {
	d.skipRest, d.skipReason = true, reason
}

// mysqlSourceUnchanged compares the source catalog with the planned one.
func (d *dcRun) mysqlSourceUnchanged(ctx context.Context) (bool, error) {
	st := d.st
	tables, other, err := d.myTableNames(ctx, st.source)
	if err != nil {
		return false, err
	}
	if other > 0 || !sameSet(tables, st.srcObjects["table"]) {
		return false, nil
	}
	sets, err := myTargetSets(ctx, d.env.sess, st.source)
	if err != nil {
		return false, err
	}
	for _, kind := range []string{"view", "procedure", "function", "trigger", "event", "fk"} {
		if !sameSet(sets[kind], st.srcObjects[kind]) {
			return false, nil
		}
	}
	return true, nil
}

func sameSet(have map[string]bool, want []string) bool {
	if len(have) != len(want) {
		return false
	}
	for _, n := range want {
		if !have[n] {
			return false
		}
	}
	return true
}

// mysqlDropSource removes the source of a rename after the copy was verified.
// Under LOCK TABLES the row counts and table checksums are compared once more;
// only then are the source tables dropped, followed by the database.
func (d *dcRun) mysqlDropSource(ctx context.Context, pr *core.DBCopyPhaseResult) {
	st := d.st
	if len(d.res.Failures) > 0 || !d.verified {
		reason := "verification_failed"
		if len(d.res.Failures) > 0 {
			reason = "copy_incomplete"
		}
		pr.Status, pr.Reason, pr.Message = "skipped", reason, "Die Quelle wird nicht gelöscht, weil die Kopie nicht vollständig und verifiziert ist."
		d.skipDrop(reason)
		return
	}
	if d.e.dcHooks != nil && d.e.dcHooks.beforeLock != nil {
		d.e.dcHooks.beforeLock()
	}
	if !d.sourceStill(ctx, pr, nil) {
		return
	}
	for _, step := range st.steps {
		if step.phase != "drop_source" {
			continue
		}
		d.hook("drop_source", step)
		if step.kind == "tables" {
			if !d.dropTables(ctx, pr, step) {
				return
			}
			continue
		}
		if step.kind == "database" {
			// Last look before DROP DATABASE: only the expected views, routines and events may remain.
			if !d.finalSourceCheck(ctx, pr) {
				return
			}
		}
		if err := d.execStep(ctx, step); err != nil {
			reason, definite := dcClassify(ctx, err)
			d.fail("drop_source", step, reason)
			d.dropFailure(ctx, pr, reason, definite)
			return
		}
		d.res.SourceState = "removed"
		pr.ObjectsDone++
		d.report("drop_source")
	}
	pr.Status = "done"
}

// dropFailure sets the phase result and the observed source state after a
// failed drop step. definite reports that the server refused the statement.
func (d *dcRun) dropFailure(ctx context.Context, pr *core.DBCopyPhaseResult, reason string, definite bool) {
	pr.Reason = reason
	pr.Message = dcReasonText(reason)
	if definite {
		pr.Status = "failed"
		d.halt, d.haltReason = haltFailed, reason
	} else {
		pr.Status = "unknown"
		d.halt, d.haltReason = haltUnknown, reason
	}
	d.res.SourceState = d.observeSource()
}

// dropTables locks, verifies counts and checksums, and drops the source tables.
func (d *dcRun) dropTables(ctx context.Context, pr *core.DBCopyPhaseResult, step dcStep) bool {
	st := d.st
	sess := d.env.sess
	fail := func(err error) bool {
		reason, definite := dcClassify(ctx, err)
		d.fail("drop_source", step, reason)
		d.dropFailure(ctx, pr, reason, definite)
		return false
	}
	if _, err := sess.exec(ctx, step.stmts[0]); err != nil {
		return fail(err)
	}
	d.executed++
	unlock := func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_, _ = sess.exec(c, "UNLOCK TABLES")
	}
	v := &d.res.Verification
	v.Checksums = true
	bad := false
	for _, name := range st.tables {
		if ctx.Err() != nil {
			unlock()
			return fail(ctx.Err())
		}
		a, errA := d.myCount(ctx, st.source, name)
		b, errB := d.myCount(ctx, st.target, name)
		if errA != nil || errB != nil {
			unlock()
			if errA == nil {
				errA = errB
			}
			return fail(errA)
		}
		if a != b {
			d.mismatch("table", name, "row_count_differs")
			bad = true
			continue
		}
		sa, errA := d.myChecksum(ctx, st.source, name)
		sb, errB := d.myChecksum(ctx, st.target, name)
		if errA != nil || errB != nil {
			unlock()
			if errA == nil {
				errA = errB
			}
			return fail(errA)
		}
		if !sa.Valid || !sb.Valid {
			d.mismatch("table", name, "checksum_unavailable")
			bad = true
		} else if sa.Int64 != sb.Int64 {
			d.mismatch("table", name, "checksum_differs")
			bad = true
		}
	}
	if bad {
		unlock()
		v.State = "failed"
		d.verified = false
		pr.Status, pr.Reason, pr.Message = "failed", "verification_failed", "Unter der Schreibsperre weichen Quelle und Kopie ab; die Quelle wurde nicht gelöscht."
		d.skipDrop("verification_failed")
		return false
	}
	// Under the lock: names and definitions must still be those of the start.
	if !d.sourceStill(ctx, pr, unlock) {
		return false
	}
	if _, err := sess.exec(ctx, step.stmts[1]); err != nil {
		unlock()
		return fail(err)
	}
	d.executed++
	d.res.SourceState = "partially_removed"
	unlock()
	d.executed++
	pr.ObjectsDone++
	d.report("drop_source")
	return true
}

// observeSource reads the source state on a fresh connection (best effort).
func (d *dcRun) observeSource() string {
	c, cancel := context.WithTimeout(context.WithoutCancel(d.parent), 15*time.Second)
	defer cancel()
	env, closeAll, err := d.e.openOp(c, d.env.c)
	if err != nil {
		return "unknown"
	}
	defer closeAll()
	var n int
	if err = env.sess.QueryRowContext(c, "SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?", d.st.source).Scan(&n); err != nil {
		return "unknown"
	}
	if n == 0 {
		return "removed"
	}
	var objects int
	if err = env.sess.QueryRowContext(c, "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = ?", d.st.source).Scan(&objects); err != nil {
		return "unknown"
	}
	if objects == len(d.st.srcObjects["table"])+len(d.st.srcObjects["view"]) {
		return "intact"
	}
	return "partially_removed"
}

func (d *dcRun) mysqlFinish() core.DBCopyResult {
	st := d.st
	res := &d.res
	res.StatementsExecuted = d.executed
	failures := len(res.Failures) > 0
	dropped := res.SourceState == "removed"
	switch {
	case d.halt == haltUnknown:
		res.Outcome, res.Reason = string(dbplan.StatusOutcomeUnknown), d.haltReason
		res.Message = "Das Ergebnis ist unbekannt: eine Anweisung war bei Abbruch (" + dcReasonText(d.haltReason) + ") in Arbeit. Zustand prüfen; nicht automatisch wiederholen."
		res.TargetState = "unknown"
		if d.phase("drop_source") != nil && d.phase("drop_source").Status != "not_started" {
			res.TargetState = "complete"
		}
		res.NextStep = "Quelle und Ziel im Katalog prüfen. Danach mit neuer Vorschau und resume=true fortsetzen oder die Zieldatenbank von Hand entfernen."
		if res.TargetState == "complete" {
			res.NextStep = "Die Kopie war vollständig, als das Löschen der Quelle begann. Quelle und Ziel im Katalog prüfen; fehlende Quelltabellen sind nicht wiederherstellbar, die Kopie ist die Referenz. Kein resume."
		}
	case (d.halt == haltFailed || d.halt == haltCanceled) && !d.wrote:
		res.Outcome, res.Reason = string(dbplan.StatusRejected), d.haltReason
		res.Message = dcReasonText(d.haltReason) + " Es wurde nichts geändert."
		res.NextStep = "Ursache beheben und eine neue Vorschau laden."
	default:
		res.Outcome = dcPartial
		switch {
		case d.halt != haltNone && d.phase("drop_source") != nil && d.phase("drop_source").Status == "failed" && d.verified:
			res.Reason = d.haltReason
			res.TargetState = "complete"
			res.Message = "Die Kopie ist vollständig und verifiziert, aber das Löschen der Quelle ist fehlgeschlagen (" + dcReasonText(d.haltReason) + "). Quelle: " + res.SourceState + "."
			res.NextStep = "Quelle prüfen. Die Kopie ist nutzbar; die Quelle kann nach Behebung der Ursache von Hand gelöscht werden."
		case d.halt != haltNone:
			res.Reason = d.haltReason
			res.TargetState = "partial"
			res.Message = dcReasonText(d.haltReason) + " Der Teilzustand steht je Phase und Objekt in phases und failures."
			res.NextStep = "Neue Vorschau mit resume=true setzt die Kopie in der vorhandenen Zieldatenbank fort."
		case d.skipReason == "source_changed" || d.skipReason == "canceled" || d.skipReason == "timeout":
			res.Reason = d.skipReason
			res.TargetState = "complete"
			res.Message = "Die Kopie ist vollständig angelegt, die Quelle wurde aber nicht gelöscht (" + dcReasonText(d.skipReason) + ") und ist unverändert."
			res.NextStep = "Die Kopie ist nutzbar. Zieldatenbank löschen und die Umbenennung neu planen (Quelle ist noch vorhanden) oder die Quelle nach Prüfung von Hand löschen. Kein resume."
		case failures && !dropped:
			res.Reason = "objects_failed"
			res.TargetState = "partial"
			res.Message = "Einzelne Objekte konnten nicht angelegt werden. " + dcRenameKept(st)
			res.NextStep = "Fehler in failures beheben (zum Beispiel Rechte), dann mit resume=true ergänzen."
		case res.Verification.State != "passed" && res.Verification.State != "not_run":
			res.Reason = "verification_failed"
			res.TargetState = "partial"
			res.Message = "Die Kopie wurde angelegt, die Verifikation ist aber fehlgeschlagen oder nicht möglich. " + dcRenameKept(st)
			res.NextStep = "Abweichungen in verification prüfen; dann Ziel korrigieren oder mit resume=true ergänzen."
			if res.Verification.Checksums {
				res.Message = "Unter der Schreibsperre weichen Quelle und Kopie ab (Einzelheiten in verification). Die Quelle wurde nicht gelöscht."
				res.NextStep = "Zieldatenbank löschen oder mit resume=true ergänzen und nach Ende der Schreibzugriffe auf die Quelle neu planen."
			}
		default:
			res.Reason = "objects_failed"
			res.TargetState = "renamed"
			res.Message = "Die Datenbank wurde umbenannt, aber einzelne Ereignisse konnten nicht aktiviert werden."
			res.NextStep = "Ereignisse von Hand aktivieren."
		}
	}
	if d.halt == haltNone && !failures && !d.skipRest && res.Verification.State == "passed" {
		res.Outcome, res.Reason = string(dbplan.StatusCompleted), ""
		res.TargetState = "complete"
		res.Message = "Die Datenbank wurde kopiert und verifiziert (Objekte vorhanden, Zeilenzahlen gleich). Die Kopie ist nicht atomar."
		res.NextStep = ""
		if st.rename {
			res.TargetState = "renamed"
			res.SourceState = "removed"
			res.Message = "Die Datenbank wurde umbenannt: Kopie verifiziert (Zeilenzahlen und Prüfsummen unter Schreibsperre), Quelle gelöscht."
		}
	}
	res.CanResume = st.driver == "mysql" && res.Outcome != string(dbplan.StatusCompleted) && res.Outcome != string(dbplan.StatusRejected) &&
		res.SourceState != "removed" && res.SourceState != "partially_removed" && res.TargetState != "complete" && res.TargetState != "renamed"
	if res.NextStep == "" && res.Outcome == string(dbplan.StatusRejected) {
		res.NextStep = "Ursache beheben und eine neue Vorschau laden."
	}
	if res.SourceState == "" {
		res.SourceState = "intact"
	}
	return *res
}

func dcRenameKept(st *dcState) string {
	if st.rename {
		return "Die Quelle wurde nicht gelöscht."
	}
	return ""
}

// ---------------------------------------------------------------- PostgreSQL

func (d *dcRun) postgres(ctx context.Context) core.DBCopyResult {
	d.res = dcNewResult(d.st)
	if d.st.scope == "schema" {
		return d.pgSchema(ctx)
	}
	return d.pgDatabase(ctx)
}

func (d *dcRun) pgFinishRejected(reason, extra string) core.DBCopyResult {
	res := d.res
	res.Outcome, res.Reason = string(dbplan.StatusRejected), reason
	res.Message = dcReasonText(reason) + " " + extra + "Es wurde nichts geändert."
	res.SourceState, res.TargetState = "intact", "absent"
	res.NextStep = "Ursache beheben und eine neue Vorschau laden."
	res.StatementsExecuted = d.executed
	return res
}

func (d *dcRun) pgFinishUnknown(reason, what string) core.DBCopyResult {
	res := d.res
	res.Outcome, res.Reason = string(dbplan.StatusOutcomeUnknown), reason
	res.Message = what + " Zustand prüfen; nicht automatisch wiederholen."
	res.SourceState, res.TargetState = "unknown", "unknown"
	res.NextStep = "Quelle und Ziel im Katalog prüfen, bevor eine neue Vorschau geladen wird."
	res.StatementsExecuted = d.executed
	return res
}

func (d *dcRun) pgNames(ctx context.Context, query string, args ...any) (map[string]bool, error) {
	out := map[string]bool{}
	err := dcRows(ctx, d.env.sess, query, args, func(r *sql.Rows) error {
		var n string
		if err := r.Scan(&n); err != nil {
			return err
		}
		out[n] = true
		return nil
	})
	return out, err
}

func (d *dcRun) pgDatabase(ctx context.Context) core.DBCopyResult {
	st := d.st
	step := st.steps[0]
	pr := d.phase(step.phase)
	d.hook(step.phase, step)
	if err := ctx.Err(); err != nil {
		pr.Status, pr.Reason = "failed", ctxReason(ctx)
		return d.pgFinishRejected(ctxReason(ctx), "")
	}
	if _, err := d.env.sess.exec(ctx, step.stmts[0]); err != nil {
		reason, definite := dcClassify(ctx, err)
		d.fail(step.phase, step, reason)
		if definite {
			pr.Status, pr.Reason, pr.Message = "failed", reason, dcReasonText(reason)
			return d.pgFinishRejected(reason, "")
		}
		pr.Status, pr.Reason, pr.Message = "unknown", reason, dcReasonText(reason)
		return d.pgFinishUnknown(reason, "Die Anweisung war bei Abbruch ("+dcReasonText(reason)+") in Arbeit.")
	}
	d.executed++
	pr.Status, pr.ObjectsDone = "done", 1
	d.report(step.phase)
	res := &d.res
	res.StatementsExecuted = d.executed
	res.Atomic = false
	// Verify: the new name exists, the old one is gone after a rename.
	vp := d.phase("verify")
	res.Verification = core.DBCopyVerification{State: "passed", Mismatches: []core.DBCopyMismatch{}}
	vctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	foundDst, _, _, err := postgresDatabaseInfo(vctx, d.env.sess, st.target)
	foundSrc, _, _, err2 := postgresDatabaseInfo(vctx, d.env.sess, st.source)
	switch {
	case err != nil || err2 != nil:
		res.Verification.State = "unavailable"
		vp.Status, vp.Reason = "failed", "connection_error"
	case !foundDst:
		d.mismatch("database", st.target, "missing")
	case st.rename && foundSrc:
		d.mismatch("database", st.source, "still_present")
	}
	if len(res.Verification.Mismatches) > 0 {
		res.Verification.State = "failed"
		vp.Status, vp.Reason = "failed", "verification_failed"
		return d.pgFinishUnknown("verification_failed", "Die Anweisung wurde ausgeführt, das Ergebnis ist im Katalog aber nicht zu sehen.")
	}
	if vp.Status == "not_started" {
		vp.Status = "done"
	}
	res.Outcome = string(dbplan.StatusCompleted)
	res.SourceState, res.TargetState = "intact", "complete"
	res.Message = "Die Datenbank wurde kopiert (CREATE DATABASE TEMPLATE) und ist im Katalog vorhanden."
	if st.rename {
		res.SourceState, res.TargetState = "removed", "renamed"
		res.Message = "Die Datenbank wurde umbenannt (ALTER DATABASE RENAME) und ist im Katalog unter dem neuen Namen vorhanden."
	}
	if res.Verification.State == "unavailable" {
		res.Message += " Die Beobachtung des Ergebnisses ist nicht verfügbar."
	}
	return *res
}

func (d *dcRun) pgSchema(ctx context.Context) core.DBCopyResult {
	st := d.st
	sess := d.env.sess
	res := &d.res
	tx, err := sess.conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return d.pgFinishRejected("database_error", "Die Transaktion konnte nicht gestartet werden. ")
	}
	sess.tx = tx
	defer sess.rollback()
	if !st.rename {
		// Pin the snapshot before the first statement of the plan.
		var n int
		if err = sess.QueryRowContext(ctx, "SELECT count(*) FROM pg_namespace").Scan(&n); err != nil {
			return d.pgFinishRejected("database_error", "")
		}
	}
	for _, ph := range st.phases {
		pr := d.phase(ph.id)
		if ph.id == "verify" {
			break
		}
		pr.Status = "done"
		for _, step := range st.steps {
			if step.phase != ph.id {
				continue
			}
			d.hook(ph.id, step)
			if err = ctx.Err(); err != nil {
				pr.Status, pr.Reason = "failed", ctxReason(ctx)
				return d.pgRolledBack(ctx, pr, step, err)
			}
			for _, stmt := range step.stmts {
				if _, err = sess.exec(ctx, stmt); err != nil {
					return d.pgRolledBack(ctx, pr, step, err)
				}
				d.executed++
			}
			pr.ObjectsDone++
			d.report(ph.id)
		}
	}
	vp := d.phase("verify")
	d.pgVerify(ctx, vp)
	if res.Verification.State != "passed" {
		sess.rollback()
		for i := range res.Phases {
			if res.Phases[i].ID != "verify" {
				res.Phases[i].Status = "not_started"
				res.Phases[i].ObjectsDone = 0
			}
		}
		if res.Verification.State == "unavailable" {
			return d.pgFinishRejected("verification_unavailable", "Das Ergebnis konnte in derselben Transaktion nicht geprüft werden. ")
		}
		return d.pgFinishRejected("verification_failed", "Die Kopie wurde vor dem Commit verworfen. ")
	}
	if err = sess.commit(ctx); err != nil {
		for i := range res.Phases {
			res.Phases[i].Status = "unknown"
		}
		return d.pgFinishUnknown("connection_error", "Das Commit-Ergebnis ist unbekannt.")
	}
	res.Atomic = true
	res.Outcome = string(dbplan.StatusCompleted)
	res.StatementsExecuted = d.executed
	res.SourceState, res.TargetState = "intact", "complete"
	res.Message = "Das Schema wurde kopiert und in derselben Transaktion verifiziert (Objekte vorhanden, Zeilenzahlen und Prüfsummen gleich); ganz oder gar nicht."
	if st.rename {
		res.SourceState, res.TargetState = "removed", "renamed"
		res.Message = "Das Schema wurde umbenannt und in derselben Transaktion bestätigt."
	}
	return *res
}

// pgRolledBack reports a failure before the commit: nothing was kept.
func (d *dcRun) pgRolledBack(ctx context.Context, pr *core.DBCopyPhaseResult, step dcStep, err error) core.DBCopyResult {
	reason, definite := dcClassify(ctx, err)
	d.fail(pr.ID, step, reason)
	d.env.sess.rollback()
	for i := range d.res.Phases {
		p := &d.res.Phases[i]
		if p.ID != pr.ID {
			p.Status, p.ObjectsDone = "not_started", 0
		}
	}
	if definite {
		pr.Status, pr.Reason, pr.Message = "failed", reason, dcReasonText(reason)
		d.res.Atomic = true
		return d.pgFinishRejected(reason, "Die Transaktion wurde zurückgerollt. ")
	}
	pr.Status, pr.Reason, pr.Message = "unknown", reason, dcReasonText(reason)
	return d.pgFinishUnknown(reason, "Verbindung oder Zeitlimit brachen vor dem Commit ab ("+dcReasonText(reason)+"); der Server verwirft die Transaktion, bestätigt ist das hier nicht.")
}

func (d *dcRun) pgVerify(ctx context.Context, pr *core.DBCopyPhaseResult) {
	st := d.st
	v := &d.res.Verification
	v.State = "passed"
	v.Mismatches = []core.DBCopyMismatch{}
	unavailable := func(err error) {
		reason, _ := dcClassify(ctx, err)
		v.State = "unavailable"
		pr.Status, pr.Reason = "failed", reason
	}
	if st.rename {
		have, err := d.pgNames(ctx, "SELECT nspname FROM pg_namespace WHERE nspname IN ($1, $2)", st.source, st.target)
		if err != nil {
			unavailable(err)
			return
		}
		if !have[st.target] {
			d.mismatch("schema", st.target, "missing")
		}
		if have[st.source] {
			d.mismatch("schema", st.source, "still_present")
		}
	} else {
		queries := map[string]string{
			"table":    "SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relkind = 'r'",
			"sequence": "SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relkind = 'S'",
			"view":     "SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relkind = 'v'",
			"function": "SELECT p.proname || '(' || pg_get_function_identity_arguments(p.oid) || ')' FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = $1",
			"fk":       "SELECT c.relname || chr(1) || con.conname FROM pg_constraint con JOIN pg_class c ON c.oid = con.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND con.contype = 'f'",
			"trigger":  "SELECT c.relname || chr(1) || t.tgname FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND NOT t.tgisinternal",
		}
		for _, kind := range []string{"table", "sequence", "function", "fk", "view", "trigger"} {
			if len(st.expect[kind]) == 0 {
				continue
			}
			have, err := d.pgNames(ctx, queries[kind], st.target)
			if err != nil {
				unavailable(err)
				return
			}
			for _, name := range st.expect[kind] {
				if !have[strings.ReplaceAll(name, "\x00", "\x01")] {
					d.mismatch(kind, name, "missing")
				}
			}
		}
		// Fail closed: nobody but the owner has rights on the copy, also if the
		// default privileges changed after the statements were built.
		extra, err := d.pgNames(ctx, `SELECT 'x' FROM (
			SELECT nspacl AS acl, nspowner AS owner FROM pg_namespace WHERE nspname = $1
			UNION ALL SELECT c.relacl, c.relowner FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1
			UNION ALL SELECT p.proacl, p.proowner FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = $1
		) o CROSS JOIN LATERAL aclexplode(o.acl) a WHERE a.grantee <> o.owner LIMIT 1`, st.target)
		if err != nil {
			unavailable(err)
			return
		}
		if len(extra) > 0 {
			d.mismatch("schema", st.target, "still_present")
		}
		if st.withData {
			v.Checksums = true
			q := &dcQuoter{driver: "postgres"}
			for _, name := range st.tables {
				if err := ctx.Err(); err != nil {
					unavailable(err)
					return
				}
				sum := func(schema string) (int64, string, error) {
					var n int64
					var h string
					err := d.env.sess.QueryRowContext(ctx, "SELECT count(*), COALESCE(sum(('x' || substr(md5(t::text), 1, 16))::bit(64)::bigint::numeric), 0)::text FROM "+q.id(schema, name)+" t").Scan(&n, &h)
					return n, h, err
				}
				an, ah, errA := sum(st.source)
				bn, bh, errB := sum(st.target)
				if errA != nil || errB != nil {
					if errA == nil {
						errA = errB
					}
					unavailable(errA)
					return
				}
				v.TablesCompared++
				switch {
				case an != bn:
					d.mismatch("table", name, "row_count_differs")
				case ah != bh:
					d.mismatch("table", name, "checksum_differs")
				}
			}
		} else {
			v.TablesCompared = len(st.tables)
		}
	}
	if len(v.Mismatches) > 0 {
		v.State = "failed"
		pr.Status, pr.Reason = "failed", "verification_failed"
		return
	}
	pr.Status = "done"
	pr.ObjectsDone = pr.ObjectsTotal
}

// sortedKeys is used by tests and diagnostics.
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// myFingerprint hashes the definitions of the source per group (tables,
// columns, indexes, constraints, routines, parameters, triggers, views,
// events). Row data is compared separately by counts and checksums.
func (d *dcRun) myFingerprint(ctx context.Context) (map[string]string, error) {
	groups := []struct{ name, query string }{
		{"tables", "SELECT TABLE_NAME, TABLE_TYPE, ENGINE, TABLE_COLLATION, CREATE_OPTIONS, TABLE_COMMENT FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME"},
		{"columns", "SELECT TABLE_NAME, COLUMN_NAME, ORDINAL_POSITION, COLUMN_DEFAULT, IS_NULLABLE, COLUMN_TYPE, CHARACTER_SET_NAME, COLLATION_NAME, COLUMN_KEY, EXTRA, GENERATION_EXPRESSION, COLUMN_COMMENT FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME, ORDINAL_POSITION"},
		{"indexes", "SELECT TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX, COLUMN_NAME, NON_UNIQUE, SUB_PART, INDEX_TYPE, NULLABLE, INDEX_COMMENT FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX"},
		{"constraints", "SELECT TABLE_NAME, CONSTRAINT_NAME, CONSTRAINT_TYPE FROM information_schema.TABLE_CONSTRAINTS WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME, CONSTRAINT_NAME, CONSTRAINT_TYPE"},
		{"foreign_keys", "SELECT k.TABLE_NAME, k.CONSTRAINT_NAME, k.ORDINAL_POSITION, k.COLUMN_NAME, k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME, k.REFERENCED_COLUMN_NAME, r.UPDATE_RULE, r.DELETE_RULE FROM information_schema.KEY_COLUMN_USAGE k LEFT JOIN information_schema.REFERENTIAL_CONSTRAINTS r ON r.CONSTRAINT_SCHEMA = k.CONSTRAINT_SCHEMA AND r.CONSTRAINT_NAME = k.CONSTRAINT_NAME AND r.TABLE_NAME = k.TABLE_NAME WHERE k.TABLE_SCHEMA = ? AND k.REFERENCED_TABLE_NAME IS NOT NULL ORDER BY k.TABLE_NAME, k.CONSTRAINT_NAME, k.ORDINAL_POSITION"},
		{"routines", "SELECT ROUTINE_NAME, ROUTINE_TYPE, DTD_IDENTIFIER, ROUTINE_DEFINITION, IS_DETERMINISTIC, SQL_DATA_ACCESS, SECURITY_TYPE, SQL_MODE, DEFINER, ROUTINE_COMMENT FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ? ORDER BY ROUTINE_TYPE, ROUTINE_NAME"},
		{"parameters", "SELECT SPECIFIC_NAME, ROUTINE_TYPE, ORDINAL_POSITION, PARAMETER_MODE, PARAMETER_NAME, DTD_IDENTIFIER FROM information_schema.PARAMETERS WHERE SPECIFIC_SCHEMA = ? ORDER BY ROUTINE_TYPE, SPECIFIC_NAME, ORDINAL_POSITION"},
		{"triggers", "SELECT TRIGGER_NAME, EVENT_MANIPULATION, EVENT_OBJECT_TABLE, ACTION_ORDER, ACTION_TIMING, ACTION_STATEMENT, SQL_MODE, DEFINER FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ? ORDER BY TRIGGER_NAME"},
		{"views", "SELECT TABLE_NAME, VIEW_DEFINITION, CHECK_OPTION, DEFINER, SECURITY_TYPE FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME"},
		{"events", "SELECT EVENT_NAME, EVENT_DEFINITION, EVENT_TYPE, EXECUTE_AT, INTERVAL_VALUE, INTERVAL_FIELD, STATUS, ON_COMPLETION, SQL_MODE, DEFINER, EVENT_COMMENT FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ? ORDER BY EVENT_NAME"},
	}
	out := map[string]string{}
	// Default character set and collation of the database.
	var cs, co sql.NullString
	if err := d.env.sess.QueryRowContext(ctx, "SELECT DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?", d.st.source).Scan(&cs, &co); err != nil {
		return nil, err
	}
	out["schema"] = cs.String + "/" + co.String
	// The full CREATE TABLE text covers partitions, CHECK expressions, index direction and visibility.
	// The AUTO_INCREMENT counter is left out: legitimate inserts move it (known limit, see the contract).
	tables, _, err := d.myTableNames(ctx, d.st.source)
	if err != nil {
		return nil, err
	}
	names := sortedKeys(tables)
	h := sha256.New()
	q := &dcQuoter{driver: "mysql"}
	for _, n := range names {
		row, err := myShow(ctx, d.env.sess, "SHOW CREATE TABLE "+q.id(d.st.source, n))
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(h, "%s\n%s\n", n, myAutoIncRE.ReplaceAllString(row["Create Table"], ""))
	}
	out["create_tables"] = hex.EncodeToString(h.Sum(nil))
	for _, g := range groups {
		h := sha256.New()
		err := dcRows(ctx, d.env.sess, g.query, []any{d.st.source}, func(r *sql.Rows) error {
			cols, err := r.Columns()
			if err != nil {
				return err
			}
			vals := make([]sql.NullString, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err = r.Scan(ptrs...); err != nil {
				return err
			}
			for _, v := range vals {
				if v.Valid {
					fmt.Fprintf(h, "%d:%s|", len(v.String), v.String)
				} else {
					h.Write([]byte("NULL|"))
				}
			}
			h.Write([]byte{'\n'})
			return nil
		})
		if err != nil {
			return nil, err
		}
		out[g.name] = hex.EncodeToString(h.Sum(nil))
	}
	return out, nil
}

// sourceStill compares names and definitions of the source with the start of the
// run. On any difference or failure the source stays and the run reports partial.
// unlock, when set, releases a table lock first. Without it the call is the first
// check before the lock is taken.
func (d *dcRun) sourceStill(ctx context.Context, pr *core.DBCopyPhaseResult, unlock func()) bool {
	st := d.st
	release := func() {
		if unlock != nil {
			unlock()
		}
	}
	unchanged, err := d.mysqlSourceUnchanged(ctx)
	var now map[string]string
	if err == nil && unchanged {
		// Only with equal names: under LOCK TABLES an unlocked (new) table cannot be read.
		now, err = d.myFingerprint(ctx)
	}
	if err != nil {
		release()
		reason, _ := dcClassify(ctx, err)
		pr.Status, pr.Reason, pr.Message = "failed", reason, "Die Quelle konnte vor dem Löschen nicht geprüft werden; sie wurde nicht gelöscht."
		d.fail("drop_source", dcStep{kind: "database", name: st.source}, reason)
		d.skipDrop(reason)
		return false
	}
	var changed []string
	for group, sum := range d.fp {
		if now != nil && now[group] != sum {
			changed = append(changed, group)
		}
	}
	sort.Strings(changed)
	if unchanged && len(changed) == 0 {
		return true
	}
	release()
	for _, group := range changed {
		d.mismatch(group, st.source, "definition_changed")
	}
	if !unchanged {
		d.mismatch("catalog", st.source, "objects_changed")
	}
	d.res.Verification.State = "failed"
	pr.Status, pr.Reason, pr.Message = "failed", "source_changed", dcReasonText("source_changed")+" Die Quelle wurde nicht gelöscht."
	d.fail("drop_source", dcStep{kind: "database", name: st.source}, "source_changed")
	d.skipDrop("source_changed")
	return false
}

// finalSourceCheck runs right before DROP DATABASE, after the base tables are gone:
// only the planned views, routines and events may be left, and their definitions
// must be unchanged. A difference keeps the database (and the objects in it).
func (d *dcRun) finalSourceCheck(ctx context.Context, pr *core.DBCopyPhaseResult) bool {
	st := d.st
	fail := func(reason string, mismatches ...string) bool {
		for _, m := range mismatches {
			d.mismatch(m, st.source, "definition_changed")
		}
		step := dcStep{kind: "database", name: st.source}
		d.fail("drop_source", step, reason)
		pr.Status, pr.Reason, pr.Message = "failed", reason, dcReasonText(reason)+" Die Datenbank wurde nicht gelöscht."
		d.halt, d.haltReason = haltFailed, reason
		d.res.SourceState = "partially_removed"
		return false
	}
	tables, other, err := d.myTableNames(ctx, st.source)
	if err != nil {
		reason, _ := dcClassify(ctx, err)
		return fail(reason)
	}
	sets, err := myTargetSets(ctx, d.env.sess, st.source)
	if err != nil {
		reason, _ := dcClassify(ctx, err)
		return fail(reason)
	}
	expected := map[string]bool{}
	for _, n := range st.srcObjects["view"] {
		expected[n] = true
	}
	// Remaining relations: the views (as base tables or other kinds there must be none).
	if len(tables) > 0 || other > 0 || !sameSet(sets["view"], st.srcObjects["view"]) ||
		!sameSet(sets["procedure"], st.srcObjects["procedure"]) || !sameSet(sets["function"], st.srcObjects["function"]) || !sameSet(sets["event"], st.srcObjects["event"]) {
		d.mismatch("catalog", st.source, "objects_changed")
		d.res.Verification.State = "failed"
		return fail("source_changed")
	}
	now, err := d.myFingerprint(ctx)
	if err != nil {
		reason, _ := dcClassify(ctx, err)
		return fail(reason)
	}
	var changed []string
	for _, group := range []string{"routines", "parameters", "views", "events"} {
		if now[group] != d.fp[group] {
			changed = append(changed, group)
		}
	}
	if len(changed) > 0 {
		d.res.Verification.State = "failed"
		return fail("source_changed", changed...)
	}
	return true
}
