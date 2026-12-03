// SPDX-License-Identifier: AGPL-3.0-only
package database

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/MagicalWig34653/db-manager/internal/core"
	"github.com/MagicalWig34653/db-manager/internal/dbplan"
	"golang.org/x/text/encoding/charmap"
)

func invalidImport() error {
	return public("invalid_import", "Importdatei, Optionen oder Grenzen sind ungültig.")
}

// normalizeImportOptions validates the request limits and fills in defaults.
func normalizeImportOptions(r *core.ImportRequest) error {
	if r.MaxBytes < 0 || r.MaxBytes > core.MaxImportBytes || r.MaxRows < 0 || r.MaxRows > core.MaxImportRows || r.TimeoutMS < 0 || r.TimeoutMS > 300000 {
		return invalidImport()
	}
	if r.MaxBytes == 0 {
		r.MaxBytes = core.MaxImportBytes
	}
	if r.MaxRows == 0 {
		r.MaxRows = core.MaxImportRows
	}
	if r.TimeoutMS == 0 {
		r.TimeoutMS = 60000
	}
	if r.Format != "sql" && r.Format != "csv" {
		return invalidImport()
	}
	if r.Mode == "" {
		r.Mode = "stop"
	}
	if r.Mode != "stop" && !(r.Format == "csv" && r.Mode == "skip") && !(r.Format == "sql" && r.Mode == "continue") {
		return invalidImport()
	}
	switch r.Compression {
	case "", "none", "gzip":
	default:
		return invalidImport()
	}
	switch r.CSV.Charset {
	case "", "utf-8", "iso-8859-1", "windows-1252":
	default:
		return invalidImport()
	}
	return nil
}

// importText is the decoded text of one import file, read as a stream. The file
// is never held in memory as a whole: decompression, charset decoding, the size
// limits and the content hash all run while the consumer reads.
type importText struct {
	br      *bufio.Reader
	hash    hash.Hash
	closers []io.Closer
}

func (t *importText) Close() {
	for i := len(t.closers) - 1; i >= 0; i-- {
		_ = t.closers[i].Close()
	}
}

// sum is the SHA-256 of the decoded text; it is complete once the stream has been read to EOF.
func (t *importText) sum() string { return hex.EncodeToString(t.hash.Sum(nil)) }

// openImportText opens a source and layers gzip, charset decoding and the byte
// limits over it. Invalid UTF-8 and NUL bytes are rejected by the consumers.
func openImportText(ctx context.Context, r core.ImportRequest, src core.ImportSource) (*importText, error) {
	raw, err := src.Open()
	if err != nil {
		return nil, invalidImport()
	}
	t := &importText{hash: sha256.New(), closers: []io.Closer{raw}}
	var stream io.Reader = &importStreamReader{ctx: ctx, r: &limitedImportReader{r: raw, max: core.MaxImportBytes, err: invalidImport()}}
	if r.Compression == "gzip" {
		z, err := gzip.NewReader(stream)
		if err != nil {
			t.Close()
			return nil, importStreamError(ctx, err)
		}
		t.closers = append(t.closers, z)
		stream = &limitedImportReader{r: z, max: int64(r.MaxBytes), err: public("import_too_large", "Entpackte Datei überschreitet die Bytegrenze.")}
	}
	charset := r.CSV.Charset
	if r.Format == "sql" {
		charset = "utf-8"
	}
	switch charset {
	case "iso-8859-1":
		stream = charmap.ISO8859_1.NewDecoder().Reader(stream)
	case "windows-1252":
		stream = charmap.Windows1252.NewDecoder().Reader(stream)
	}
	stream = &limitedImportReader{r: stream, max: int64(r.MaxBytes), err: public("import_too_large", "Dekodierte Datei überschreitet die Bytegrenze.")}
	stream = &importStreamReader{ctx: ctx, r: stream}
	stream = io.TeeReader(&bomReader{r: stream}, t.hash)
	t.br = bufio.NewReaderSize(stream, 64<<10)
	return t, nil
}

