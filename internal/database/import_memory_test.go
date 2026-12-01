// SPDX-License-Identifier: AGPL-3.0-only
package database

import (
	"compress/gzip"
	"context"
	"io"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MagicalWig34653/db-manager/internal/core"
)

// importMemoryBudget is the documented heap growth limit of one CSV import,
// independent of the file size (docs/BETRIEB.md, "Importspeicher").
const importMemoryBudget = 16 << 20

// generatedCSV is a replayable CSV near the 64 MiB file limit that is produced
// on the fly: the test itself never holds the file, so the heap measurement sees
// only what the import keeps.
type generatedCSV struct{ rows, cell int }

func (g generatedCSV) size() int {
	n := len("id,value\n")
	for i := 1; i <= g.rows; i++ {
		n += len(strconv.Itoa(i)) + 1 + g.cell + 1
	}
	return n
}
func (g generatedCSV) Open() (io.ReadCloser, error) {
	return io.NopCloser(&generatedCSVReader{g: g, pending: []byte("id,value\n"), pad: strings.Repeat("x", g.cell)}), nil
}

type generatedCSVReader struct {
	g       generatedCSV
	row     int
	pending []byte
	pad     string
}

func (r *generatedCSVReader) Read(p []byte) (int, error) {
	if len(r.pending) == 0 {
		if r.row >= r.g.rows {
			return 0, io.EOF
		}
		r.row++
		r.pending = append(append(append(strconv.AppendInt(nil, int64(r.row), 10), ','), r.pad...), '\n')
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

// measureHeapGrowth runs fn while sampling the live heap and returns the peak
// growth over the heap measured right before fn started.
func measureHeapGrowth(fn func()) uint64 {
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
				if m.HeapAlloc > peak {
					peak = m.HeapAlloc
				}
				mu.Unlock()
			}
		}
	}()
	fn()
	close(stop)
	<-done
	mu.Lock()
	defer mu.Unlock()
	if peak < base.HeapAlloc {
		return 0
	}
	return peak - base.HeapAlloc
}

// The import must not grow with the file: a ~48 MiB CSV (100000 rows) plans and
// executes within the documented heap budget, although the engine reads it
// twice for plan and execution.
func TestSQLiteImportLargeCSVStaysWithinMemoryBudget(t *testing.T) {
	e := testEngine(t)
	c := sqliteConnection()
	ctx := context.Background()
	execute(t, e, c, `CREATE TABLE p12_rows (id INTEGER PRIMARY KEY, value TEXT)`)
	file := generatedCSV{rows: 100000, cell: 470}
	if file.size() < 45<<20 {
		t.Fatalf("test file too small: %d", file.size())
	}
	r := importRequest(c)
	r.CSV.Header = true
	r.TimeoutMS = 300000
	var got core.ImportResult
	growth := measureHeapGrowth(func() {
		p, err := e.PlanImport(ctx, r, file)
		if err != nil || p.Rows != 100000 || p.ValidRows != 100000 {
			t.Errorf("plan rows=%d valid=%d err=%v", p.Rows, p.ValidRows, err)
			return
		}
		got, err = e.ExecuteImport(ctx, importConfirm(r, p), file, nil)
		if err != nil {
			t.Errorf("execute: %v", err)
		}
	})
	if got.Outcome != "completed" || got.Inserted != 100000 {
		t.Fatalf("import %#v", got)
	}
	t.Logf("file %d MiB, peak heap growth %d MiB (budget %d MiB)", file.size()>>20, growth>>20, importMemoryBudget>>20)
	if growth > importMemoryBudget {
		t.Fatalf("import heap grew by %d MiB for a %d MiB file, budget %d MiB", growth>>20, file.size()>>20, importMemoryBudget>>20)
	}
	if n := execute(t, e, c, "SELECT count(*) FROM p12_rows").Results[0].Rows[0][0].Value; n != "100000" {
		t.Fatalf("rows %s", n)
	}
}

// gzipSource compresses a source on the fly through a pipe, so neither the plain
// nor the compressed file ever exists in memory.
type gzipSource struct{ inner core.ImportSource }

func (g gzipSource) Open() (io.ReadCloser, error) {
	plain, err := g.inner.Open()
	if err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	go func() {
		z, _ := gzip.NewWriterLevel(pw, gzip.BestSpeed)
		_, err := io.Copy(z, plain)
		if err == nil {
			err = z.Close()
		}
		plain.Close()
		pw.CloseWithError(err)
	}()
	return pr, nil
}

// Decompression and charset decoding stream as well: a gzip-compressed
// ISO-8859-1 CSV of ~45 MiB expanded stays within the same budget.
func TestSQLiteImportLargeGzipCharsetCSVStaysWithinMemoryBudget(t *testing.T) {
	e := testEngine(t)
	c := sqliteConnection()
	ctx := context.Background()
	execute(t, e, c, `CREATE TABLE p12_rows (id INTEGER PRIMARY KEY, value TEXT)`)
	file := gzipSource{generatedCSV{rows: 100000, cell: 470}}
	r := importRequest(c)
	r.CSV.Header = true
	r.CSV.Charset = "iso-8859-1"
	r.Compression = "gzip"
	r.TimeoutMS = 300000
	var got core.ImportResult
	growth := measureHeapGrowth(func() {
		p, err := e.PlanImport(ctx, r, file)
		if err != nil || p.Rows != 100000 {
			t.Errorf("plan rows=%d err=%v", p.Rows, err)
			return
		}
		got, err = e.ExecuteImport(ctx, importConfirm(r, p), file, nil)
		if err != nil {
			t.Errorf("execute: %v", err)
		}
	})
	if got.Outcome != "completed" || got.Inserted != 100000 {
		t.Fatalf("import %#v", got)
	}
	t.Logf("gzip+charset: peak heap growth %d MiB (budget %d MiB)", growth>>20, importMemoryBudget>>20)
	if growth > importMemoryBudget {
		t.Fatalf("heap grew by %d MiB, budget %d MiB", growth>>20, importMemoryBudget>>20)
	}
}
