// SPDX-License-Identifier: AGPL-3.0-only
package httpapi

import (
	"github.com/MagicalWig34653/db-manager/internal/core"
	"net/http"
)

func (a *API) registerExtendedExport(mux *http.ServeMux) {
	mux.Handle("GET /api/v21/capabilities", a.auth(http.HandlerFunc(a.extendedExportCapabilities)))
	mux.Handle("GET /api/v25/capabilities", a.auth(http.HandlerFunc(a.objectExportCapabilities)))
	mux.Handle("POST /api/v21/export", a.auth(WithRouteClass(ClassStandard, http.HandlerFunc(a.exportDownload))))
}
func (a *API) extendedExportCapabilities(w http.ResponseWriter, r *http.Request) {
	_, available := a.engine.(core.ExportEngine)
	writeJSON(w, 200, map[string]any{
		"contract_version": core.ExtendedExportContractVersion, "available": available, "formats": core.ExportFormats(),
		"drivers": []map[string]any{
			{"driver": "sqlite", "state": "limited", "views_as_tables": true, "definer": []string{"omit"}, "compatibility": []string{"native", "data-only"}, "data_statements": []string{"insert", "insert-ignore", "replace"}, "reason": "Die Datei wird während des Exports gesperrt gelesen. Sichten werden als Tabellen ohne feste Spaltentypen ausgegeben. Trigger, Routinen und Events fehlen."},
			{"driver": "mysql", "state": "limited", "views_as_tables": true, "definer": []string{"omit"}, "compatibility": []string{"native", "data-only"}, "data_statements": []string{"insert", "insert-ignore", "replace"}, "reason": "Tabellen nur mit InnoDB. Bei Sichten ist nicht sicher, dass alle Daten denselben Stand haben. Trigger, Routinen, Events und Angaben zum Ersteller (DEFINER) fehlen."},
			{"driver": "postgres", "state": "limited", "views_as_tables": true, "definer": []string{"omit"}, "compatibility": []string{"native", "data-only"}, "data_statements": []string{"insert"}, "reason": "Sichten gehen nur mit üblichen Spaltentypen; bei Quellen außerhalb der Datenbank ist der Stand nicht gesichert. Eigentümer, Sequenzen, Trigger, Routinen und Events fehlen."},
		}, "max_bytes": core.ExportMaxBytes, "max_rows": core.ExportMaxRows, "max_timeout_ms": core.ExportMaxTimeoutMS, "max_tables": core.ExportMaxTables, "max_request_bytes": MaxRequestBytes,
	})
}

// objectExportCapabilities is the v21 response plus the object options (API 0.25).
func (a *API) objectExportCapabilities(w http.ResponseWriter, r *http.Request) {
	_, available := a.engine.(core.ExportEngine)
	writeJSON(w, 200, map[string]any{
		"contract_version": core.ExtendedExportContractVersion, "available": available, "formats": core.ExportFormats(),
		"drivers": []map[string]any{
			{"driver": "sqlite", "state": "limited", "views_as_tables": true, "definer": []string{"omit"}, "objects": []string{"views", "triggers"}, "if_not_exists_objects": []string{"views", "triggers"}, "compatibility": []string{"native", "data-only"}, "data_statements": []string{"insert", "insert-ignore", "replace"}, "reason": "Die Datei wird während des Exports gesperrt gelesen. Sichten werden als Tabellen ohne feste Spaltentypen ausgegeben. Als Objekte gehen Sichten und Trigger mit, keine Routinen oder Events."},
			{"driver": "mysql", "state": "limited", "views_as_tables": true, "definer": []string{"omit", "preserve"}, "objects": []string{"views", "routines", "triggers", "events"}, "if_not_exists_objects": []string{"routines", "triggers", "events"}, "compatibility": []string{"native", "data-only"}, "data_statements": []string{"insert", "insert-ignore", "replace"}, "reason": "Tabellen nur mit InnoDB. Bei Sichten und Objekten ist nicht sicher, dass alles denselben Stand hat. Der Ersteller (DEFINER) wird normalerweise weggelassen; Sichten lassen sich nur in eine Datenbank mit gleichem Namen zurückspielen."},
			{"driver": "postgres", "state": "limited", "views_as_tables": true, "definer": []string{"omit"}, "objects": []string{"views", "routines", "triggers"}, "if_not_exists_objects": []string{"routines"}, "compatibility": []string{"native", "data-only"}, "data_statements": []string{"insert"}, "reason": "Sichten gehen nur mit üblichen Spaltentypen; bei Quellen außerhalb der Datenbank ist der Stand nicht gesichert. Sichten, Funktionen, Prozeduren und Trigger gehen mit; Eigentümer, Rechte, Sequenzen, Typen, Regeln, Aggregate und Events fehlen."},
		}, "max_bytes": core.ExportMaxBytes, "max_rows": core.ExportMaxRows, "max_timeout_ms": core.ExportMaxTimeoutMS, "max_tables": core.ExportMaxTables, "objects_contract_version": core.ExportObjectsContractVersion, "max_objects": core.ExportMaxObjects, "max_object_bytes": core.ExportMaxObjectBytes, "max_request_bytes": MaxRequestBytes,
	})
}
