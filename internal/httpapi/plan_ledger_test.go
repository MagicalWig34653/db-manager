// SPDX-License-Identifier: AGPL-3.0-only
package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MagicalWig34653/db-manager/internal/core"
	"github.com/MagicalWig34653/db-manager/internal/database"
	"github.com/MagicalWig34653/db-manager/internal/dbplan"
)

// End to end over HTTP: a confirmed CSV import executed on instance A is
// refused as a replay on instance B and after a restart, both sharing one data
// directory; nothing is inserted twice.
func TestImportHTTPPlanSingleUseAcrossInstancesAndRestart(t *testing.T) {
	dir := t.TempDir()
	instance := func() (*database.Engine, *API) {
		engine, err := database.New(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		return engine, New(engine, "token")
	}
	engineA, apiA := instance()
	_, apiB := instance()
	c := core.Connection{Driver: "sqlite", Database: "probe", TLSMode: "verify-full"}
	if _, err := engineA.Query(context.Background(), core.QueryRequest{Connection: c, SQL: "CREATE TABLE ledger_http(id INTEGER PRIMARY KEY, value TEXT)"}); err != nil {
		t.Fatal(err)
	}
	input := core.ImportRequest{Connection: c, Format: "csv", Table: core.TableRef{Name: "ledger_http"}, CSV: core.CSVImportOptions{Columns: []string{"id", "value"}}}
	file := []byte("1,hello\n2,world")
	response := importHTTP(t, apiA, "plan", input, file)
	var p core.ImportPlan
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &p) != nil {
		t.Fatal(response.Code, response.Body.String())
	}
	input.Confirm = &dbplan.Confirmation{Action: "import_csv"}
	input.ExpectedPlanSHA256 = p.SHA256
	response = importHTTP(t, apiA, "execute", input, file)
	var accepted importJobStatus
	if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &accepted) != nil {
		t.Fatal(response.Code, response.Body.String())
	}
	if status := awaitImportHTTP(t, apiA, accepted.ID); status.Result.Outcome != "completed" || status.Result.Inserted != 2 {
		t.Fatalf("first run %#v", status)
	}
	refused := func(api *API, where string) {
		t.Helper()
		response := importHTTP(t, api, "execute", input, file)
		if response.Code != 409 || !strings.Contains(response.Body.String(), "plan_mismatch") || !strings.Contains(response.Body.String(), "verbraucht") {
			t.Fatalf("%s: replay not refused: %d %s", where, response.Code, response.Body.String())
		}
	}
	refused(apiB, "second instance")
	_, restarted := instance()
	refused(restarted, "after restart")
	result, err := engineA.Query(context.Background(), core.QueryRequest{Connection: c, SQL: "SELECT COUNT(*) FROM ledger_http"})
	if err != nil {
		t.Fatal(err)
	}
	if n := result.Results[0].Rows[0][0].Value; n != "2" {
		t.Fatalf("replay inserted rows: %s", n)
	}
}