// probeImport validates the whole file once before any connection is made: it
// must be non-empty, within the byte limits after decompression and decoding, and
// free of invalid UTF-8 and NUL bytes. It reads in small chunks and keeps nothing.
func probeImport(ctx context.Context, r core.ImportRequest, src core.ImportSource) error {
	t, err := openImportText(ctx, r, src)
	if err != nil {
		return err
	}
	defer t.Close()
	buf := make([]byte, 64<<10)
	carry, total := 0, 0
	for {
		n, err := t.br.Read(buf[carry:])
		if err != nil && err != io.EOF {
			// A limit or stream error outranks an incomplete rune at the cut.
			return err
		}
		total += n
		chunk := buf[:carry+n]
		end := len(chunk)
		if err == nil {
			// Hold back an incomplete trailing rune for the next chunk.
			for back := 1; back <= utf8.UTFMax-1 && back <= len(chunk); back++ {
				if utf8.RuneStart(chunk[len(chunk)-back]) {
					if !utf8.FullRune(chunk[len(chunk)-back:]) {
						end = len(chunk) - back
					}
					break
				}
			}
		}
		if !utf8.Valid(chunk[:end]) || bytes.IndexByte(chunk[:end], 0) >= 0 {
			return invalidImport()
		}
		carry = copy(buf, chunk[end:])
		if err == io.EOF {
			if total == 0 {
				return invalidImport()
			}
			return nil
		}
	}
}

// readImportText reads a whole SQL file. SQL files are split and validated as a
// whole before the first statement runs, so this path stays bounded by the byte
// limit instead of streaming.
func readImportText(ctx context.Context, r core.ImportRequest, src core.ImportSource) (string, error) {
	t, err := openImportText(ctx, r, src)
	if err != nil {
		return "", err
	}
	defer t.Close()
	data, err := io.ReadAll(t.br)
	if err != nil {
		return "", err
	}
	if len(data) == 0 || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", invalidImport()
	}
	// data is never modified after this point; share it instead of copying up to 64 MiB again.
	return unsafe.String(unsafe.SliceData(data), len(data)), nil
}

func emptyImportResult() core.ImportResult {
	return core.ImportResult{Outcome: "rejected", Statements: []core.SQLStatementResult{}, Errors: []core.ImportIssue{}, Warnings: []string{}}
}
func addImportIssue(list *[]core.ImportIssue, truncated *bool, row, col int, code string) {
	if len(*list) < 100 {
		*list = append(*list, core.ImportIssue{Row: row, Column: col, Code: code})
	} else {
		*truncated = true
	}
}
func importColumns(d core.TableDescription, r core.ImportRequest) ([]core.TableColumn, string, error) {
	if d.Kind != "table" || d.Transactional != "yes" || len(r.CSV.Columns) == 0 || len(r.CSV.Columns) > 1024 {
		return nil, "", public("import_not_supported", "Nur vorhandene transaktionale Basistabellen und explizite Spaltenzuordnung sind freigegeben.")
	}
	cols := []core.TableColumn{}
	names := []string{}
	markers := []string{}
	seen := map[string]bool{}
	for _, name := range r.CSV.Columns {
		found := false
		for _, col := range d.Columns {
			if col.Name == name && (col.Generated == "none" || col.Generated == "identity") && !seen[name] {
				cols = append(cols, col)
				names = append(names, quoteIdentifier(r.Connection.Driver, col.Name))
				seen[name] = true
				found = true
				break
			}
		}
		if !found {
			return nil, "", invalidImport()
		}
		m := "?"
		if r.Connection.Driver == "postgres" {
			m = "$" + strconv.Itoa(len(markers)+1)
		}
		markers = append(markers, m)
	}
	prefix := "INSERT INTO "
	if r.Connection.Driver == "sqlite" {
		prefix = "INSERT OR ABORT INTO "
	}
	return cols, prefix + qualifiedTable(r.Connection.Driver, d.Table) + " (" + strings.Join(names, ",") + ") VALUES (" + strings.Join(markers, ",") + ")", nil
}

