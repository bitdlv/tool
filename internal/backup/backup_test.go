package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestReadHeader_Valid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.toolbackup.jsonl")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	header := Header{Type: "header", Format: Format, Version: Version, CreatedAt: time.Now(), Database: "sample", Table: "users", Engine: "InnoDB", CreateSQL: "CREATE TABLE `users` (`id` bigint) ENGINE=InnoDB", Columns: []string{"id"}, ExpectedRows: 0}
	if err := json.NewEncoder(file).Encode(header); err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	if err := writeDigestRecord(digest, header); err != nil {
		t.Fatal(err)
	}
	footer := Footer{Type: "footer", Rows: 0, Algorithm: "sha256", Checksum: hex.EncodeToString(digest.Sum(nil))}
	if err := json.NewEncoder(file).Encode(footer); err != nil {
		t.Fatal(err)
	}
	file.Close()
	got, err := ReadHeader(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Database != "sample" || got.Table != "users" {
		t.Fatalf("unexpected header: %#v", got)
	}
}

func TestRewriteCreateTable_TargetQualified(t *testing.T) {
	got, err := rewriteCreateTable("CREATE TABLE `users` (\n `id` bigint\n) ENGINE=InnoDB", "archive", "accounts")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "CREATE TABLE `archive`.`accounts`") {
		t.Fatalf("unexpected SQL: %s", got)
	}
}

func TestRewriteCreateTable_RejectsCreateAsSelect(t *testing.T) {
	statements := []string{
		"CREATE TABLE `users` AS SELECT * FROM `secrets`",
		"CREATE TABLE `users` (`id` bigint) ENGINE=InnoDB AS SELECT * FROM `secrets`",
	}
	for _, statement := range statements {
		t.Run(statement, func(t *testing.T) {
			if _, err := rewriteCreateTable(statement, "archive", "accounts"); err == nil {
				t.Fatalf("expected CREATE ... AS SELECT to be rejected: %s", statement)
			}
		})
	}
}

func TestRewriteCreateTable_RejectsDangerousOrUnsupportedOptions(t *testing.T) {
	statements := []string{
		"CREATE TABLE `users` (`id` bigint) ENGINE=InnoDB DATA DIRECTORY='/tmp/attacker'",
		"CREATE TABLE `users` (`id` bigint) ENGINE=InnoDB UNION=(`archive`.`secrets`)",
		"CREATE TABLE `users` (`id` bigint) ENGINE=InnoDB PROCEDURE ANALYSE()",
		"CREATE TABLE `users` (`id` bigint) ENGINE=InnoDB INSERT_METHOD=LAST",
	}
	for _, statement := range statements {
		t.Run(statement, func(t *testing.T) {
			if _, err := rewriteCreateTable(statement, "archive", "accounts"); err == nil {
				t.Fatalf("expected dangerous or unsupported option to be rejected: %s", statement)
			}
		})
	}
}

func TestRewriteCreateTable_AcceptsNormalShowCreateTableOutput(t *testing.T) {
	statements := []string{
		"CREATE TABLE `users` (\n  `id` bigint unsigned NOT NULL AUTO_INCREMENT,\n  `email` varchar(255) NOT NULL,\n  PRIMARY KEY (`id`),\n  UNIQUE KEY `users_email_uq` (`email`)\n) ENGINE=InnoDB AUTO_INCREMENT=42 DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci",
		"CREATE TABLE `events` (\n  `id` bigint NOT NULL,\n  `description` varchar(255) DEFAULT 'SELECT; -- text, not SQL',\n  `normalized` varchar(255) GENERATED ALWAYS AS (lower(`description`)) STORED,\n  PRIMARY KEY (`id`),\n  KEY `events_normalized_idx` (`normalized`(32)) USING BTREE\n) ENGINE = InnoDB DEFAULT CHARACTER SET = utf8mb4 COLLATE = utf8mb4_unicode_ci ROW_FORMAT=DYNAMIC COMMENT='normal (InnoDB) table'",
		"CREATE TABLE `metrics` (`id` bigint NOT NULL, PRIMARY KEY (`id`)) ENGINE=InnoDB KEY_BLOCK_SIZE=8 STATS_PERSISTENT=1 STATS_AUTO_RECALC=DEFAULT STATS_SAMPLE_PAGES=32 COMPRESSION='zlib' ENCRYPTION='N'",
	}
	for _, statement := range statements {
		t.Run(statement, func(t *testing.T) {
			got, err := rewriteCreateTable(statement, "archive", "accounts")
			if err != nil {
				t.Fatalf("expected normal SHOW CREATE TABLE output to pass: %v", err)
			}
			if !strings.HasPrefix(got, "CREATE TABLE `archive`.`accounts` (") {
				t.Fatalf("unexpected rewritten CREATE TABLE: %s", got)
			}
		})
	}
}

