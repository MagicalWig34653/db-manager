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