// scanImportCSV reads the file as a stream, one record at a time, and returns the
// plan together with the SHA-256 of the decoded text.
func scanImportCSV(ctx context.Context, src core.ImportSource, r core.ImportRequest, cols []core.TableColumn, visit func(int, []core.Cell, bool) error) (core.ImportPlan, string, error) {
	p := core.ImportPlan{Preview: [][]core.Cell{}, Errors: []core.ImportIssue{}}
	text, err := openImportText(ctx, r, src)
	if err != nil {
		return p, "", err
	}
	defer text.Close()
	reader, err := newCSVImportReader(text.br, r.CSV)
	if err != nil {
		return p, "", err
	}
	if r.CSV.Header {
		header, err := reader.read(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return p, "", invalidImport()
			}
			return p, "", err
		}
		if len(header) != len(cols) {
			return p, "", invalidImport()
		}
	}
	previewBytes := 0
	for {
		if ctx.Err() != nil {
			return p, "", ctx.Err()
		}
		record, err := reader.read(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			return p, "", err
		}
		p.Rows++
		if p.Rows > r.MaxRows {
			return p, "", public("import_too_large", "CSV überschreitet die Zeilengrenze.")
		}
		cells := []core.Cell{}
		valid := true
		if len(record) != len(cols) {
			addImportIssue(&p.Errors, &p.ErrorsTruncated, p.Rows, 0, "column_count")
			valid = false
		} else {
			for i, v := range record {
				cell, err := csvImportCell(v, cols[i], r.CSV, r.Connection.Driver)
				if err != nil {
					addImportIssue(&p.Errors, &p.ErrorsTruncated, p.Rows, i+1, err.Error())
					valid = false
				}
				cells = append(cells, cell)
			}
		}
		if valid {
			p.ValidRows++
			if len(p.Preview) < 20 {
				encoded, _ := json.Marshal(cells)
				if previewBytes+len(encoded) <= 256<<10 {
					p.Preview = append(p.Preview, cells)
					previewBytes += len(encoded)
				}
			}
		}
		if visit != nil {
			if err := visit(p.Rows, cells, valid); err != nil {
				return p, "", err
			}
		}
	}
	if p.Rows == 0 {
		return p, "", invalidImport()
	}
	return p, text.sum(), nil
}