func TestRestorePrepared_DoesNotStartTransactionWhileAdvisoryLockIsHeld(t *testing.T) {
	path := writeTestBackup(t, []Row{{Type: "row", Values: []Cell{{Data: "MQ=="}}}})
	prepared, err := Preflight(path, 1024*1024)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	mock.ExpectExec(regexp.QuoteMeta("DROP TABLE `archive`.`accounts`")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("CREATE TABLE `archive`.`accounts` (`id` bigint NOT NULL) ENGINE=InnoDB")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `archive`.`accounts` (`id`) VALUES (?)")).WithArgs([]byte("1")).WillReturnResult(sqlmock.NewResult(0, 1))

	lock := &TargetLock{conn: conn, database: "archive", table: "accounts", name: "test-lock"}
	summary, err := RestorePrepared(context.Background(), lock, prepared, "archive", "accounts", 100, true)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Rows != 1 {
		t.Fatalf("expected one restored row, got %d", summary.Rows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreTable_HoldsAdvisoryLockAcrossExistenceCheckAndWrites(t *testing.T) {
	path := writeTestBackup(t, []Row{{Type: "row", Values: []Cell{{Data: "MQ=="}}}})
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT @@max_allowed_packet")).WillReturnRows(sqlmock.NewRows([]string{"max_allowed_packet"}).AddRow(1024 * 1024))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT GET_LOCK(?, ?)")).WithArgs(sqlmock.AnyArg(), 30).WillReturnRows(sqlmock.NewRows([]string{"acquired"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=? AND table_name=? AND table_type='BASE TABLE'")).WithArgs("archive", "accounts").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectExec(regexp.QuoteMeta("DROP TABLE `archive`.`accounts`")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("CREATE TABLE `archive`.`accounts` (`id` bigint NOT NULL) ENGINE=InnoDB")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `archive`.`accounts` (`id`) VALUES (?)")).WithArgs([]byte("1")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("DO RELEASE_LOCK(?)")).WithArgs(sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))

	if _, err := RestoreTable(context.Background(), db, path, "archive", "accounts", 100); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreTable_DoesNotDropInitiallyMissingTarget(t *testing.T) {
	path := writeTestBackup(t, []Row{{Type: "row", Values: []Cell{{Data: "MQ=="}}}})
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT @@max_allowed_packet")).WillReturnRows(sqlmock.NewRows([]string{"max_allowed_packet"}).AddRow(1024 * 1024))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT GET_LOCK(?, ?)")).WithArgs(sqlmock.AnyArg(), 30).WillReturnRows(sqlmock.NewRows([]string{"acquired"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=? AND table_name=? AND table_type='BASE TABLE'")).WithArgs("archive", "accounts").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(regexp.QuoteMeta("CREATE TABLE `archive`.`accounts` (`id` bigint NOT NULL) ENGINE=InnoDB")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `archive`.`accounts` (`id`) VALUES (?)")).WithArgs([]byte("1")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("DO RELEASE_LOCK(?)")).WithArgs(sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))

	if _, err := RestoreTable(context.Background(), db, path, "archive", "accounts", 100); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestReadHeader_RejectsInvalidFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"header","format":"unknown","version":99}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadHeader(path); err == nil {
		t.Fatal("expected invalid format error")
	}
}

func writeTestBackup(t *testing.T, rows []Row) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sample.toolbackup.jsonl")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	header := Header{
		Type: "header", Format: Format, Version: Version, CreatedAt: time.Now().UTC(),
		Database: "sample", Table: "users", Engine: "InnoDB",
		CreateSQL: "CREATE TABLE `users` (`id` bigint NOT NULL) ENGINE=InnoDB",
		Columns:   []string{"id"}, ExpectedRows: int64(len(rows)),
	}
	digest := sha256.New()
	encoder := json.NewEncoder(file)
	if err := encoder.Encode(header); err != nil {
		t.Fatal(err)
	}
	if err := writeDigestRecord(digest, header); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if err := encoder.Encode(row); err != nil {
			t.Fatal(err)
		}
		if err := writeDigestRecord(digest, row); err != nil {
			t.Fatal(err)
		}
	}
	footer := Footer{Type: "footer", Rows: int64(len(rows)), Algorithm: "sha256", Checksum: hex.EncodeToString(digest.Sum(nil))}
	if err := encoder.Encode(footer); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}
