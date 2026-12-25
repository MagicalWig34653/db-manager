// SPDX-License-Identifier: AGPL-3.0-only

package httpapi

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/MagicalWig34653/db-manager/internal/core"
)

func TestEngineErrorSendsTheCauseAsHeader(t *testing.T) {
	w := httptest.NewRecorder()
	engineError(w, &core.Error{Code: "database_error", Message: "x", Cause: "syntax"})
	if got := w.Header().Get("X-Error-Cause"); got != "syntax" {
		t.Fatalf("header %q", got)
	}
	w = httptest.NewRecorder()
	engineError(w, &core.Error{Code: "database_error", Message: "x"})
	if got, ok := w.Header()["X-Error-Cause"]; ok {
		t.Fatalf("unexpected header %q", got)
	}
}

var jargon = regexp.MustCompile(`Best-Effort|Semantik|Typaffinität|Viewmaterialisierung|Viewquellen|Engine|Sandbox|DML|Warncodes|Rohtext|Snapshot|Katalogtext|Rewrite|REGEXP_REPLACE|Speicherengine|Engineabhängig|Basistabelle|Nutzer-SQL|ADR-|Retry|ABA |DDL |Treiber`)

// Reasons, notes and warnings are written inline; the web interface shows them verbatim.
func TestInlineReasonsNotesAndWarningsAvoidDeveloperJargon(t *testing.T) {
	text := regexp.MustCompile(`(?:Reason:|"reason":|Note:|Notes:|Warnings:)\s*(?:\[\]string\{)?(?:"(?:[^"\\]|\\.)*"(?:,\s*)?)+`)
	files, err := filepath.Glob("../*/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range text.FindAllString(string(source), -1) {
			// Skip the field names themselves; only the literals are user text.
			if found := jargon.FindString(entry[strings.Index(entry, `"`):]); found != "" {
				t.Errorf("%s: %q in %s", file, found, entry)
			}
		}
	}
}

// Capability texts are shown as they are in the web interface (HIG S4).
func TestCapabilityTextsAvoidDeveloperJargon(t *testing.T) {
	a := &API{}
	check := func(name, body string) {
		if found := jargon.FindString(body); found != "" {
			t.Errorf("%s: %q in %s", name, found, body)
		}
	}
	for name, handler := range map[string]func(*httptest.ResponseRecorder){
		"export":  func(w *httptest.ResponseRecorder) { a.extendedExportCapabilities(w, nil) },
		"objects": func(w *httptest.ResponseRecorder) { a.objectExportCapabilities(w, nil) },
		"batch":   func(w *httptest.ResponseRecorder) { a.sqlBatchCapabilities(w, nil) },
	} {
		w := httptest.NewRecorder()
		handler(w)
		check(name, w.Body.String())
	}
	for driver, capability := range core.SearchCapabilities() {
		check("search "+driver, capability.Reason)
	}
}