// makeImportPlan also returns the SHA-256 of the decoded file that the plan binds.
func makeImportPlan(ctx context.Context, q metadataQuerier, r core.ImportRequest, src core.ImportSource) (core.ImportPlan, []core.TableColumn, string, error) {
	if !validTableRef(r.Table) {
		return core.ImportPlan{}, nil, "", invalidImport()
	}
	d, err := describe(ctx, q, r.Connection, r.Table)
	if err != nil {
		return core.ImportPlan{}, nil, "", safe(ctx, err)
	}
	if err = checkImportPostgres(ctx, q, r.Connection, d); err != nil {
		return core.ImportPlan{}, nil, "", err
	}
	cols, statement, err := importColumns(d, r)
	if err != nil {
		return core.ImportPlan{}, nil, "", err
	}
	p, fileHash, err := scanImportCSV(ctx, src, r, cols, nil)
	if err != nil {
		return p, nil, "", err
	}
	// Bind file contents, all options, the destination and observed schema. Passwords
	// are excluded; the authenticated database identity remains part of the digest.
	bound := r
	bound.Confirm = nil
	bound.ExpectedPlanSHA256 = ""
	bound.Connection.Password = ""
	encoded, _ := json.Marshal(struct {
		Request     core.ImportRequest
		Description core.TableDescription
		File        string
	}{bound, d, fileHash})
	p.Plan, err = dbplan.NewPlan(r.Connection.Driver, []string{statement, "-- import-bindings-sha256: " + importHash(encoded)}, []string{"Nur direkte Zeilen; Trigger, Sequenzen und externe Effekte sind nicht allgemein rücknehmbar. Typprüfung ist konservativ; Constraints werden erst beim Schreiben geprüft."}, []string{d.Table.Schema + "." + d.Table.Name})
	return p, cols, fileHash, err
}
func importHash(data []byte) string { s := sha256.Sum256(data); return hex.EncodeToString(s[:]) }
func (e *Engine) PlanImport(ctx context.Context, r core.ImportRequest, src core.ImportSource) (core.ImportPlan, error) {
	if r.Format != "csv" || r.Confirm != nil || r.ExpectedPlanSHA256 != "" {
		return core.ImportPlan{}, invalidImport()
	}
	if r.TimeoutMS < 0 || r.TimeoutMS > 300000 {
		return core.ImportPlan{}, invalidImport()
	}
	if r.TimeoutMS == 0 {
		r.TimeoutMS = 60000
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.TimeoutMS)*time.Millisecond)
	defer cancel()
	if err := normalizeImportOptions(&r); err != nil {
		return core.ImportPlan{}, err
	}
	if err := probeImport(ctx, r, src); err != nil {
		return core.ImportPlan{}, err
	}
	db, closeDB, err := e.open(ctx, r.Connection)
	if err != nil {
		return core.ImportPlan{}, err
	}
	defer closeDB()
	p, _, _, err := makeImportPlan(ctx, db, r, src)
	if err != nil {
		return p, err
	}
	if core.IsPlanPreflight(ctx) {
		// Execute pre-check: refuse a consumed plan synchronously, without releasing it.
		used, lerr := e.plans.Consumed(ctx, "import:"+p.SHA256)
		if lerr != nil {
			return core.ImportPlan{}, ledgerUnavailable(ctx, "plan_mismatch")
		}
		if used {
			return core.ImportPlan{}, public("plan_mismatch", "Importplan ist verbraucht (ein Ausführungsversuch hat begonnen). Neue Vorschau erforderlich.")
		}
		return p, nil
	}
	if lerr := e.plans.Arm(ctx, "import:"+p.SHA256); lerr != nil {
		return core.ImportPlan{}, ledgerUnavailable(ctx, "plan_mismatch")
	}
	return p, nil
}
func (e *Engine) ExecuteImport(ctx context.Context, r core.ImportRequest, src core.ImportSource, progress func(core.ImportProgress)) (core.ImportResult, error) {
	out := emptyImportResult()
	if r.Confirm == nil || r.Confirm.Action != "import_"+r.Format {
		return out, public("confirmation_mismatch", "Ausdrückliche Schreibzustimmung ist erforderlich.")
	}
	if r.TimeoutMS < 0 || r.TimeoutMS > 300000 {
		return out, invalidImport()
	}
	if r.TimeoutMS == 0 {
		r.TimeoutMS = 60000
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.TimeoutMS)*time.Millisecond)
	defer cancel()
	if err := normalizeImportOptions(&r); err != nil {
		return out, err
	}
	if r.Format == "sql" {
		text, err := readImportText(ctx, r, src)
		if err != nil {
			return out, err
		}
		return e.importSQL(ctx, r, text, progress)
	}
	if err := probeImport(ctx, r, src); err != nil {
		return out, err
	}
	db, closeDB, err := e.open(ctx, r.Connection)
	if err != nil {
		return out, err
	}
	defer closeDB()
	conn, err := db.Conn(ctx)
	if err != nil {
		return out, safe(ctx, err)
	}
	defer conn.Close()
	session := &mutationSession{conn: conn, driver: r.Connection.Driver}
	if err = session.begin(ctx); err != nil {
		return out, safe(ctx, err)
	}
	defer session.rollback()
	// Acquire the relation/metadata lock before recomputing the confirmed plan.
	d, err := describe(ctx, session, r.Connection, r.Table)
	if err != nil {
		return out, safe(ctx, err)
	}
	if _, _, err = importColumns(d, r); err != nil {
		return out, err
	}
	if err = checkImportPostgres(ctx, session, r.Connection, d); err != nil {
		return out, err
	}
	lockRows, err := session.QueryContext(ctx, "SELECT 1 FROM "+qualifiedTable(r.Connection.Driver, d.Table)+" WHERE 1=0")
	if err != nil {
		return out, safe(ctx, err)
	}
	lockRows.Close()

	if r.Connection.Driver == "mysql" {
		if _, err = session.exec(ctx, "SET SESSION sql_mode=CONCAT(@@sql_mode,',STRICT_ALL_TABLES')"); err != nil {
			return out, safe(ctx, err)
		}
	}
	p, cols, fileHash, err := makeImportPlan(ctx, session, r, src)
	if err != nil {
		return out, err
	}
	if err = dbplan.Check(p.Plan, r.ExpectedPlanSHA256, *r.Confirm, "import_csv", p.Affected[0], false); err != nil {
		if errors.Is(err, dbplan.ErrPlanMismatch) || errors.Is(err, dbplan.ErrInvalidDigest) {
			return out, public("plan_mismatch", "Importplan hat sich geändert.")
		}
		return out, public("confirmation_mismatch", "Bestätigung passt nicht zum Importplan.")
	}
	out.Warnings = p.Warnings
	if progress != nil {
		progress(core.ImportProgress{Total: p.Rows})
	}
	if r.Mode == "stop" && p.ValidRows != p.Rows {
		out.Errors = p.Errors
		out.ErrorsTruncated = p.ErrorsTruncated
		out.Reason = "validation_failed"
		return out, nil
	}
	// Single use: consumed before the first write, also when the outcome stays unknown.
	firstUse, lerr := e.plans.Consume(ctx, "import:"+p.SHA256)
	if lerr != nil {
		return out, ledgerUnavailable(ctx, "plan_mismatch")
	}
	if !firstUse {
		return out, public("plan_mismatch", "Importplan ist verbraucht (ein Ausführungsversuch hat begonnen; auch ein fehlgeschlagener verbraucht ihn). Neue Vorschau erforderlich.")
	}
	// Recheck metadata while holding the write lock. PostgreSQL holds its relation
	// lock from the first INSERT; savepoints preserve the transaction after conflicts.
	_, writeHash, err := scanImportCSV(ctx, src, r, cols, func(row int, cells []core.Cell, valid bool) error {
		out.Processed = row
		defer func() {
			if progress != nil {
				progress(core.ImportProgress{Processed: row, Total: p.Rows})
			}
		}()
		if !valid {
			out.Skipped++
			return nil
		}
		args := make([]any, len(cells))
		for i, cell := range cells {
			v, err := mutationValue(cell)
			if err != nil {
				return err
			}
			args[i] = v
		}
		if _, err := session.exec(ctx, "SAVEPOINT dbm_import_row"); err != nil {
			return err
		}
		applied, err := session.exec(ctx, p.Statements[0], args...)
		if err == nil {
			n, countErr := applied.RowsAffected()
			if countErr != nil {
				return countErr
			}
			if n != 1 {
				err = public("insert_not_applied", "Datenbank hat nicht genau eine direkte Zeile eingefügt.")
			}
		}
		if err == nil && r.Connection.Driver == "mysql" {
			var count int
			warningRows, warnErr := session.QueryContext(ctx, "SHOW WARNINGS LIMIT 1")
			if warnErr != nil {
				return warnErr
			}
			if warningRows.Next() {
				count++
			}
			warnErr = warningRows.Err()
			warningRows.Close()
			if warnErr != nil {
				return warnErr
			}
			if count > 0 {
				err = public("lossy_conversion", "Serverwarnung verhindert einen möglicherweise verlustbehafteten Import.")
			}
		}
		if err != nil {
			if _, rb := session.exec(ctx, "ROLLBACK TO SAVEPOINT dbm_import_row"); rb != nil {
				return rb
			}
			if _, release := session.exec(ctx, "RELEASE SAVEPOINT dbm_import_row"); release != nil {
				return release
			}
			addImportIssue(&out.Errors, &out.ErrorsTruncated, row, 0, sqlBatchErrorCode(ctx, insertError(ctx, err)))
			if r.Mode == "stop" {
				return err
			}
			out.Skipped++
			return nil
		}
		if _, err = session.exec(ctx, "RELEASE SAVEPOINT dbm_import_row"); err != nil {
			return err
		}
		out.Inserted++
		return nil
	})
	if err == nil && writeHash != fileHash {
		// The source changed between the confirmed plan and the write pass: nothing
		// of this run may be committed.
		if rollbackImport(session) != nil {
			out.Outcome = "outcome_unknown"
			out.Reason = "plan_mismatch"
			return out, nil
		}
		return emptyImportResult(), public("plan_mismatch", "Importdatei hat sich seit dem Plan geändert.")
	}
	for _, issue := range p.Errors {
		addImportIssue(&out.Errors, &out.ErrorsTruncated, issue.Row, issue.Column, issue.Code)
	}
	out.ErrorsTruncated = out.ErrorsTruncated || p.ErrorsTruncated
	if err != nil {
		// SQLite uses a manual BEGIN; verify rollback instead of assuming cancellation
		// proves that every already attempted write has been undone.
		rb := rollbackImport(session)
		out.Reason = sqlBatchErrorCode(ctx, err)
		if rb != nil {
			out.Outcome = "outcome_unknown"
		} else {
			out.Inserted = 0
		}
		return out, nil
	}
	if err = session.commit(ctx); err != nil {
		out.Outcome = "outcome_unknown"
		out.Reason = "commit_unknown"
		return out, nil
	}
	out.Outcome = "completed"
	return out, nil
}
func rollbackImport(s *mutationSession) error {
	if s.tx != nil {
		// ErrTxDone can race the automatic rollback after cancellation. Without
		// its driver acknowledgement we keep the outcome conservative.
		// After cancellation database/sql has already rolled the transaction back and
		// reports ErrTxDone (pgx: "context already done", the connection is closed server-side); no COMMIT was sent, so nothing can be persistent.
		if err := s.tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "context already done") {
			return err
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := s.conn.ExecContext(ctx, "ROLLBACK")
	return err
}

// importStreamReader makes every read responsive to cancellation and maps failures
// of the underlying stages (corrupt gzip, unreadable file) to the public import
// error. Public errors, such as the size limits, pass through.
type importStreamReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *importStreamReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	if err != nil && err != io.EOF {
		err = importStreamError(r.ctx, err)
	}
	return n, err
}

