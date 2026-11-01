// SPDX-License-Identifier: AGPL-3.0-only
package database

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MagicalWig34653/db-manager/internal/core"
	"github.com/MagicalWig34653/db-manager/internal/dbplan"
)

func dcReq(driver, src, dst string) core.DBCopyRequest {
	return core.DBCopyRequest{Connection: core.Connection{Driver: driver}, Source: sp(src), NewName: sp(dst)}
}

func TestDBCopyRequestValidation(t *testing.T) {
	type tc struct {
		name   string
		action string
		mod    func(*core.DBCopyRequest)
		driver string
		code   string
	}
	longName := strings.Repeat("x", 65)
	cases := []tc{
		{"ok mysql", core.OpDatabaseCopy, nil, "mysql", ""},
		{"ok postgres schema", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.Scope = sp("schema") }, "postgres", ""},
		{"ok postgres database", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.Scope = sp("database") }, "postgres", ""},
		{"sqlite copy", core.OpDatabaseCopy, nil, "sqlite", "unsupported_action"},
		{"sqlite rename", core.OpDatabaseRename, nil, "sqlite", "unsupported_action"},
		{"unknown action", "database_drop", nil, "mysql", "invalid_object_op"},
		{"no source", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.Source = nil }, "mysql", "invalid_object_op"},
		{"no target", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = nil }, "mysql", "invalid_object_op"},
		{"mysql scope schema", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.Scope = sp("schema") }, "mysql", "invalid_object_op"},
		{"postgres scope table", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.Scope = sp("table") }, "postgres", "invalid_object_op"},
		{"rename with content", core.OpDatabaseRename, func(r *core.DBCopyRequest) { r.Content = sp("structure") }, "mysql", "invalid_object_op"},
		{"rename with include", core.OpDatabaseRename, func(r *core.DBCopyRequest) { r.Include = &core.DBCopyInclude{} }, "mysql", "invalid_object_op"},
		{"bad content", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.Content = sp("data") }, "mysql", "invalid_object_op"},
		{"resume postgres", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.Resume = bp(true) }, "postgres", "invalid_object_op"},
		{"resume false postgres", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.Resume = bp(false) }, "postgres", ""},
		{"negative timeout", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.TimeoutMS = -1 }, "mysql", "invalid_object_op"},
		{"plan timeout too large", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.TimeoutMS = core.DBCopyMaxPlanTimeoutMS + 1 }, "mysql", "invalid_object_op"},
		{"empty source", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.Source = sp("") }, "mysql", "invalid_object_op"},
		{"padded name", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp(" x") }, "mysql", "invalid_object_op"},
		{"control character", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp("a\tb") }, "mysql", "invalid_object_op"},
		{"nul", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp("a\x00b") }, "mysql", "invalid_object_op"},
		{"replacement char", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp("a�b") }, "mysql", "invalid_object_op"},
		{"invalid utf8", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp("a\xffb") }, "mysql", "invalid_object_op"},
		{"mysql slash", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp("a/b") }, "mysql", "invalid_object_op"},
		{"mysql dot", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp("a.b") }, "mysql", "invalid_object_op"},
		{"mysql system", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp("Performance_Schema") }, "mysql", "invalid_object_op"},
		{"mysql long", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp(longName) }, "mysql", "invalid_object_op"},
		{"mysql odd but fine", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp("ä `x\" y") }, "mysql", ""},
		{"pg schema pg_", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp("PG_temp") }, "postgres", "invalid_object_op"},
		{"pg database postgres", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.Scope = sp("database"); r.NewName = sp("postgres") }, "postgres", "invalid_object_op"},
		{"pg database template1", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.Scope = sp("database"); r.NewName = sp("template1") }, "postgres", "invalid_object_op"},
		{"pg long", core.OpDatabaseCopy, func(r *core.DBCopyRequest) { r.NewName = sp(strings.Repeat("y", 64)) }, "postgres", "invalid_object_op"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := dcReq(c.driver, "src", "dst")
			if c.mod != nil {
				c.mod(&r)
			}
			_, err := validateDBCopyRequest(c.action, r, false)
			if c.code == "" {
				if err != nil {
					t.Fatalf("unexpected %v", err)
				}
				return
			}
			requireMutationCode(t, err, c.code)
		})
	}
	// Execution allows the long limit, a plan does not.
	r := dcReq("mysql", "src", "dst")
	r.TimeoutMS = core.DBCopyMaxTimeoutMS
	if _, err := validateDBCopyRequest(core.OpDatabaseCopy, r, true); err != nil {
		t.Fatal(err)
	}
	if _, err := validateDBCopyRequest(core.OpDatabaseCopy, r, false); err == nil {
		t.Fatal("plan accepted the execution limit")
	}
	r.TimeoutMS = core.DBCopyMaxTimeoutMS + 1
	if _, err := validateDBCopyRequest(core.OpDatabaseCopy, r, true); err == nil {
		t.Fatal("execution accepted a limit above the maximum")
	}
}

