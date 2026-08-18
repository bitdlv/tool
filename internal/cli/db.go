package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/bitdlv/tool/internal/backup"
	"github.com/bitdlv/tool/internal/dbops"
	"github.com/bitdlv/tool/internal/mysqlutil"
	"github.com/bitdlv/tool/internal/safety"
	"github.com/spf13/cobra"
)

func newDBCommand() *cobra.Command {
	command := &cobra.Command{Use: "db", Short: "Safely migrate and restore MySQL tables"}
	command.AddCommand(newDBMigrateCommand(), newDBRestoreCommand(), newDBListCommand())
	return command
}

type migrationPlan struct {
	Mapping dbops.Mapping    `json:"mapping"`
	Source  dbops.TableState `json:"source"`
	Target  dbops.TableState `json:"target"`
}

func newDBMigrateCommand() *cobra.Command {
	var sourceName, targetName, backupDir string
	var batchSize int
	var yes bool
	command := &cobra.Command{
		Use:   "migrate SOURCE_DB.SOURCE_TABLE:TARGET_DB.TARGET_TABLE [...]",
		Short: "Copy tables between MySQL servers after backing up every target",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mappings := make([]dbops.Mapping, len(args))
			for index, value := range args {
				mapping, err := dbops.ParseMapping(value)
				if err != nil {
					return err
				}
				mappings[index] = mapping
			}
			if batchSize <= 0 {
				return fmt.Errorf("--batch-size must be positive")
			}
			if err := dbops.ValidateMappings(mappings); err != nil {
				return err
			}
			cfg, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			sourceDSN, err := cfg.DatabaseDSN(sourceName)
			if err != nil {
				return err
			}
			targetDSN, err := cfg.DatabaseDSN(targetName)
			if err != nil {
				return err
			}
			sourceDB, err := mysqlutil.OpenDSN(cmd.Context(), sourceName, sourceDSN)
			if err != nil {
				return err
			}
			defer sourceDB.Close()
			targetDB, err := mysqlutil.OpenDSN(cmd.Context(), targetName, targetDSN)
			if err != nil {
				return err
			}
			defer targetDB.Close()
			sourceIdentity, err := dbops.ServerIdentity(cmd.Context(), sourceDB)
			if err != nil {
				return err
			}
			targetIdentity, err := dbops.ServerIdentity(cmd.Context(), targetDB)
			if err != nil {
				return err
			}
			if err := dbops.ValidateDistinctLiveTables(sourceIdentity, targetIdentity, mappings); err != nil {
				return err
			}
			if backupDir == "" {
				backupDir = cfg.Resources.Backups
			}

			plans := make([]migrationPlan, 0, len(mappings))
			for _, mapping := range mappings {
				source, err := dbops.InspectTable(cmd.Context(), sourceDB, mapping.Source)
				if err != nil {
					return err
				}
				if !source.Exists {
					return fmt.Errorf("source table does not exist: %s", mapping.Source)
				}
				target, err := dbops.InspectTable(cmd.Context(), targetDB, mapping.Target)
				if err != nil {
					return err
				}
				plans = append(plans, migrationPlan{Mapping: mapping, Source: source, Target: target})
			}
			if err := writeJSON(cmd.OutOrStdout(), plans); err != nil {
				return err
			}
			if err := safety.RequireYes(yes, "table migration (backup, DROP, CREATE and INSERT)"); err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), err)
				return nil
			}
			for _, mapping := range mappings {
				result, err := dbops.Migrate(cmd.Context(), sourceDB, targetDB, mapping, backupDir, batchSize)
				if err != nil {
					return fmt.Errorf("migrate %s to %s: %w", mapping.Source, mapping.Target, err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "migrated %s -> %s (%d rows); source snapshot: %s\n", mapping.Source, mapping.Target, result.RestoredRows, result.SourceBackup.Path)
				if result.TargetBackup != nil {
					fmt.Fprintf(cmd.OutOrStdout(), "original target backup: %s (%d rows)\n", result.TargetBackup.Path, result.TargetBackup.Rows)
				}
			}
			return nil
		},
	}
	command.Flags().StringVar(&sourceName, "source-db", "source", "source database name from the YAML config")
	command.Flags().StringVar(&targetName, "target-db", "target", "target database name from the YAML config")
	command.Flags().StringVar(&backupDir, "backup-dir", "", "backup directory override (default: resources.backups from YAML)")
	command.Flags().IntVar(&batchSize, "batch-size", 500, "rows per target INSERT")
	command.Flags().BoolVar(&yes, "yes", false, "execute destructive database changes after printing the plan")
	return command
}