func importStreamError(ctx context.Context, err error) error {
	var public *core.Error
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &public):
		return err
	}
	return invalidImport()
}

// limitedImportReader fails with err as soon as the stream holds more than max
// bytes; unlike io.LimitReader it distinguishes "exactly max" from "too long".
type limitedImportReader struct {
	r   io.Reader
	max int64
	n   int64
	err error
}

func (l *limitedImportReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if l.n >= l.max {
		var one [1]byte
		n, err := l.r.Read(one[:])
		if n > 0 {
			return 0, l.err
		}
		return 0, err
	}
	if remaining := l.max - l.n; int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := l.r.Read(p)
	l.n += int64(n)
	return n, err
}

// bomReader drops a leading UTF-8 byte order mark.
type bomReader struct {
	r       io.Reader
	started bool
	head    []byte
}

func (b *bomReader) Read(p []byte) (int, error) {
	if !b.started {
		b.started = true
		var buf [3]byte
		n, err := io.ReadFull(b.r, buf[:])
		if n == 3 && buf == [3]byte{0xEF, 0xBB, 0xBF} {
			n = 0
		}
		b.head = append(b.head, buf[:n]...)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return 0, err
		}
	}
	if len(b.head) > 0 {
		n := copy(p, b.head)
		b.head = b.head[n:]
		return n, nil
	}
	return b.r.Read(p)
}

func checkImportPostgres(ctx context.Context, q metadataQuerier, c core.Connection, d core.TableDescription) error {
	if c.Driver != "postgres" {
		return nil
	}
	var unsuitable bool
	err := q.QueryRowContext(ctx, `SELECT c.relkind<>'r' OR c.relispartition OR c.relhassubclass OR c.relhasrules OR EXISTS(SELECT 1 FROM pg_catalog.pg_inherits i WHERE i.inhrelid=c.oid) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=$1 AND c.relname=$2`, d.Table.Schema, d.Table.Name).Scan(&unsuitable)
	if err != nil {
		return safe(ctx, err)
	}
	if unsuitable {
		return public("import_not_supported", "Regeln, Partitionierung und Vererbung sind nicht freigegeben.")
	}
	return nil
}
