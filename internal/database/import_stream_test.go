// SPDX-License-Identifier: AGPL-3.0-only
package database

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/MagicalWig34653/db-manager/internal/core"
)

// The CSV parser works on a stream: records, escapes, multi-byte runes and quoted
// newlines must survive arbitrary read and buffer boundaries.
func TestCSVImportReaderSurvivesTinyReads(t *testing.T) {
	text := "a,\"b\"\"c\"\r\n\"Grüße\nzwei\",日本語\r\nx,\"\"\n,\n\"y\"\"\""
	want := [][]string{{"a", "b\"c"}, {"Grüße\nzwei", "日本語"}, {"x", ""}, {"", ""}, {"y\""}}
	for _, size := range []int{16, 17, 64} {
		br := bufio.NewReaderSize(iotest.OneByteReader(strings.NewReader(text)), size)
		reader, err := newCSVImportReader(br, core.CSVImportOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var got [][]string
		for {
			rec, err := reader.read(context.Background())
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("size %d: %v", size, err)
			}
			got = append(got, rec)
		}
		if len(got) != len(want) {
			t.Fatalf("size %d: %q", size, got)
		}
		for i := range want {
			if strings.Join(got[i], "|") != strings.Join(want[i], "|") {
				t.Fatalf("size %d record %d: %q != %q", size, i, got[i], want[i])
			}
		}
	}
}

func TestCSVImportReaderRejectsInvalidBytesInStream(t *testing.T) {
	for name, text := range map[string]string{"invalid utf-8": "a,b\n1,\xff\n", "nul": "a,b\n1,\x00\n", "truncated rune": "a,\xe6\x97"} {
		reader, _ := newCSVImportReader(bufio.NewReader(strings.NewReader(text)), core.CSVImportOptions{})
		var err error
		for err == nil {
			_, err = reader.read(context.Background())
		}
		var public *core.Error
		if err == io.EOF || !errors.As(err, &public) || public.Code != "invalid_import" {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestLimitedImportReaderAllowsExactlyMax(t *testing.T) {
	limit := errors.New("limit")
	read := func(n int) error {
		_, err := io.ReadAll(&limitedImportReader{r: bytes.NewReader(make([]byte, n)), max: 10, err: limit})
		return err
	}
	if err := read(10); err != nil {
		t.Fatal(err)
	}
	if err := read(11); !errors.Is(err, limit) {
		t.Fatal(err)
	}
}

func TestBOMReaderStripsOnlyALeadingBOM(t *testing.T) {
	for in, want := range map[string]string{"\ufeffa,b": "a,b", "a,b": "a,b", "\ufeff": "", "ab": "ab", "": "", "\ufeff\ufeffa": "\ufeffa"} {
		got, err := io.ReadAll(&bomReader{r: iotest.OneByteReader(strings.NewReader(in))})
		if err != nil || string(got) != want {
			t.Fatalf("%q -> %q %v", in, got, err)
		}
	}
}

// probeImport must catch invalid characters that straddle its chunk boundary.
func TestProbeImportValidatesAcrossChunks(t *testing.T) {
	r := core.ImportRequest{Format: "csv"}
	if err := normalizeImportOptions(&r); err != nil {
		t.Fatal(err)
	}
	good := strings.Repeat("日", 100000)
	if err := probeImport(context.Background(), r, core.ImportBytes([]byte(good))); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{good + "\xff", good + "\xe6\x97", strings.Repeat("a", 65535) + "\x00"} {
		if err := probeImport(context.Background(), r, core.ImportBytes([]byte(bad))); err == nil {
			t.Fatalf("accepted %d bytes", len(bad))
		}
	}
	if err := probeImport(context.Background(), r, core.ImportBytes(nil)); err == nil {
		t.Fatal("empty accepted")
	}
}

// changingSource serves the first `stable` opens with old and later opens with
// replacement, like a file that is replaced between plan and write pass.
type changingSource struct {
	old, replacement string
	stable           int
	opens            *int
}

func (c changingSource) Open() (io.ReadCloser, error) {
	*c.opens++
	if *c.opens <= c.stable {
		return io.NopCloser(strings.NewReader(c.old)), nil
	}
	return io.NopCloser(strings.NewReader(c.replacement)), nil
}

// The write pass must read exactly the bytes the confirmed plan was made from.
func TestSQLiteImportRejectsSourceChangedAfterPlan(t *testing.T) {
	e := testEngine(t)
	c := sqliteConnection()
	ctx := context.Background()
	execute(t, e, c, `CREATE TABLE p12_rows (id INTEGER PRIMARY KEY, value VARCHAR(100))`)
	r := importRequest(c)
	p, err := e.PlanImport(ctx, r, core.ImportBytes([]byte("1,alt")))
	if err != nil {
		t.Fatal(err)
	}
	opens := 0
	// Execute opens the file for the probe, the plan recomputation and the write pass.
	src := changingSource{old: "1,alt", replacement: "1,neu", stable: 2, opens: &opens}
	res, err := e.ExecuteImport(ctx, importConfirm(r, p), src, nil)
	var public *core.Error
	if !errors.As(err, &public) || public.Code != "plan_mismatch" {
		t.Fatalf("changed source accepted: %#v %v", res, err)
	}
	if opens != 3 {
		t.Fatalf("opens %d", opens)
	}
	if n := execute(t, e, c, "SELECT count(*) FROM p12_rows").Results[0].Rows[0][0].Value; n != "0" {
		t.Fatalf("rows committed: %s", n)
	}
}

// A multi-byte character cut by the byte limit is a size error, not an encoding error.
func TestProbeImportReportsByteLimitBeforeCutRune(t *testing.T) {
	r := core.ImportRequest{Format: "csv", MaxBytes: 3}
	if err := normalizeImportOptions(&r); err != nil {
		t.Fatal(err)
	}
	err := probeImport(context.Background(), r, core.ImportBytes([]byte("abé")))
	var public *core.Error
	if !errors.As(err, &public) || public.Code != "import_too_large" {
		t.Fatalf("%v", err)
	}
}
