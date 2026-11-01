// SPDX-License-Identifier: AGPL-3.0-only
package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/MagicalWig34653/db-manager/internal/core"
)

// registerDBCopy registers the database copy and rename routes (OBJ-004, API 0.26).
func (a *API) registerDBCopy(mux *http.ServeMux) {
	mux.Handle("GET /api/v26/capabilities", a.auth(http.HandlerFunc(a.dbCopyCapabilities)))
	for _, route := range []struct{ action, path string }{
		{core.OpDatabaseCopy, "/api/v26/databases/copy"},
		{core.OpDatabaseRename, "/api/v26/databases/rename"},
	} {
		mux.Handle("POST "+route.path+"/plan", a.auth(a.dbCopyPlan(route.action)))
		mux.Handle("POST "+route.path, a.auth(a.dbCopyExecute(route.action)))
	}
}

func (a *API) dbCopyCapabilities(w http.ResponseWriter, r *http.Request) {
	features := []string{}
	if _, ok := a.engine.(core.DBCopyEngine); ok {
		features = append(features, core.DBCopyActions...)
	}
	writeJSON(w, 200, map[string]any{
		"contract_version": core.DBCopyContractVersion, "features": features, "mutations": true,
		"drivers": core.DBCopyCapabilities(), "scopes": core.DBCopyScopes(),
		"default_plan_timeout_ms": core.DBCopyDefaultPlanTimeoutMS, "max_plan_timeout_ms": core.DBCopyMaxPlanTimeoutMS,
		"default_timeout_ms": core.DBCopyDefaultTimeoutMS, "max_timeout_ms": core.DBCopyMaxTimeoutMS,
		"max_objects": core.DBCopyMaxObjects, "max_tables": core.DBCopyMaxTables, "max_plan_bytes": core.DBCopyMaxPlanBytes,
		"max_failures": core.DBCopyMaxFailures, "max_listed_objects": core.DBCopyMaxListed, "max_dependencies": core.DBCopyMaxDependencies,
		"max_request_bytes": MaxRequestBytes,
	})
}

func (a *API) dbCopyEngine(w http.ResponseWriter) (core.DBCopyEngine, bool) {
	engine, ok := a.engine.(core.DBCopyEngine)
	if !ok {
		fail(w, 422, "unsupported_feature", "Datenbank kopieren und umbenennen ist nicht verfügbar.")
	}
	return engine, ok
}

// dbCopyFail maps the public codes of the database copy routes to precise statuses.
func dbCopyFail(w http.ResponseWriter, err error) {
	var p *core.Error
	if errors.As(err, &p) {
		switch p.Code {
		case "invalid_object_op", "confirmation_mismatch":
			fail(w, 400, p.Code, p.Message)
			return
		case "object_not_found":
			fail(w, 404, p.Code, p.Message)
			return
		case "object_exists", "plan_mismatch", "database_busy":
			fail(w, 409, p.Code, p.Message)
			return
		}
	}
	engineError(w, err)
}

func (a *API) dbCopyPlan(action string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input core.DBCopyRequest
		input.Connection.TLSMode = "verify-full"
		if !decode(w, r, &input) || !validConnection(w, input.Connection) {
			return
		}
		engine, ok := a.dbCopyEngine(w)
		if !ok {
			return
		}
		plan, err := engine.DatabaseCopyPlan(r.Context(), action, input)
		if err != nil {
			dbCopyFail(w, err)
			return
		}
		writeJSON(w, 200, plan)
	})
}

func (a *API) dbCopyExecute(action string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			core.DBCopyRequest
			Confirm            *core.ObjectOpConfirm `json:"confirm"`
			ExpectedPlanSHA256 *string               `json:"expected_plan_sha256"`
		}
		input.Connection.TLSMode = "verify-full"
		if !decode(w, r, &input) || !validConnection(w, input.Connection) {
			return
		}
		if input.Confirm == nil || input.ExpectedPlanSHA256 == nil {
			fail(w, 400, "invalid_request", "Bestätigung und erwarteter Plan-Hash sind erforderlich.")
			return
		}
		engine, ok := a.dbCopyEngine(w)
		if !ok {
			return
		}
		// Executions may outlast the server write timeout; the response is written once, at the end.
		timeout := input.TimeoutMS
		if timeout <= 0 {
			timeout = core.DBCopyDefaultTimeoutMS
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Duration(timeout)*time.Millisecond + 60*time.Second))
		result, err := engine.DatabaseCopyExecute(r.Context(), action, core.DBCopyExecuteRequest{DBCopyRequest: input.DBCopyRequest, Confirm: *input.Confirm, ExpectedPlanSHA256: *input.ExpectedPlanSHA256}, nil)
		if err != nil {
			dbCopyFail(w, err)
			return
		}
		writeJSON(w, 200, result)
	})
}
