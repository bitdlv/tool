package dbops

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"time"

	"github.com/bitdlv/tool/internal/backup"
	"github.com/bitdlv/tool/internal/mysqlutil"
)

type MigrateResult struct {
	Mapping      Mapping
	SourceBackup backup.Summary
	TargetBackup *backup.Summary
	RestoredRows int64
}

func BackupPath(dir string, ref TableRef, purpose string, now time.Time) string {
	name := fmt.Sprintf("%s.%s.%s.%s.toolbackup.jsonl", ref.Database, ref.Table, now.UTC().Format("20060102T150405.000000000Z"), purpose)
	return filepath.Join(dir, name)
}

// Migrate snapshots the source under a READ lock, then backs up and replaces an
// existing target under a WRITE lock on one dedicated target connection.
func Migrate(ctx context.Context, sourceDB, targetDB *sql.DB, mapping Mapping, backupDir string, batchSize int) (result MigrateResult, err error) {
	result.Mapping = mapping
	now := time.Now()
	sourcePath := BackupPath(backupDir, mapping.Source, "source", now)
	result.SourceBackup, err = exportLocked(ctx, sourceDB, mapping.Source, sourcePath, "READ")
	if err != nil {
		return result, fmt.Errorf("snapshot source: %w", err)
	}

	targetConn, err := targetDB.Conn(ctx)
	if err != nil {
		return result, fmt.Errorf("reserve target connection: %w", err)
	}
	defer targetConn.Close()
	maxPacket, err := backup.MaxAllowedPacket(ctx, targetConn)
	if err != nil {
		return result, err
	}
	// Full validation, decoding, row count, packet sizing, and checksum checks
	// happen before the target is inspected for replacement or any DDL runs.
	prepared, err := backup.Preflight(sourcePath, maxPacket)
	if err != nil {
		return result, fmt.Errorf("preflight source backup: %w", err)
	}
	defer prepared.Close()
	targetLock, err := backup.AcquireTargetLock(ctx, targetConn, mapping.Target.Database, mapping.Target.Table)
	if err != nil {
		return result, err
	}
	defer func() {
		if releaseErr := targetLock.Release(); err == nil && releaseErr != nil {
			err = releaseErr
		}
	}()

	exists, err := tableExists(ctx, targetConn, mapping.Target)
	if err != nil {
		return result, err
	}
	if exists {
		qualified, _ := mysqlutil.QuoteTable(mapping.Target.Database, mapping.Target.Table)
		if _, err = targetConn.ExecContext(ctx, "LOCK TABLES "+qualified+" WRITE"); err != nil {
			return result, fmt.Errorf("lock target table %s: %w", mapping.Target, err)
		}
		defer func() { _, _ = targetConn.ExecContext(context.Background(), "UNLOCK TABLES") }()

		targetPath := BackupPath(backupDir, mapping.Target, "before-migrate", now)
		targetBackup, backupErr := backup.ExportTable(ctx, targetConn, mapping.Target.Database, mapping.Target.Table, targetPath)
		if backupErr != nil {
			return result, fmt.Errorf("backup WRITE-locked target before replacement: %w", backupErr)
		}
		result.TargetBackup = &targetBackup
	}

	restored, err := backup.RestorePrepared(ctx, targetLock, prepared, mapping.Target.Database, mapping.Target.Table, batchSize, exists)
	if err != nil {
		return result, err
	}
	result.RestoredRows = restored.Rows
	return result, nil
}

func RestoreWithBackup(ctx context.Context, db *sql.DB, file string, target TableRef, backupDir string, batchSize int) (restored backup.Summary, original *backup.Summary, err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return restored, nil, err
	}
	defer conn.Close()
	maxPacket, err := backup.MaxAllowedPacket(ctx, conn)
	if err != nil {
		return restored, nil, err
	}
	prepared, err := backup.Preflight(file, maxPacket)
	if err != nil {
		return restored, nil, err
	}
	defer prepared.Close()
	targetLock, err := backup.AcquireTargetLock(ctx, conn, target.Database, target.Table)
	if err != nil {
		return restored, nil, err
	}
	defer func() {
		if releaseErr := targetLock.Release(); err == nil && releaseErr != nil {
			err = releaseErr
		}
	}()

	exists, err := tableExists(ctx, conn, target)
	if err != nil {
		return restored, nil, err
	}
	if exists {
		qualified, _ := mysqlutil.QuoteTable(target.Database, target.Table)
		if _, err = conn.ExecContext(ctx, "LOCK TABLES "+qualified+" WRITE"); err != nil {
			return restored, nil, fmt.Errorf("lock target table %s: %w", target, err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "UNLOCK TABLES") }()
		path := BackupPath(backupDir, target, "before-restore", time.Now())
		summary, backupErr := backup.ExportTable(ctx, conn, target.Database, target.Table, path)
		if backupErr != nil {
			return restored, nil, fmt.Errorf("backup WRITE-locked target before restore: %w", backupErr)
		}
		original = &summary
	}
	restored, err = backup.RestorePrepared(ctx, targetLock, prepared, target.Database, target.Table, batchSize, exists)
	if err == nil {
		restored.Path = file
	}
	return restored, original, err
}

func exportLocked(ctx context.Context, db *sql.DB, ref TableRef, path, mode string) (backup.Summary, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return backup.Summary{}, err
	}
	defer conn.Close()
	qualified, err := mysqlutil.QuoteTable(ref.Database, ref.Table)
	if err != nil {
		return backup.Summary{}, err
	}
	if _, err := conn.ExecContext(ctx, "LOCK TABLES "+qualified+" "+mode); err != nil {
		return backup.Summary{}, fmt.Errorf("lock table %s %s: %w", ref, mode, err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "UNLOCK TABLES") }()
	return backup.ExportTable(ctx, conn, ref.Database, ref.Table, path)
}

func tableExists(ctx context.Context, conn *sql.Conn, ref TableRef) (bool, error) {
	var exists bool
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=? AND table_name=? AND table_type='BASE TABLE'", ref.Database, ref.Table).Scan(&exists); err != nil {
		return false, fmt.Errorf("inspect table %s: %w", ref, err)
	}
	return exists, nil
}