func TestDBCopyCapabilitiesAreComplete(t *testing.T) {
	c := core.DBCopyCapabilities()
	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		for _, action := range core.DBCopyActions {
			got := c.Get(driver, action)
			if got.Support == "" || got.Reason == "" {
				t.Errorf("%s %s: %#v", driver, action, got)
			}
			if driver == "sqlite" && got.Support != dbplan.Unsupported {
				t.Errorf("sqlite %s must be unsupported", action)
			}
			if driver != "sqlite" && got.Support != dbplan.Limited {
				t.Errorf("%s %s: no unlimited support is promised", driver, action)
			}
		}
	}
	scopes := core.DBCopyScopes()
	if len(scopes["sqlite"]) != 0 || scopes["mysql"][0] != "database" || scopes["postgres"][0] != "schema" {
		t.Fatalf("scopes %#v", scopes)
	}
}

func TestDBCopySQLiteIsUnsupported(t *testing.T) {
	e := testEngine(t)
	for _, action := range core.DBCopyActions {
		_, err := e.DatabaseCopyPlan(context.Background(), action, dcReq("sqlite", "a", "b"))
		requireMutationCode(t, err, "unsupported_action")
		_, err = e.DatabaseCopyExecute(context.Background(), action, core.DBCopyExecuteRequest{DBCopyRequest: dcReq("sqlite", "a", "b"), Confirm: core.ObjectOpConfirm{Action: action}, ExpectedPlanSHA256: strings.Repeat("0", 64)}, nil)
		requireMutationCode(t, err, "unsupported_action")
	}
}

func TestDBCopyRewriteQualified(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"select `a`.`t`.`c` from `a`.`t`", "select `b`.`t`.`c` from `b`.`t`"},
		{"select 'x `a`. y' from `a`.`t`", "select 'x `a`. y' from `b`.`t`"},
		{`select "` + "`a`." + `" from ` + "`a`.`t`", `select "` + "`a`." + `" from ` + "`b`.`t`"},
		{"select 'it''s `a`.' from `a`.`t`", "select 'it''s `a`.' from `b`.`t`"},
		{`select 'back\\' from ` + "`a`.`t`", `select 'back\\' from ` + "`b`.`t`"},
		{"select `a` from `a`.`t` -- `a`.`x`\n, `a`.`y`", "select `a` from `b`.`t` -- `a`.`x`\n, `b`.`y`"},
		{"select 1 /* `a`.`z` */ from `a`.`t`", "select 1 /* `a`.`z` */ from `b`.`t`"},
		{"select * from `other`.`t`, `ab`.`t`, `a`", "select * from `other`.`t`, `ab`.`t`, `a`"},
		{"select * from `we``ird`.`t`", "select * from `b`.`t`"},
	} {
		src := "a"
		if strings.Contains(c.in, "we``ird") {
			src = "we`ird"
		}
		if got := dcRewriteQualified(c.in, src, "b"); got != c.want {
			t.Errorf("rewrite %q\n got %q\nwant %q", c.in, got, c.want)
		}
	}
	if got := dcRewriteQualified("`a`.t", "a", "we`ird"); got != "`we``ird`.t" {
		t.Errorf("target quoting %q", got)
	}
	// Only the header of a trigger is rewritten; the user body keeps its text.
	trigger := myDef{kind: "trigger", text: "CREATE DEFINER=`root`@`%` TRIGGER `a`.tr AFTER INSERT ON `a`.child FOR EACH ROW INSERT INTO `a`.audit VALUES (1)"}
	want := "CREATE DEFINER=`root`@`%` TRIGGER `b`.tr AFTER INSERT ON `b`.child FOR EACH ROW INSERT INTO `a`.audit VALUES (1)"
	if got := dcRewriteDefinition(trigger, "a", "b"); got != want {
		t.Errorf("trigger %q", got)
	}
	for _, kind := range []string{"function", "procedure", "event"} {
		d := myDef{kind: kind, text: "CREATE x `a`.`t`"}
		if dcRewriteDefinition(d, "a", "b") != d.text {
			t.Errorf("%s body was rewritten", kind)
		}
	}
}

