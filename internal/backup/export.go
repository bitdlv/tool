package backup

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bitdlv/tool/internal/fileutil"
	"github.com/bitdlv/tool/internal/mysqlutil"
)

type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// ExportTable writes a portable, streaming JSONL backup using permissions 0600.
// Callers that require a point-in-time snapshot must hold an appropriate table
// lock or transaction for the lifetime of this call.
func ExportTable(ctx context.Context, q Queryer, database, table, path string) (summary Summary, err error) {
	qualified, err := mysqlutil.QuoteTable(database, table)
	if err != nil {
		return summary, err
	}

	var engine string
	if err := q.QueryRowContext(ctx, "SELECT engine FROM information_schema.tables WHERE table_schema=? AND table_name=? AND table_type='BASE TABLE'", database, table).Scan(&engine); err != nil {
		return summary, fmt.Errorf("read storage engine for %s: %w", qualified, err)
	}
	var returnedTable, createSQL string
	if err := q.QueryRowContext(ctx, "SHOW CREATE TABLE "+qualified).Scan(&returnedTable, &createSQL); err != nil {
		return summary, fmt.Errorf("read CREATE TABLE for %s: %w", qualified, err)
	}
	if _, err := rewriteCreateTable(createSQL, database, table); err != nil {
		return summary, fmt.Errorf("validate CREATE TABLE for %s: %w", qualified, err)
	}

	columns, err := writableColumns(ctx, q, database, table)
	if err != nil {
		return summary, err
	}
	var expectedRows int64
	if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+qualified).Scan(&expectedRows); err != nil {
		return summary, fmt.Errorf("count rows in %s: %w", qualified, err)
	}
	quotedColumns := make([]string, len(columns))
	for index, column := range columns {
		quotedColumns[index], err = mysqlutil.QuoteIdentifier(column)
		if err != nil {
			return summary, err
		}
	}
	rows, err := q.QueryContext(ctx, "SELECT "+strings.Join(quotedColumns, ",")+" FROM "+qualified)
	if err != nil {
		return summary, fmt.Errorf("read rows from %s: %w", qualified, err)
	}
	defer rows.Close()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return summary, fmt.Errorf("create backup directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tool-backup-*")
	if err != nil {
		return summary, fmt.Errorf("create temporary backup: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
		}
		_ = os.Remove(tmpPath)
	}()
	if err = tmp.Chmod(0o600); err != nil {
		return summary, fmt.Errorf("secure backup permissions: %w", err)
	}

	writer := bufio.NewWriterSize(tmp, 64*1024)
	digest := sha256.New()
	header := Header{
		Type: "header", Format: Format, Version: Version, CreatedAt: time.Now().UTC(),
		Database: database, Table: table, Engine: engine, CreateSQL: createSQL, Columns: columns, ExpectedRows: expectedRows,
	}
	if err = writeChecksummedRecord(writer, digest, header); err != nil {
		return summary, fmt.Errorf("write backup header: %w", err)
	}

	values := make([]sql.RawBytes, len(columns))
	destinations := make([]any, len(columns))
	for index := range values {
		destinations[index] = &values[index]
	}
	var written int64
	for rows.Next() {
		if err = rows.Scan(destinations...); err != nil {
			return summary, fmt.Errorf("scan row from %s: %w", qualified, err)
		}
		record := Row{Type: "row", Values: make([]Cell, len(values))}
		for index, value := range values {
			if value == nil {
				record.Values[index].Null = true
				continue
			}
			record.Values[index].Data = base64.StdEncoding.EncodeToString(value)
		}
		if err = writeChecksummedRecord(writer, digest, record); err != nil {
			return summary, fmt.Errorf("write backup row: %w", err)
		}
		written++
	}
	if err = rows.Err(); err != nil {
		return summary, fmt.Errorf("iterate rows from %s: %w", qualified, err)
	}
	if written != expectedRows {
		return summary, fmt.Errorf("table changed during backup: expected %d rows, wrote %d", expectedRows, written)
	}
	footer := Footer{Type: "footer", Rows: written, Algorithm: "sha256", Checksum: hex.EncodeToString(digest.Sum(nil))}
	if err = json.NewEncoder(writer).Encode(footer); err != nil {
		return summary, fmt.Errorf("write backup footer: %w", err)
	}
	if err = writer.Flush(); err != nil {
		return summary, fmt.Errorf("flush backup: %w", err)
	}
	if err = tmp.Sync(); err != nil {
		return summary, fmt.Errorf("sync backup: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return summary, fmt.Errorf("close backup: %w", err)
	}
	if err = fileutil.Replace(tmpPath, path); err != nil {
		return summary, fmt.Errorf("publish backup: %w", err)
	}
	return Summary{Path: path, Database: database, Table: table, Rows: written}, nil
}

func writableColumns(ctx context.Context, q Queryer, database, table string) ([]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT column_name FROM information_schema.columns WHERE table_schema=? AND table_name=? AND generation_expression='' ORDER BY ordinal_position", database, table)
	if err != nil {
		return nil, fmt.Errorf("read writable columns for %s.%s: %w", database, table, err)
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			return nil, fmt.Errorf("scan writable column: %w", err)
		}
		if err := mysqlutil.ValidateIdentifier(column); err != nil {
			return nil, fmt.Errorf("invalid column reported by MySQL: %w", err)
		}
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate writable columns: %w", err)
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("table %s.%s has no writable columns", database, table)
	}
	return columns, nil
}

func writeChecksummedRecord(writer *bufio.Writer, digest hash.Hash, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	if _, err := writer.Write(encoded); err != nil {
		return err
	}
	_, err = digest.Write(encoded)
	return err
}
