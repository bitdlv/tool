package backup

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strings"
	"unicode"

	"github.com/bitdlv/tool/internal/mysqlutil"
)

var (
	createTablePrefix     = regexp.MustCompile(`(?is)^CREATE[[:space:]]+TABLE[[:space:]]+(?:IF[[:space:]]+NOT[[:space:]]+EXISTS[[:space:]]+)?(?:(?:` + "`(?:``|[^`])+`" + `|[^[:space:].(]+)[[:space:]]*\.[[:space:]]*)?(?:` + "`(?:``|[^`])+`" + `|[^[:space:].(]+)`)
	engineInnoDB          = regexp.MustCompile(`(?i)\bENGINE[[:space:]]*=[[:space:]]*InnoDB\b`)
	dangerousCreateClause = regexp.MustCompile(`(?i)(?:\bAS[[:space:]]+SELECT\b|\bDATA[[:space:]]+DIRECTORY\b|\bINDEX[[:space:]]+DIRECTORY\b|\bUNION[[:space:]]*=|\bINSERT_METHOD[[:space:]]*=|\bPROCEDURE\b|\bTABLESPACE\b|\bCONNECTION[[:space:]]*=)`)
)

type Prepared struct {
	Header    Header
	path      string
	rowSizes  []int64
	maxPacket int64
}

// TargetLock is a connection-scoped MySQL advisory lock for one restore
// target. Its dedicated connection must remain open until Release returns.
type TargetLock struct {
	conn     *sql.Conn
	database string
	table    string
	name     string
	released bool
}

// AcquireTargetLock serializes all tool restore/migrate operations for a target
// across the existence check, backup, DDL, and inserts. Unlike LOCK TABLES,
// MySQL GET_LOCK remains held by this dedicated connection across DDL.
func AcquireTargetLock(ctx context.Context, conn *sql.Conn, database, table string) (*TargetLock, error) {
	if conn == nil {
		return nil, fmt.Errorf("a dedicated database connection is required")
	}
	if _, err := mysqlutil.QuoteTable(database, table); err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(strings.ToLower(database) + "\x00" + strings.ToLower(table)))
	// MySQL lock names are limited to 64 characters. The 204-bit digest suffix
	// keeps the human-readable namespace while making collisions negligible.
	name := "tool:restore:" + hex.EncodeToString(digest[:])[:51]
	var acquired sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, ?)", name, 30).Scan(&acquired); err != nil {
		return nil, fmt.Errorf("acquire restore lock for %s.%s: %w", database, table, err)
	}
	if !acquired.Valid || acquired.Int64 != 1 {
		return nil, fmt.Errorf("timed out acquiring restore lock for %s.%s", database, table)
	}
	return &TargetLock{conn: conn, database: database, table: table, name: name}, nil
}

// Release relinquishes the advisory lock. DDL and inserts are nontransactional,
// so releasing the lock does not imply that a failed restore was rolled back.
func (lock *TargetLock) Release() error {
	if lock == nil || lock.released {
		return nil
	}
	lock.released = true
	if _, err := lock.conn.ExecContext(context.Background(), "DO RELEASE_LOCK(?)", lock.name); err != nil {
		return fmt.Errorf("release restore lock for %s.%s: %w", lock.database, lock.table, err)
	}
	return nil
}

func (p *Prepared) Close() error {
	if p == nil || p.path == "" {
		return nil
	}
	err := os.Remove(p.path)
	p.path = ""
	return err
}

// ReadHeader validates the complete backup, including every row and its footer,
// before returning metadata.
func ReadHeader(path string) (Header, error) {
	prepared, err := Preflight(path, math.MaxInt64)
	if err != nil {
		return Header{}, err
	}
	defer prepared.Close()
	return prepared.Header, nil
}