func TestDBCopyMentionsSchema(t *testing.T) {
	for text, want := range map[string]bool{
		"insert into `src`.t values (1)": true,
		"insert into src.t values (1)":   true,
		"select 1 from mysrc.t":          false,
		"select 'src' from t":            false,
		"insert into t values ('x')":     false,
		"select * from other.src":        false,
		"call src.p()":                   true,
		"select * from `s``rc`.t":        false,
		"select src.t.c from src.t":      true,
	} {
		if got := dcMentionsSchema(text, "src"); got != want {
			t.Errorf("%q: got %v want %v", text, got, want)
		}
	}
	if !dcMentionsSchema("select * from `we``ird`.t", "we`ird") {
		t.Error("quoted schema with backtick not found")
	}
}

func TestDBCopyTimeRisk(t *testing.T) {
	mib := int64(1 << 20)
	for _, c := range []struct {
		est  core.DBCopyEstimate
		want string
	}{
		{core.DBCopyEstimate{TimeoutMS: 10000}, "unknown"},
		{core.DBCopyEstimate{DataBytes: &mib, TimeoutMS: 0}, "unknown"},
		{core.DBCopyEstimate{DataBytes: &mib, TimeoutMS: 600000}, "low"},
		{core.DBCopyEstimate{DataBytes: dcPtr(int64(4000) * mib), TimeoutMS: 600000}, "medium"},
		{core.DBCopyEstimate{DataBytes: dcPtr(int64(300) * mib), IndexBytes: dcPtr(int64(200) * mib), TimeoutMS: 30000}, "high"},
	} {
		if got := dcTimeRisk(c.est); got != c.want {
			t.Errorf("%#v: got %s want %s", c.est, got, c.want)
		}
	}
}

func dcPtr[T any](v T) *T { return &v }

