// SPDX-License-Identifier: AGPL-3.0-only

package database

import (
	"errors"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/ncruces/go-sqlite3"
)

// errorCause names why a statement or login failed, without exposing the server's
// message: "login", "permission", "syntax", "unknown_name" or "" if unknown.
func errorCause(err error) string {
	var my *mysql.MySQLError
	var pg *pgconn.PgError
	var lite *sqlite3.Error
	switch {
	case errors.As(err, &my):
		switch my.Number {
		case 1045, 1698:
			return "login"
		case 1044, 1142, 1143, 1227, 1370:
			return "permission"
		case 1064:
			return "syntax"
		case 1049, 1054, 1146, 1305:
			return "unknown_name"
		}
	case errors.As(err, &pg):
		switch pg.Code {
		case "28000", "28P01":
			return "login"
		case "42501":
			return "permission"
		case "42601":
			return "syntax"
		case "3D000", "3F000", "42703", "42883", "42P01":
			return "unknown_name"
		}
	case errors.As(err, &lite):
		// SQLite has one generic code for these; only the message tells them apart.
		message := lite.Error()
		switch {
		case strings.Contains(message, "syntax error"), strings.Contains(message, "incomplete input"):
			return "syntax"
		case strings.Contains(message, "no such "):
			return "unknown_name"
		}
	}
	return ""
}