type restorePlan struct {
	File   string           `json:"file"`
	Header backup.Header    `json:"header"`
	Target dbops.TableState `json:"target"`
}

func newDBRestoreCommand() *cobra.Command {
	var databaseName, targetValue, backupDir string
	var batchSize int
	var yes bool
	command := &cobra.Command{
		Use:   "restore BACKUP_FILE [...]",
		Short: "Restore portable backups after backing up every existing target",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if batchSize <= 0 {
				return fmt.Errorf("--batch-size must be positive")
			}
			if targetValue != "" && len(args) != 1 {
				return fmt.Errorf("--target can only be used with one backup file")
			}
			cfg, err := loadConfig(cmd)
			if err != nil {
				return err
			}
			dsn, err := cfg.DatabaseDSN(databaseName)
			if err != nil {
				return err
			}
			db, err := mysqlutil.OpenDSN(cmd.Context(), databaseName, dsn)
			if err != nil {
				return err
			}
			defer db.Close()
			if backupDir == "" {
				backupDir = cfg.Resources.Backups
			}
			plans := make([]restorePlan, 0, len(args))
			for _, file := range args {
				header, err := backup.ReadHeader(file)
				if err != nil {
					return fmt.Errorf("read %s: %w", file, err)
				}
				target := dbops.TableRef{Database: header.Database, Table: header.Table}
				if targetValue != "" {
					target, err = dbops.ParseTableRef(targetValue)
					if err != nil {
						return err
					}
				}
				state, err := dbops.InspectTable(cmd.Context(), db, target)
				if err != nil {
					return err
				}
				plans = append(plans, restorePlan{File: file, Header: header, Target: state})
			}
			if err := writeJSON(cmd.OutOrStdout(), plans); err != nil {
				return err
			}
			if err := safety.RequireYes(yes, "table restore (backup, DROP, CREATE and INSERT)"); err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), err)
				return nil
			}
			for _, plan := range plans {
				restored, original, err := dbops.RestoreWithBackup(cmd.Context(), db, plan.File, plan.Target.Ref, backupDir, batchSize)
				if err != nil {
					return err
				}
				if original != nil {
					fmt.Fprintf(cmd.OutOrStdout(), "original target backup: %s (%d rows)\n", original.Path, original.Rows)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "restored %s.%s (%d rows) from %s\n", restored.Database, restored.Table, restored.Rows, plan.File)
			}
			return nil
		},
	}
	command.Flags().StringVar(&databaseName, "database", "target", "target database name from the YAML config")
	command.Flags().StringVar(&targetValue, "target", "", "override target as database.table (single backup only)")
	command.Flags().StringVar(&backupDir, "backup-dir", "", "backup directory override (default: resources.backups from YAML)")
	command.Flags().IntVar(&batchSize, "batch-size", 500, "rows per target INSERT")
	command.Flags().BoolVar(&yes, "yes", false, "execute destructive database changes after printing the plan")
	return command
}

func newDBListCommand() *cobra.Command {
	var dir string
	command := &cobra.Command{
		Use:   "list",
		Short: "List and validate portable backup headers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if dir == "" {
				cfg, err := loadConfig(cmd)
				if err != nil {
					return err
				}
				dir = cfg.Resources.Backups
			}
			var result []restorePlan
			err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".toolbackup.jsonl") {
					return nil
				}
				header, err := backup.ReadHeader(path)
				if err != nil {
					return fmt.Errorf("invalid backup %s: %w", path, err)
				}
				result = append(result, restorePlan{File: path, Header: header})
				return nil
			})
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), result)
		},
	}
	command.Flags().StringVar(&dir, "dir", "", "backup directory override (default: resources.backups from YAML)")
	return command
}

func writeJSON(writer interface{ Write([]byte) (int, error) }, value any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
