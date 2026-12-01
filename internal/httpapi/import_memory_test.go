// SPDX-License-Identifier: AGPL-3.0-only
package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MagicalWig34653/db-manager/internal/core"
	"github.com/MagicalWig34653/db-manager/internal/database"
	"github.com/MagicalWig34653/db-manager/internal/dbplan"
)

// importMemoryBudget is the documented heap growth limit of one CSV import
// (docs/BETRIEB.md, "Importspeicher"), independent of the file size.
const importMemoryBudget = 16 << 20

// streamedCSV writes a CSV of the given size class to w without holding it.
func streamedCSV(w io.Writer, rows, cell int) {
	pad := strings.Repeat("x", cell)
	line := make([]byte, 0, cell+16)
	_, _ = io.WriteString(w, "id,value\n")
	for i := 1; i <= rows; i++ {
		line = append(append(append(strconv.AppendInt(line[:0], int64(i), 10), ','), pad...), '\n')
		if _, err := w.Write(line); err != nil {
			return
		}
	}
}

// uploadRequest streams a multipart import request through a pipe.
func uploadRequest(t *testing.T, url string, meta any, rows, cell int) *http.Request {
	t.Helper()
	pr, pw := io.Pipe()
	form := multipart.NewWriter(pw)
	go func() {
		field, _ := form.CreateFormField("metadata")
		_ = json.NewEncoder(field).Encode(meta)
		file, _ := form.CreateFormFile("file", "big.csv")
		streamedCSV(file, rows, cell)
		_ = form.Close()
		_ = pw.Close()
	}()
	req, err := http.NewRequest("POST", url, pr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer token")
	req.Header.Set("Content-Type", form.FormDataContentType())
	return req
}

func peakHeapGrowth(fn func()) uint64 {
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var mu sync.Mutex
	peak := base.HeapAlloc
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(2 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				mu.Lock()
				peak = max(peak, m.HeapAlloc)
				mu.Unlock()
			}
		}
	}()
	fn()
	close(stop)
	<-done
	mu.Lock()
	defer mu.Unlock()
	return peak - min(peak, base.HeapAlloc)
}