// Preflight takes an immutable private snapshot and validates the complete
// backup before callers perform any DDL.
func Preflight(path string, maxPacket int64) (_ *Prepared, err error) {
	if maxPacket <= 0 {
		return nil, fmt.Errorf("max_allowed_packet must be positive")
	}
	source, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open backup: %w", err)
	}
	defer source.Close()
	temp, err := os.CreateTemp("", ".tool-restore-preflight-*")
	if err != nil {
		return nil, fmt.Errorf("create private backup snapshot: %w", err)
	}
	snapshot := temp.Name()
	defer func() {
		_ = temp.Close()
		if err != nil {
			_ = os.Remove(snapshot)
		}
	}()
	if err = temp.Chmod(0o600); err != nil {
		return nil, fmt.Errorf("secure private backup snapshot: %w", err)
	}
	if _, err = io.Copy(temp, source); err != nil {
		return nil, fmt.Errorf("snapshot backup: %w", err)
	}
	if err = temp.Sync(); err != nil {
		return nil, fmt.Errorf("sync private backup snapshot: %w", err)
	}
	if err = temp.Close(); err != nil {
		return nil, fmt.Errorf("close private backup snapshot: %w", err)
	}

	prepared := &Prepared{path: snapshot, maxPacket: maxPacket}
	if err = validateSnapshot(prepared); err != nil {
		return nil, err
	}
	return prepared, nil
}

func validateSnapshot(prepared *Prepared) error {
	file, err := os.Open(prepared.path)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(bufio.NewReaderSize(file, 64*1024))

	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return fmt.Errorf("decode backup header: %w", err)
	}
	if err := strictDecode(raw, &prepared.Header); err != nil {
		return fmt.Errorf("decode backup header: %w", err)
	}
	if err := validateHeader(prepared.Header); err != nil {
		return err
	}
	if len(prepared.Header.Columns) > 65535 {
		return fmt.Errorf("backup has more than 65,535 writable columns")
	}
	digest := sha256.New()
	if err := writeDigestRecord(digest, prepared.Header); err != nil {
		return err
	}

	var rows int64
	for {
		raw = nil
		if err := decoder.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				return fmt.Errorf("backup is truncated: missing integrity footer")
			}
			return fmt.Errorf("decode backup record %d: %w", rows+1, err)
		}
		var kind struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &kind); err != nil {
			return fmt.Errorf("decode backup record %d: %w", rows+1, err)
		}
		if kind.Type == "footer" {
			var footer Footer
			if err := strictDecode(raw, &footer); err != nil {
				return fmt.Errorf("decode backup footer: %w", err)
			}
			if footer.Algorithm != "sha256" || footer.Rows != rows || footer.Rows != prepared.Header.ExpectedRows {
				return fmt.Errorf("backup footer row count or algorithm is invalid")
			}
			actual := hex.EncodeToString(digest.Sum(nil))
			if !strings.EqualFold(footer.Checksum, actual) {
				return fmt.Errorf("backup integrity checksum mismatch")
			}
			var trailing json.RawMessage
			if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
				if err == nil {
					return fmt.Errorf("backup has records after its integrity footer")
				}
				return fmt.Errorf("decode data after backup footer: %w", err)
			}
			return nil
		}
		if kind.Type != "row" {
			return fmt.Errorf("invalid backup record type %q at row %d", kind.Type, rows)
		}
		var row Row
		if err := strictDecode(raw, &row); err != nil {
			return fmt.Errorf("decode backup row %d: %w", rows, err)
		}
		size, err := validateRow(row, len(prepared.Header.Columns), rows)
		if err != nil {
			return err
		}
		if size+4096 >= prepared.maxPacket {
			return fmt.Errorf("encoded backup row %d exceeds max_allowed_packet", rows)
		}
		prepared.rowSizes = append(prepared.rowSizes, size)
		if err := writeDigestRecord(digest, row); err != nil {
			return err
		}
		rows++
		if rows > prepared.Header.ExpectedRows {
			return fmt.Errorf("backup row count exceeds expected count %d", prepared.Header.ExpectedRows)
		}
	}
}

func strictDecode(raw []byte, destination any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	if decoder.More() {
		return fmt.Errorf("multiple JSON values in one record")
	}
	return nil
}