func TestDBCopyDigestBindsModeAndStatements(t *testing.T) {
	base := &dcState{action: core.OpDatabaseCopy, driver: "mysql", scope: "database", source: "a", target: "b", view: core.DBCopyPlan{Content: "structure_and_data"}}
	r := dcReq("mysql", "a", "b")
	stmts := []string{"CREATE DATABASE `b`"}
	sum := func(mod func(*dcState, *core.DBCopyRequest), stmts []string) string {
		s := *base
		rr := r
		if mod != nil {
			mod(&s, &rr)
		}
		out, err := dcDigest(&s, rr, stmts)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	ref := sum(nil, stmts)
	if ref != sum(nil, stmts) || len(ref) != 64 {
		t.Fatal("digest is not deterministic")
	}
	for name, other := range map[string]string{
		"statement": sum(nil, []string{"CREATE DATABASE `c`"}),
		"order":     sum(nil, []string{"x", "CREATE DATABASE `b`"}),
		"action":    sum(func(s *dcState, _ *core.DBCopyRequest) { s.action = core.OpDatabaseRename }, stmts),
		"target":    sum(func(s *dcState, _ *core.DBCopyRequest) { s.target = "c" }, stmts),
		"scope":     sum(func(s *dcState, _ *core.DBCopyRequest) { s.scope = "schema" }, stmts),
		"content":   sum(func(s *dcState, _ *core.DBCopyRequest) { s.view.Content = "structure" }, stmts),
		"resume":    sum(func(s *dcState, _ *core.DBCopyRequest) { s.resume = true }, stmts),
		"views":     sum(func(_ *dcState, r *core.DBCopyRequest) { r.Include = &core.DBCopyInclude{Views: bp(false)} }, stmts),
		"events":    sum(func(_ *dcState, r *core.DBCopyRequest) { r.Include = &core.DBCopyInclude{Events: bp(false)} }, stmts),
	} {
		if other == ref {
			t.Errorf("%s does not change the digest", name)
		}
	}
	// Explicit defaults equal absent options.
	if sum(func(_ *dcState, r *core.DBCopyRequest) { r.Include = &core.DBCopyInclude{Views: bp(true)} }, stmts) != ref {
		t.Error("an explicit default changes the digest")
	}
}

func TestDBCopyBusyGuard(t *testing.T) {
	var b dbCopyBusy
	if !b.acquire("a", "b") || b.acquire("b", "c") || b.acquire("a") {
		t.Fatal("overlapping holders must be refused")
	}
	if !b.acquire("c") {
		t.Fatal("a refused request must not keep a partial hold")
	}
	b.release("a", "b")
	if !b.acquire("a", "b") {
		t.Fatal("release")
	}
	keys := dcBusyKeys(core.Connection{Driver: "mysql", Host: "DB", Port: 3306}, &dcState{driver: "mysql", scope: "database", source: "Src", target: "DST"})
	other := dcBusyKeys(core.Connection{Driver: "mysql", Host: "db", Port: 3306}, &dcState{driver: "mysql", scope: "database", source: "src", target: "dst"})
	if keys[0] != other[0] || keys[1] != other[1] {
		t.Fatalf("mysql names are case folded: %v %v", keys, other)
	}
	pg := dcBusyKeys(core.Connection{Driver: "postgres", Host: "db", Port: 5432}, &dcState{driver: "postgres", scope: "schema", source: "Src", target: "dst"})
	pg2 := dcBusyKeys(core.Connection{Driver: "postgres", Host: "db", Port: 5432}, &dcState{driver: "postgres", scope: "schema", source: "src", target: "dst"})
	if pg[0] == pg2[0] {
		t.Fatal("postgres names are case sensitive")
	}
	if dcBusyKeys(core.Connection{Driver: "postgres", Host: "db", Port: 5432}, &dcState{driver: "postgres", scope: "database", source: "src", target: "dst"})[1] == pg2[1] {
		t.Fatal("schema and database share a key")
	}
}

func TestDBCopyClassify(t *testing.T) {
	ctx := context.Background()
	if reason, definite := dcClassify(ctx, errors.New("boom")); reason != "connection_error" || definite {
		t.Fatalf("%s %v", reason, definite)
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if reason, definite := dcClassify(done, errors.New("x")); reason != "canceled" || definite {
		t.Fatalf("%s %v", reason, definite)
	}
	late, cancel2 := context.WithTimeout(ctx, time.Nanosecond)
	defer cancel2()
	<-late.Done()
	if reason, definite := dcClassify(late, errors.New("x")); reason != "timeout" || definite {
		t.Fatalf("%s %v", reason, definite)
	}
	for _, reason := range []string{"canceled", "timeout", "connection_error", "verification_failed", "source_changed", "blocked", "permission_denied", "objects_failed", "no_such_reason"} {
		if dcReasonText(reason) == "" {
			t.Errorf("no text for %s", reason)
		}
	}
}

func TestDBCopyTableOrder(t *testing.T) {
	tables := []myTable{{name: "c"}, {name: "a"}, {name: "b"}, {name: "x"}, {name: "y"}}
	fks := []myFK{
		{table: "a", refTable: "b"}, {table: "b", refTable: "c"}, {table: "a", refTable: "a"},
		{table: "x", refTable: "y"}, {table: "y", refTable: "x"}, {table: "a", refTable: "elsewhere"},
	}
	order := myTableOrder(tables, fks)
	pos := map[string]int{}
	for i, n := range order {
		pos[n] = i
	}
	if len(order) != 5 || !(pos["c"] < pos["b"] && pos["b"] < pos["a"]) {
		t.Fatalf("order %v", order)
	}
}

func TestDBCopyFinishBuildsConfirmation(t *testing.T) {
	st := &dcState{action: core.OpDatabaseRename, driver: "mysql", scope: "database", source: "a", target: "b", destructive: true, typed: "a", currentDB: true,
		phases: []dcPhase{{"create_database", "x", false}, {"drop_source", "y", true}},
		steps:  []dcStep{{phase: "create_database", kind: "database", name: "b", stmts: []string{"CREATE DATABASE `b`"}}, {phase: "drop_source", kind: "database", name: "a", stmts: []string{"DROP DATABASE `a`"}}}}
	st.view = core.DBCopyPlan{Content: "structure_and_data", Blockers: []string{"x"}}
	if err := dcFinish(st, dcReq("mysql", "a", "b")); err != nil {
		t.Fatal(err)
	}
	v := st.view
	if v.Executable || len(v.Statements) != 2 || len(v.Phases) != 2 || !v.Phases[1].Destructive || v.Phases[1].Statements != 1 ||
		!v.Confirmation.Destructive || v.Confirmation.TargetName != "a" || !v.Confirmation.CurrentDatabase || v.PlanSHA256 == "" ||
		v.Warnings == nil || v.Dependencies == nil || v.Objects == nil || v.Estimate.TimeRisk != "unknown" {
		t.Fatalf("plan %#v", v)
	}
	empty := &dcState{driver: "mysql"}
	requireMutationCode(t, dcFinish(empty, dcReq("mysql", "a", "b")), "nothing_to_do")
	huge := &dcState{driver: "mysql", phases: []dcPhase{{"p", "x", false}}, steps: []dcStep{{phase: "p", stmts: []string{strings.Repeat("x", core.DBCopyMaxPlanBytes+1)}}}}
	requireMutationCode(t, dcFinish(huge, dcReq("mysql", "a", "b")), "result_too_large")
}

func TestDBCopyNewResultAndPhases(t *testing.T) {
	st := &dcState{phases: []dcPhase{{"a", "A", false}, {"b", "B", false}}, steps: []dcStep{{phase: "a", stmts: []string{"1", "2"}}, {phase: "a", stmts: []string{"3"}}, {phase: "b", stmts: []string{"4"}}}}
	res := dcNewResult(st)
	if res.StatementsTotal != 4 || len(res.Phases) != 2 || res.Phases[0].ObjectsTotal != 2 || res.Phases[1].Status != "not_started" || res.SourceState != "intact" || res.TargetState != "absent" ||
		res.Failures == nil || res.Verification.State != "not_run" || res.Verification.Mismatches == nil {
		t.Fatalf("%#v", res)
	}
	st.resume = true
	if dcNewResult(st).TargetState != "partial" {
		t.Fatal("a resumed run starts with a partial target")
	}
	// The failure list is bounded and reports truncation.
	run := &dcRun{res: res}
	for i := 0; i < core.DBCopyMaxFailures+5; i++ {
		run.fail("a", dcStep{kind: "table", name: "t"}, "timeout")
	}
	if len(run.res.Failures) != core.DBCopyMaxFailures || !run.res.FailuresTruncated {
		t.Fatalf("failures %d truncated %v", len(run.res.Failures), run.res.FailuresTruncated)
	}
	for i := 0; i < core.DBCopyMaxFailures+5; i++ {
		run.mismatch("fk", "t\x00c", "missing")
	}
	if len(run.res.Verification.Mismatches) != core.DBCopyMaxFailures || !run.res.Verification.MismatchesTruncated || run.res.Verification.Mismatches[0].Name != "t.c" || run.res.Verification.Mismatches[0].Kind != "foreign_key" {
		t.Fatalf("mismatches %#v", run.res.Verification.Mismatches[:1])
	}
}

func TestDBCopyIsWrite(t *testing.T) {
	d := &dcRun{}
	for stmt, want := range map[string]bool{
		"CREATE DATABASE x": true, "INSERT INTO t SELECT 1": true, "ALTER TABLE t": true, "DROP TABLE t": true,
		"SET SESSION sql_mode = ''": false, "USE x": false, "LOCK TABLES t WRITE": false, "UNLOCK TABLES": false, "select 1": false, "  set x": false,
	} {
		if got := d.isWrite(stmt); got != want {
			t.Errorf("%q: %v", stmt, got)
		}
	}
}

func TestDBCopySameSet(t *testing.T) {
	if !sameSet(map[string]bool{"a": true, "b": true}, []string{"b", "a"}) || sameSet(map[string]bool{"a": true}, []string{"a", "b"}) || sameSet(map[string]bool{"a": true, "c": true}, []string{"a", "b"}) || !sameSet(nil, nil) {
		t.Fatal("sameSet")
	}
}

// The published schema and the code agree on versions, limits and enumerations.
func TestDBCopyContractMatchesCode(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/api-v0.26.0.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Info       struct{ Version string } `json:"info"`
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err = json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Info.Version != core.DBCopyContractVersion {
		t.Fatalf("version %s vs %s", spec.Info.Version, core.DBCopyContractVersion)
	}
	maximum := func(schema, field string) int {
		var p struct{ Maximum int }
		if err := json.Unmarshal(spec.Components.Schemas[schema].Properties[field], &p); err != nil {
			t.Fatal(err)
		}
		return p.Maximum
	}
	if maximum("DBCopyRequest", "timeout_ms") != core.DBCopyMaxPlanTimeoutMS || maximum("DBRenameRequest", "timeout_ms") != core.DBCopyMaxPlanTimeoutMS ||
		maximum("DBCopyExecuteRequest", "timeout_ms") != core.DBCopyMaxTimeoutMS || maximum("DBRenameExecuteRequest", "timeout_ms") != core.DBCopyMaxTimeoutMS {
		t.Fatal("timeout limits differ from the contract")
	}
	items := func(schema, field string) int {
		var p struct{ MaxItems int }
		if err := json.Unmarshal(spec.Components.Schemas[schema].Properties[field], &p); err != nil {
			t.Fatal(err)
		}
		return p.MaxItems
	}
	if items("DBCopyPlan", "objects") != core.DBCopyMaxListed || items("DBCopyPlan", "dependencies") != core.DBCopyMaxDependencies ||
		items("DBCopyResult", "failures") != core.DBCopyMaxFailures || items("DBCopyVerification", "mismatches") != core.DBCopyMaxFailures {
		t.Fatal("list limits differ from the contract")
	}
	// Every action, scope and request field of the code is part of the schema.
	for _, field := range []string{"connection", "source", "new_name", "scope", "content", "include", "resume", "timeout_ms"} {
		if _, ok := spec.Components.Schemas["DBCopyRequest"].Properties[field]; !ok {
			t.Errorf("DBCopyRequest lacks %s", field)
		}
	}
	typ := reflect.TypeOf(core.DBCopyRequest{})
	for i := 0; i < typ.NumField(); i++ {
		tag := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if _, ok := spec.Components.Schemas["DBCopyRequest"].Properties[tag]; !ok {
			t.Errorf("request field %s is not in the contract", tag)
		}
	}
	for _, c := range []struct {
		schema string
		typ    reflect.Type
	}{{"DBCopyPlan", reflect.TypeOf(core.DBCopyPlan{})}, {"DBCopyResult", reflect.TypeOf(core.DBCopyResult{})}, {"DBCopyEstimate", reflect.TypeOf(core.DBCopyEstimate{})},
		{"DBCopyVerification", reflect.TypeOf(core.DBCopyVerification{})}, {"DBCopyPhaseResult", reflect.TypeOf(core.DBCopyPhaseResult{})}, {"DBCopyObject", reflect.TypeOf(core.DBCopyObject{})},
		{"DBCopyFailure", reflect.TypeOf(core.DBCopyFailure{})}, {"DBCopyMismatch", reflect.TypeOf(core.DBCopyMismatch{})}, {"DBCopyPhasePlan", reflect.TypeOf(core.DBCopyPhasePlan{})}} {
		have := map[string]bool{}
		for i := 0; i < c.typ.NumField(); i++ {
			tag := strings.Split(c.typ.Field(i).Tag.Get("json"), ",")[0]
			have[tag] = true
			if _, ok := spec.Components.Schemas[c.schema].Properties[tag]; !ok {
				t.Errorf("%s: field %s is not in the contract", c.schema, tag)
			}
		}
		for field := range spec.Components.Schemas[c.schema].Properties {
			if !have[field] {
				t.Errorf("%s: contract field %s is not in the code", c.schema, field)
			}
		}
	}
}

// Every reason the code can report is part of the contract enumeration (review W-2).
func TestDBCopyReasonsAreInContract(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/api-v0.26.0.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err = json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	enumOf := func(schema, field string) []string {
		var v struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(spec.Components.Schemas[schema], &v); err != nil {
			t.Fatal(err)
		}
		return v.Properties[field].Enum
	}
	for _, c := range [][2]string{{"DBCopyResult", "reason"}, {"DBCopyPhaseResult", "reason"}, {"DBCopyFailure", "reason"}} {
		have := map[string]bool{}
		for _, r := range enumOf(c[0], c[1]) {
			have[r] = true
		}
		var want []string
		for k := range dcReasonTexts {
			want = append(want, k)
		}
		for k := range reasonText {
			want = append(want, k)
		}
		want = append(want, "objects_failed", "copy_incomplete", "verification_unavailable", "source_changed")
		for _, r := range want {
			if !have[r] {
				t.Errorf("%s.%s: reason %q missing in the contract", c[0], c[1], r)
			}
		}
	}
}
