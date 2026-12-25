// SPDX-License-Identifier: AGPL-3.0-only

package database

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/MagicalWig34653/db-manager/internal/core"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestSafeNamesTheCauseOfAFailedStatement(t *testing.T) {
	for _, tc := range []struct {
		err   error
		cause string
	}{
		{&mysql.MySQLError{Number: 1045}, "login"},
		{&pgconn.PgError{Code: "28P01"}, "login"},
		{fmt.Errorf("connect: %w", &pgconn.PgError{Code: "28000"}), "login"},
		{&mysql.MySQLError{Number: 1142}, "permission"},
		{&pgconn.PgError{Code: "42501"}, "permission"},
		{&mysql.MySQLError{Number: 1064}, "syntax"},
		{&pgconn.PgError{Code: "42601"}, "syntax"},
		{&mysql.MySQLError{Number: 1146}, "unknown_name"},
		{&pgconn.PgError{Code: "42703"}, "unknown_name"},
		{&mysql.MySQLError{Number: 1205}, ""},
		{errors.New("password /private/path SQL"), ""},
	} {
		var public *core.Error
		if !errors.As(safe(context.Background(), tc.err), &public) {
			t.Fatalf("%v: not a public error", tc.err)
		}
		if public.Code != "database_error" || public.Cause != tc.cause {
			t.Errorf("%v: code %q cause %q, want database_error %q", tc.err, public.Code, public.Cause, tc.cause)
		}
	}
}

func TestSQLiteStatementErrorsNameTheCause(t *testing.T) {
	e := testEngine(t)
	for sql, cause := range map[string]string{
		"SELEC * FORM nothing":        "syntax",
		"SELECT * FROM missing_table": "unknown_name",
		"SELECT missing_column":       "unknown_name",
	} {
		_, err := e.Query(context.Background(), core.QueryRequest{Connection: sqliteConnection(), SQL: sql, MaxRows: 10})
		var public *core.Error
		if !errors.As(err, &public) || public.Cause != cause {
			t.Errorf("%s: %#v, want cause %q", sql, err, cause)
		}
	}
}
