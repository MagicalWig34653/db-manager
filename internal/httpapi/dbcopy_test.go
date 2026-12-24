// SPDX-License-Identifier: AGPL-3.0-only
package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MagicalWig34653/db-manager/internal/core"
	"github.com/MagicalWig34653/db-manager/internal/database"
	"github.com/MagicalWig34653/db-manager/internal/httpapi"
)

// dcFake answers the database copy routes with a canned result or error and
// records what the handler passed on. Everything else is the real engine.
type dcFake struct {
	*database.Engine
	err      error
	planSeen core.DBCopyRequest
	execSeen core.DBCopyExecuteRequest
	action   string
}

func (f *dcFake) DatabaseCopyPlan(_ context.Context, action string, r core.DBCopyRequest) (core.DBCopyPlan, error) {
	f.action, f.planSeen = action, r
	return core.DBCopyPlan{Action: action, Statements: []string{}, PlanSHA256: strings.Repeat("a", 64)}, f.err
}

func (f *dcFake) DatabaseCopyExecute(_ context.Context, action string, r core.DBCopyExecuteRequest, progress func(core.DBCopyProgress)) (core.DBCopyResult, error) {
	f.action, f.execSeen = action, r
	if progress != nil {
		panic("the HTTP layer reports no progress")
	}
	return core.DBCopyResult{Action: action, Outcome: "completed"}, f.err
}