// E2E: a ~48 MiB CSV travels through the real HTTP server (upload, plan,
// confirmed execution, job status) into SQLite. The heap stays within the
// documented budget, and the spooled upload is gone afterwards.
func TestImportHTTPLargeCSVStaysWithinMemoryBudget(t *testing.T) {
	spool := t.TempDir()
	engine, err := database.New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	api := New(engine, "token", WithImportSpoolDir(spool))
	srv := httptest.NewServer(api)
	defer srv.Close()
	c := core.Connection{Driver: "sqlite", Database: "probe", TLSMode: "verify-full"}
	if _, err = engine.Query(context.Background(), core.QueryRequest{Connection: c, SQL: "CREATE TABLE p12_rows(id INTEGER PRIMARY KEY,value TEXT)"}); err != nil {
		t.Fatal(err)
	}
	const rows, cell = 100000, 470
	input := core.ImportRequest{Connection: c, Format: "csv", Table: core.TableRef{Name: "p12_rows"}, TimeoutMS: 300000, CSV: core.CSVImportOptions{Header: true, Columns: []string{"id", "value"}}}
	var plan core.ImportPlan
	var status importJobStatus
	growth := peakHeapGrowth(func() {
		resp, err := http.DefaultClient.Do(uploadRequest(t, srv.URL+"/api/v18/imports/plan", input, rows, cell))
		if err != nil {
			t.Errorf("plan: %v", err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&plan) != nil || plan.Rows != rows || plan.ValidRows != rows {
			t.Errorf("plan status %d rows %d valid %d", resp.StatusCode, plan.Rows, plan.ValidRows)
			return
		}
		input.Confirm = &dbplan.Confirmation{Action: "import_csv"}
		input.ExpectedPlanSHA256 = plan.SHA256
		resp2, err := http.DefaultClient.Do(uploadRequest(t, srv.URL+"/api/v18/imports/execute", input, rows, cell))
		if err != nil {
			t.Errorf("execute: %v", err)
			return
		}
		defer resp2.Body.Close()
		var accepted importJobStatus
		if resp2.StatusCode != 202 || json.NewDecoder(resp2.Body).Decode(&accepted) != nil {
			t.Errorf("execute status %d", resp2.StatusCode)
			return
		}
		deadline := time.Now().Add(120 * time.Second)
		for time.Now().Before(deadline) {
			r := importStatusHTTP(api, "GET", "/api/v18/imports/"+accepted.ID, true)
			if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &status) != nil {
				t.Errorf("status %d", r.Code)
				return
			}
			if status.State == "finished" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Error("import did not finish")
	})
	if status.Result == nil || status.Result.Outcome != "completed" || status.Result.Inserted != rows {
		t.Fatalf("result %#v", status)
	}
	t.Logf("peak heap growth %d MiB for a ~%d MiB upload (budget %d MiB)", growth>>20, rows*(cell+8)>>20, importMemoryBudget>>20)
	if growth > importMemoryBudget {
		t.Fatalf("import heap grew by %d MiB, budget %d MiB", growth>>20, importMemoryBudget>>20)
	}
	res, err := engine.Query(context.Background(), core.QueryRequest{Connection: c, SQL: "SELECT count(*) FROM p12_rows"})
	if err != nil || res.Results[0].Rows[0][0].Value != strconv.Itoa(rows) {
		t.Fatalf("rows %v %v", res, err)
	}
	// The job goroutine removes the spool file right after the result is stored.
	deadline := time.Now().Add(5 * time.Second)
	for {
		left, _ := os.ReadDir(spool)
		if len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("spool files left: %d", len(left))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Rejected and failed uploads leave no spool file behind.
func TestImportHTTPSpoolIsRemovedOnEveryPath(t *testing.T) {
	spool := t.TempDir()
	engine, err := database.New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	api := New(engine, "token", WithImportSpoolDir(spool))
	c := core.Connection{Driver: "sqlite", Database: "probe", TLSMode: "verify-full"}
	if _, err = engine.Query(context.Background(), core.QueryRequest{Connection: c, SQL: "CREATE TABLE p12_rows(id INTEGER PRIMARY KEY,value TEXT)"}); err != nil {
		t.Fatal(err)
	}
	good := core.ImportRequest{Connection: c, Format: "csv", Table: core.TableRef{Name: "p12_rows"}, CSV: core.CSVImportOptions{Columns: []string{"id", "value"}}}
	// plan, invalid metadata, invalid content, unknown table, missing confirmation
	importHTTP(t, api, "plan", good, []byte("1,a\n2,b"))
	importHTTP(t, api, "plan", map[string]any{"format": "csv", "server_path": "x"}, []byte("1,a"))
	importHTTP(t, api, "plan", good, []byte("1,\xff\n"))
	missing := good
	missing.Table.Name = "nope"
	importHTTP(t, api, "plan", missing, []byte("1,a"))
	importHTTP(t, api, "execute", good, []byte("1,a"))
	if left, _ := os.ReadDir(spool); len(left) != 0 {
		t.Fatalf("spool files left: %d", len(left))
	}
}

// Startup and upload remove only spool files that no live job can still use.
func TestImportSpoolCleanupKeepsFreshFiles(t *testing.T) {
	dir := t.TempDir()
	old := dir + "/" + importSpoolPrefix + "old"
	fresh := dir + "/" + importSpoolPrefix + "fresh"
	other := dir + "/unrelated"
	for _, name := range []string{old, fresh, other} {
		if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-2 * importSpoolMaxAge)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	_ = New(nil, "token", WithImportSpoolDir(dir))
	for name, want := range map[string]bool{old: false, fresh: true, other: true} {
		if _, err := os.Stat(name); (err == nil) != want {
			t.Fatalf("%s exists=%v want %v", name, err == nil, want)
		}
	}
}