func writeDigestRecord(digest io.Writer, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	_, err = digest.Write(encoded)
	return err
}

func validateRow(row Row, columns int, rowIndex int64) (int64, error) {
	if row.Type != "row" || len(row.Values) != columns {
		return 0, fmt.Errorf("invalid backup row at index %d", rowIndex)
	}
	var encodedSize int64 = int64(columns*4 + 2)
	for index, cell := range row.Values {
		if cell.Null {
			if cell.Data != "" {
				return 0, fmt.Errorf("row %d column %d is NULL but also contains data", rowIndex, index)
			}
			encodedSize += 4
			continue
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(cell.Data)
		if err != nil {
			return 0, fmt.Errorf("decode row %d column %d: %w", rowIndex, index, err)
		}
		// Base64 size is a conservative estimate for binary-protocol parameter
		// encoding and lets packet limits be checked before DDL.
		encodedSize += int64(len(cell.Data) + len(decoded)/8 + 16)
	}
	return encodedSize, nil
}

func validateHeader(header Header) error {
	if header.Type != "header" || header.Format != Format || header.Version != Version {
		return fmt.Errorf("unsupported backup format %q version %d", header.Format, header.Version)
	}
	if err := mysqlutil.ValidateIdentifier(header.Database); err != nil {
		return err
	}
	if err := mysqlutil.ValidateIdentifier(header.Table); err != nil {
		return err
	}
	if !strings.EqualFold(header.Engine, "InnoDB") {
		return fmt.Errorf("restore only supports InnoDB backups, got engine %q", header.Engine)
	}
	if len(header.Columns) == 0 || strings.TrimSpace(header.CreateSQL) == "" || header.ExpectedRows < 0 {
		return fmt.Errorf("backup header has invalid columns, row count, or CREATE TABLE statement")
	}
	seen := make(map[string]struct{}, len(header.Columns))
	for _, column := range header.Columns {
		if err := mysqlutil.ValidateIdentifier(column); err != nil {
			return err
		}
		key := strings.ToLower(column)
		if _, exists := seen[key]; exists {
			return fmt.Errorf("backup contains duplicate writable column %q", column)
		}
		seen[key] = struct{}{}
	}
	_, err := rewriteCreateTable(header.CreateSQL, header.Database, header.Table)
	return err
}

func rewriteCreateTable(createSQL, database, table string) (string, error) {
	qualified, err := mysqlutil.QuoteTable(database, table)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(createSQL)
	match := createTablePrefix.FindStringIndex(trimmed)
	if match == nil || match[0] != 0 {
		return "", fmt.Errorf("unsupported CREATE TABLE statement")
	}
	masked, err := validateSingleCreateSQL(trimmed)
	if err != nil {
		return "", err
	}
	if dangerousCreateClause.MatchString(masked) {
		return "", fmt.Errorf("CREATE TABLE contains a dangerous or unsupported clause")
	}
	if !engineInnoDB.MatchString(masked) {
		return "", fmt.Errorf("CREATE TABLE must explicitly use ENGINE=InnoDB")
	}
	return "CREATE TABLE " + qualified + trimmed[match[1]:], nil
}

// validateSingleCreateSQL rejects statement delimiters and SQL comments outside
// quoted literals, while checking quote and parenthesis balance. It returns a
// version with quoted contents blanked for safe option matching.
func validateSingleCreateSQL(value string) (string, error) {
	var quote rune
	depth := 0
	seenParen := false
	runes := []rune(value)
	masked := append([]rune(nil), runes...)
	for index := 0; index < len(runes); index++ {
		r := runes[index]
		if r == 0 || (unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t') {
			return "", fmt.Errorf("CREATE TABLE contains a NUL or control character")
		}
		if quote != 0 {
			masked[index] = ' '
			if r == '\\' && quote != '`' && index+1 < len(runes) {
				index++
				masked[index] = ' '
				continue
			}
			if r == quote {
				if index+1 < len(runes) && runes[index+1] == quote {
					index++
					masked[index] = ' '
					continue
				}
				quote = 0
			}
			continue
		}
		switch r {
		case '\'', '"', '`':
			quote = r
			masked[index] = ' '
		case ';':
			return "", fmt.Errorf("CREATE TABLE contains a statement delimiter")
		case '#':
			return "", fmt.Errorf("CREATE TABLE contains an SQL comment")
		case '-':
			if index+1 < len(runes) && runes[index+1] == '-' {
				return "", fmt.Errorf("CREATE TABLE contains an SQL comment")
			}
		case '/':
			if index+1 < len(runes) && runes[index+1] == '*' {
				return "", fmt.Errorf("CREATE TABLE contains an SQL comment")
			}
		case '(':
			depth++
			seenParen = true
		case ')':
			depth--
			if depth < 0 {
				return "", fmt.Errorf("CREATE TABLE has unbalanced parentheses")
			}
		}
	}
	if quote != 0 || depth != 0 || !seenParen {
		return "", fmt.Errorf("CREATE TABLE has unbalanced quotes or parentheses")
	}
	return string(masked), nil
}

func MaxAllowedPacket(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (int64, error) {
	var value int64
	if err := q.QueryRowContext(ctx, "SELECT @@max_allowed_packet").Scan(&value); err != nil {
		return 0, fmt.Errorf("read max_allowed_packet: %w", err)
	}
	if value <= 4096 {
		return 0, fmt.Errorf("max_allowed_packet is too small: %d", value)
	}
	return value, nil
}

// RestorePrepared replaces or creates a target while the caller's advisory
// lock remains held on its dedicated connection.
func RestorePrepared(ctx context.Context, lock *TargetLock, prepared *Prepared, database, table string, batchSize int, targetExists bool) (summary Summary, err error) {
	if lock == nil || lock.conn == nil || lock.released {
		return summary, fmt.Errorf("an active target restore lock is required")
	}
	if prepared == nil || prepared.path == "" {
		return summary, fmt.Errorf("a valid preflight backup is required")
	}
	if batchSize <= 0 {
		return summary, fmt.Errorf("batch size must be positive")
	}
	if database == "" {
		database = prepared.Header.Database
	}
	if table == "" {
		table = prepared.Header.Table
	}
	if !strings.EqualFold(database, lock.database) || !strings.EqualFold(table, lock.table) {
		return summary, fmt.Errorf("restore target %s.%s does not match held lock %s.%s", database, table, lock.database, lock.table)
	}
	conn := lock.conn
	qualified, err := mysqlutil.QuoteTable(database, table)
	if err != nil {
		return summary, err
	}
	createSQL, err := rewriteCreateTable(prepared.Header.CreateSQL, database, table)
	if err != nil {
		return summary, err
	}
	quotedColumns := make([]string, len(prepared.Header.Columns))
	for index, column := range prepared.Header.Columns {
		quotedColumns[index], err = mysqlutil.QuoteIdentifier(column)
		if err != nil {
			return summary, err
		}
	}
	maxRowsByPlaceholders := 65535 / len(quotedColumns)
	if maxRowsByPlaceholders == 0 {
		return summary, fmt.Errorf("one row exceeds MySQL's 65,535 placeholder limit")
	}
	if batchSize > maxRowsByPlaceholders {
		batchSize = maxRowsByPlaceholders
	}

	file, err := os.Open(prepared.path)
	if err != nil {
		return summary, err
	}
	defer file.Close()
	decoder := json.NewDecoder(bufio.NewReaderSize(file, 64*1024))
	var raw json.RawMessage
	if err = decoder.Decode(&raw); err != nil {
		return summary, err
	}

	// ── Nontransactional write section: MySQL DDL implicitly commits, and each
	// insert batch below runs in autocommit mode. A failure can therefore leave a
	// partially created/populated target; the caller's pre-replacement backup is
	// the recovery artifact. The advisory lock remains held for this whole section.
	if targetExists {
		if _, err = conn.ExecContext(ctx, "DROP TABLE "+qualified); err != nil {
			return summary, fmt.Errorf("drop target table %s: %w", qualified, err)
		}
	}
	// Deliberately no IF NOT EXISTS: if a target outside the application's lock
	// discipline appears after the missing-target check, CREATE fails rather than
	// dropping or overwriting that other actor's table.
	if _, err = conn.ExecContext(ctx, createSQL); err != nil {
		return summary, fmt.Errorf("create target table %s: %w", qualified, err)
	}

	batch := make([][]any, 0, batchSize)
	var batchBytes int64
	var restored int64
	rowPlaceholder := "(" + strings.TrimSuffix(strings.Repeat("?,", len(quotedColumns)), ",") + ")"
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		placeholders := make([]string, len(batch))
		args := make([]any, 0, len(batch)*len(quotedColumns))
		for index, row := range batch {
			placeholders[index] = rowPlaceholder
			args = append(args, row...)
		}
		query := "INSERT INTO " + qualified + " (" + strings.Join(quotedColumns, ",") + ") VALUES " + strings.Join(placeholders, ",")
		if int64(len(query))+batchBytes+4096 >= prepared.maxPacket {
			return fmt.Errorf("restore batch exceeds max_allowed_packet")
		}
		if _, execErr := conn.ExecContext(ctx, query, args...); execErr != nil {
			return fmt.Errorf("insert restore batch into %s: %w", qualified, execErr)
		}
		restored += int64(len(batch))
		batch = batch[:0]
		batchBytes = 0
		return nil
	}

	rowIndex := 0
	for rowIndex < len(prepared.rowSizes) {
		if err = decoder.Decode(&raw); err != nil {
			return summary, fmt.Errorf("read preflighted row %d: %w", rowIndex, err)
		}
		var row Row
		if err = json.Unmarshal(raw, &row); err != nil {
			return summary, err
		}
		rowSize := prepared.rowSizes[rowIndex]
		if len(batch) > 0 && (len(batch) >= batchSize || batchBytes+rowSize+4096 >= prepared.maxPacket) {
			if err = flush(); err != nil {
				return summary, err
			}
		}
		values := make([]any, len(row.Values))
		for index, cell := range row.Values {
			if cell.Null {
				values[index] = nil
				continue
			}
			values[index], _ = base64.StdEncoding.Strict().DecodeString(cell.Data)
		}
		batch = append(batch, values)
		batchBytes += rowSize
		rowIndex++
	}
	if err = flush(); err != nil {
		return summary, err
	}
	if restored != prepared.Header.ExpectedRows {
		return summary, fmt.Errorf("backup row count mismatch after preflight")
	}
	return Summary{Database: database, Table: table, Rows: restored}, nil
}

// RestoreTable is a standalone application-race-safe restore. Higher-level
// operations use RestorePrepared so they can back up an existing target first.
func RestoreTable(ctx context.Context, db *sql.DB, path, database, table string, batchSize int) (summary Summary, err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return summary, err
	}
	defer conn.Close()
	maxPacket, err := MaxAllowedPacket(ctx, conn)
	if err != nil {
		return summary, err
	}
	prepared, err := Preflight(path, maxPacket)
	if err != nil {
		return summary, err
	}
	defer prepared.Close()
	// ── Validation/preflight above is outside the locked nontransactional write
	// section so malformed or oversized backups cannot trigger target DDL.
	if database == "" {
		database = prepared.Header.Database
	}
	if table == "" {
		table = prepared.Header.Table
	}
	lock, err := AcquireTargetLock(ctx, conn, database, table)
	if err != nil {
		return summary, err
	}
	defer func() {
		if releaseErr := lock.Release(); err == nil && releaseErr != nil {
			err = releaseErr
		}
	}()
	var exists bool
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=? AND table_name=? AND table_type='BASE TABLE'", database, table).Scan(&exists); err != nil {
		return summary, err
	}
	return RestorePrepared(ctx, lock, prepared, database, table, batchSize, exists)
}
