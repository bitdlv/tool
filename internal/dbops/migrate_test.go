package dbops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/bitdlv/tool/internal/backup"
)

func TestRestoreWithBackup_AdvisoryLockCoversBackupAndReplacementWithoutTransaction(t *testing.T) {
	backupDir := t.TempDir()
	input := writeRestoreInput(t, backupDir)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT @@max_allowed_packet")).WillReturnRows(sqlmock.NewRows([]string{"max_allowed_packet"}).AddRow(1024 * 1024))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT GET_LOCK(?, ?)")).WithArgs(sqlmock.AnyArg(), 30).WillReturnRows(sqlmock.NewRows([]string{"acquired"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=? AND table_name=? AND table_type='BASE TABLE'")).WithArgs("archive", "accounts").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectExec(regexp.QuoteMeta("LOCK TABLES `archive`.`accounts` WRITE")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT engine FROM information_schema.tables WHERE table_schema=? AND table_name=? AND table_type='BASE TABLE'")).WithArgs("archive", "accounts").WillReturnRows(sqlmock.NewRows([]string{"engine"}).AddRow("InnoDB"))
	mock.ExpectQuery(regexp.QuoteMeta("SHOW CREATE TABLE `archive`.`accounts`")).WillReturnRows(sqlmock.NewRows([]string{"Table", "Create Table"}).AddRow("accounts", "CREATE TABLE `accounts` (`id` bigint NOT NULL) ENGINE=InnoDB"))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT column_name FROM information_schema.columns WHERE table_schema=? AND table_name=? AND generation_expression='' ORDER BY ordinal_position")).WithArgs("archive", "accounts").WillReturnRows(sqlmock.NewRows([]string{"column_name"}).AddRow("id"))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM `archive`.`accounts`")).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT `id` FROM `archive`.`accounts`")).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow([]byte("9")))
	mock.ExpectExec(regexp.QuoteMeta("DROP TABLE `archive`.`accounts`")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("CREATE TABLE `archive`.`accounts` (`id` bigint NOT NULL) ENGINE=InnoDB")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `archive`.`accounts` (`id`) VALUES (?)")).WithArgs([]byte("1")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("UNLOCK TABLES")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("DO RELEASE_LOCK(?)")).WithArgs(sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))

	restored, original, err := RestoreWithBackup(context.Background(), db, input, TableRef{Database: "archive", Table: "accounts"}, backupDir, 100)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Rows != 1 {
		t.Fatalf("expected one restored row, got %d", restored.Rows)
	}
	if original == nil || original.Rows != 1 {
		t.Fatalf("expected backup of the existing target, got %#v", original)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func writeRestoreInput(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "input.toolbackup.jsonl")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	header := backup.Header{
		Type: "header", Format: backup.Format, Version: backup.Version, CreatedAt: time.Now().UTC(),
		Database: "sample", Table: "users", Engine: "InnoDB",
		CreateSQL: "CREATE TABLE `users` (`id` bigint NOT NULL) ENGINE=InnoDB",
		Columns:   []string{"id"}, ExpectedRows: 1,
	}
	row := backup.Row{Type: "row", Values: []backup.Cell{{Data: "MQ=="}}}
	digest := sha256.New()
	encoder := json.NewEncoder(file)
	for _, record := range []any{header, row} {
		encoded, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		encoded = append(encoded, '\n')
		if _, err := file.Write(encoded); err != nil {
			t.Fatal(err)
		}
		if _, err := digest.Write(encoded); err != nil {
			t.Fatal(err)
		}
	}
	footer := backup.Footer{Type: "footer", Rows: 1, Algorithm: "sha256", Checksum: hex.EncodeToString(digest.Sum(nil))}
	if err := encoder.Encode(footer); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}