func dumpDBCopyHTTP(t *testing.T, kind string, body []byte) {
	t.Helper()
	if dir := os.Getenv("DBM_DBCOPY_DUMP"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, t.Name()+"."+kind+".json"), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDBCopyHTTP(t *testing.T) {
	e, _ := database.New(t.TempDir(), nil)
	token := strings.Repeat("q", 32)
	fake := &dcFake{Engine: e}
	api := httpapi.New(fake, token)
	send := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if auth {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		return w
	}
	conn := `{"driver":"mysql","host":"localhost","port":3306,"username":"u","tls_mode":"disable"}`
	routes := []string{}
	for _, group := range []string{"copy", "rename"} {
		routes = append(routes, "/api/v26/databases/"+group, "/api/v26/databases/"+group+"/plan")
	}
	for _, path := range routes {
		if w := send(http.MethodPost, path, `{"connection":`+conn+`}`, false); w.Code != 401 {
			t.Fatalf("%s without token: %d", path, w.Code)
		}
		if w := send(http.MethodGet, path, "", true); w.Code != 405 && w.Code != 404 {
			t.Fatalf("%s GET: %d", path, w.Code)
		}
	}
	if w := send(http.MethodGet, "/api/v26/capabilities", "", false); w.Code != 401 {
		t.Fatalf("capabilities without token: %d", w.Code)
	}

	// Capabilities.
	w := send(http.MethodGet, "/api/v26/capabilities", "", true)
	var capabilities struct {
		Version  string                                                 `json:"contract_version"`
		Features []string                                               `json:"features"`
		Drivers  map[string]map[string]struct{ Support, Reason string } `json:"drivers"`
		Scopes   map[string][]string                                    `json:"scopes"`
		Max      int                                                    `json:"max_timeout_ms"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &capabilities) != nil || capabilities.Version != "0.26.0" || len(capabilities.Features) != 2 ||
		capabilities.Drivers["sqlite"]["database_copy"].Support != "unsupported" || capabilities.Drivers["mysql"]["database_rename"].Support != "limited" ||
		capabilities.Scopes["postgres"][1] != "database" || capabilities.Max != core.DBCopyMaxTimeoutMS {
		t.Fatalf("capabilities %d %s", w.Code, w.Body.String())
	}
	dumpDBCopyHTTP(t, "capabilities", w.Body.Bytes())

	// Plan: structured input reaches the engine, the connection defaults to verify-full.
	body := `{"connection":{"driver":"mysql","host":"localhost","port":3306,"username":"u"},"source":"a","new_name":"b","content":"structure","include":{"views":false},"resume":false,"timeout_ms":5000}`
	w = send(http.MethodPost, "/api/v26/databases/copy/plan", body, true)
	if w.Code != 200 || fake.planSeen.Connection.TLSMode != "verify-full" {
		t.Fatalf("a connection without tls_mode must default to verify-full: %d %#v", w.Code, fake.planSeen.Connection)
	}
	body = `{"connection":` + conn + `,"source":"a","new_name":"b","content":"structure","include":{"views":false},"resume":false,"timeout_ms":5000}`
	w = send(http.MethodPost, "/api/v26/databases/copy/plan", body, true)
	if w.Code != 200 || fake.action != core.OpDatabaseCopy || *fake.planSeen.Source != "a" || *fake.planSeen.NewName != "b" || *fake.planSeen.Content != "structure" ||
		fake.planSeen.Include == nil || *fake.planSeen.Include.Views || fake.planSeen.TimeoutMS != 5000 || fake.planSeen.Resume == nil || *fake.planSeen.Resume {
		t.Fatalf("plan %d %s %#v", w.Code, w.Body.String(), fake.planSeen)
	}
	w = send(http.MethodPost, "/api/v26/databases/rename/plan", `{"connection":`+conn+`,"source":"a","new_name":"b"}`, true)
	if w.Code != 200 || fake.action != core.OpDatabaseRename {
		t.Fatalf("rename plan %d %s", w.Code, w.Body.String())
	}

	// Invalid shapes are refused before the engine is called.
	fake.action = ""
	for name, request := range map[string]struct{ path, body string }{
		"unknown field":    {"/api/v26/databases/copy/plan", `{"connection":` + conn + `,"source":"a","new_name":"b","sql":"drop database a"}`},
		"two documents":    {"/api/v26/databases/copy/plan", `{"connection":` + conn + `} {}`},
		"bad driver":       {"/api/v26/databases/copy/plan", `{"connection":{"driver":"oracle","tls_mode":"disable"},"source":"a","new_name":"b"}`},
		"no confirm":       {"/api/v26/databases/copy", `{"connection":` + conn + `,"source":"a","new_name":"b","expected_plan_sha256":"` + strings.Repeat("a", 64) + `"}`},
		"no digest":        {"/api/v26/databases/copy", `{"connection":` + conn + `,"source":"a","new_name":"b","confirm":{"action":"database_copy"}}`},
		"confirm unknown":  {"/api/v26/databases/copy", `{"connection":` + conn + `,"confirm":{"action":"database_copy","x":1},"expected_plan_sha256":"` + strings.Repeat("a", 64) + `"}`},
		"progress field":   {"/api/v26/databases/copy", `{"connection":` + conn + `,"progress":true,"confirm":{"action":"database_copy"},"expected_plan_sha256":"` + strings.Repeat("a", 64) + `"}`},
		"wrong media type": {"/api/v26/databases/copy/plan", ``},
	} {
		method := http.MethodPost
		r := httptest.NewRequest(method, request.path, strings.NewReader(request.body))
		if name != "wrong media type" {
			r.Header.Set("Content-Type", "application/json")
		}
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, r)
		if rec.Code != 400 && rec.Code != 415 || fake.action != "" {
			t.Fatalf("%s: %d %s (engine called: %q)", name, rec.Code, rec.Body.String(), fake.action)
		}
	}

	// Execute passes confirmation and digest on and returns the result.
	body = `{"connection":` + conn + `,"source":"a","new_name":"b","confirm":{"action":"database_rename","target_name":"a","acknowledge_current_database":true},"expected_plan_sha256":"` + strings.Repeat("c", 64) + `","timeout_ms":120000}`
	w = send(http.MethodPost, "/api/v26/databases/rename", body, true)
	if w.Code != 200 || fake.action != core.OpDatabaseRename || fake.execSeen.Confirm.TargetName != "a" || !fake.execSeen.Confirm.AcknowledgeCurrentDatabase ||
		fake.execSeen.ExpectedPlanSHA256 != strings.Repeat("c", 64) || fake.execSeen.TimeoutMS != 120000 || !strings.Contains(w.Body.String(), `"outcome":"completed"`) {
		t.Fatalf("execute %d %s %#v", w.Code, w.Body.String(), fake.execSeen)
	}

	// Public codes map to precise statuses; unknown errors stay generic.
	for code, status := range map[string]int{"invalid_object_op": 400, "confirmation_mismatch": 400, "object_not_found": 404, "object_exists": 409, "plan_mismatch": 409, "database_busy": 409, "unsupported_action": 422, "limit_exceeded": 422, "result_too_large": 422, "nothing_to_do": 422} {
		fake.err = &core.Error{Code: code, Message: "m"}
		for _, path := range []string{"/api/v26/databases/copy/plan", "/api/v26/databases/copy"} {
			payload := `{"connection":` + conn + `,"source":"a","new_name":"b"}`
			if !strings.HasSuffix(path, "/plan") {
				payload = `{"connection":` + conn + `,"source":"a","new_name":"b","confirm":{"action":"database_copy"},"expected_plan_sha256":"` + strings.Repeat("a", 64) + `"}`
			}
			w = send(http.MethodPost, path, payload, true)
			var out struct{ Error struct{ Code string } }
			if w.Code != status || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Error.Code != code {
				t.Fatalf("%s %s: want %d got %d %s", path, code, status, w.Code, w.Body.String())
			}
		}
	}
	fake.err = context.DeadlineExceeded
	if w = send(http.MethodPost, "/api/v26/databases/copy/plan", `{"connection":`+conn+`,"source":"a","new_name":"b"}`, true); w.Code != 408 {
		t.Fatalf("deadline: %d", w.Code)
	}
	fake.err = &testErr{"dial tcp 10.0.0.9: password=secret"}
	w = send(http.MethodPost, "/api/v26/databases/copy/plan", `{"connection":`+conn+`,"source":"a","new_name":"b"}`, true)
	if w.Code != 422 || strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "10.0.0.9") {
		t.Fatalf("raw errors must not leak: %d %s", w.Code, w.Body.String())
	}
}

type testErr struct{ s string }

func (e *testErr) Error() string { return e.s }

// Without the capability the routes answer 422 unsupported_feature.
type plainEngine struct{ core.Engine }

func TestDBCopyHTTPWithoutCapability(t *testing.T) {
	e, _ := database.New(t.TempDir(), nil)
	token := strings.Repeat("q", 32)
	api := httpapi.New(plainEngine{e}, token)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		return w
	}
	conn := `{"driver":"sqlite","database":"x"}`
	if w := do(http.MethodPost, "/api/v26/databases/copy/plan", `{"connection":`+conn+`,"source":"a","new_name":"b"}`); w.Code != 422 || !strings.Contains(w.Body.String(), "unsupported_feature") {
		t.Fatalf("plan %d %s", w.Code, w.Body.String())
	}
	var c struct{ Features []string }
	w := do(http.MethodGet, "/api/v26/capabilities", "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &c) != nil || len(c.Features) != 0 {
		t.Fatalf("capabilities %d %s", w.Code, w.Body.String())
	}
}

// With the real engine, SQLite is refused with the capability reason (no connection is opened).
func TestDBCopyHTTPSQLiteIsUnsupported(t *testing.T) {
	e, _ := database.New(t.TempDir(), nil)
	token := strings.Repeat("q", 32)
	api := httpapi.New(e, token)
	r := httptest.NewRequest(http.MethodPost, "/api/v26/databases/rename/plan", strings.NewReader(`{"connection":{"driver":"sqlite","database":"x"},"source":"a","new_name":"b"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "unsupported_action") || !strings.Contains(w.Body.String(), "SQLite") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	dumpDBCopyHTTP(t, "error", w.Body.Bytes())
}
