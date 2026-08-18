package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bitdlv/tool/internal/fileutil"
	"github.com/bitdlv/tool/internal/mysqlutil"
	openapikit "github.com/bitdlv/tool/internal/openapi"
	"github.com/bitdlv/tool/internal/rbac"
	"github.com/bitdlv/tool/internal/safety"
	"github.com/spf13/cobra"
)

func newOpenAPICommand() *cobra.Command {
	command := &cobra.Command{Use: "openapi", Short: "Inspect Swagger 2.0 JSON and synchronize generic RBAC tables"}
	command.AddCommand(newOpenAPIInspectCommand(), newOpenAPISyncCommand(), newOpenAPIBindRoleCommand())
	return command
}

func newOpenAPIInspectCommand() *cobra.Command {
	var bodyPrefix, output string
	var yes bool
	command := &cobra.Command{
		Use:   "inspect [INPUT_FILE_OR_DIRECTORY ...]",
		Short: "Create a deterministic API and response-field manifest",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				cfg, err := loadConfig(cmd)
				if err != nil {
					return err
				}
				args = []string{cfg.Resources.OpenAPI}
			}
			manifest, files, err := openapikit.Load(args, bodyPrefix)
			if err != nil {
				return err
			}
			result := struct {
				Files    []string            `json:"files"`
				Manifest openapikit.Manifest `json:"manifest"`
			}{Files: files, Manifest: manifest}
			if output == "" || output == "-" {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			if _, err := os.Stat(output); err == nil && !yes {
				return fmt.Errorf("output %s exists; pass --yes to overwrite", output)
			} else if err != nil && !os.IsNotExist(err) {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
				return err
			}
			temp, err := os.CreateTemp(filepath.Dir(output), ".tool-openapi-*.tmp")
			if err != nil {
				return err
			}
			name := temp.Name()
			defer os.Remove(name)
			encoder := json.NewEncoder(temp)
			encoder.SetIndent("", "  ")
			if err := encoder.Encode(result); err != nil {
				temp.Close()
				return err
			}
			if err := temp.Sync(); err != nil {
				temp.Close()
				return err
			}
			if err := temp.Close(); err != nil {
				return err
			}
			if err := fileutil.Publish(name, output, yes); err != nil {
				return fmt.Errorf("publish OpenAPI manifest: %w", err)
			}
			return nil
		},
	}
	command.Flags().StringVar(&bodyPrefix, "body-prefix", "data", "root prefix for flattened response fields")
	command.Flags().StringVarP(&output, "out", "o", "-", "manifest output path or - for stdout")
	command.Flags().BoolVar(&yes, "yes", false, "allow overwriting an existing manifest")
	return command
}

type syncPreview struct {
	Files      []string      `json:"files"`
	Project    string        `json:"project"`
	APIs       int           `json:"api_count"`
	BodyFields int           `json:"body_field_count"`
	Plan       rbac.SyncPlan `json:"plan"`
}

func newOpenAPISyncCommand() *cobra.Command {
	var bodyPrefix, project, databaseName string
	var batchSize int
	var yes bool
	tables := rbac.DefaultTables()
	command := &cobra.Command{
		Use:   "sync INPUT_FILE_OR_DIRECTORY [...]",
		Short: "Upsert API metadata and disable removed project APIs",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			manifest, files, err := openapikit.Load(args, bodyPrefix)
			if err != nil {
				return err
			}
			if batchSize <= 0 {
				return fmt.Errorf("--batch-size must be positive")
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
			plan, err := rbac.PlanSync(cmd.Context(), db, tables, project, manifest)
			if err != nil {
				return err
			}
			preview := syncPreview{Files: files, Project: project, APIs: len(manifest.APIs), BodyFields: len(manifest.BodyFields), Plan: plan}
			if err := writeJSON(cmd.OutOrStdout(), preview); err != nil {
				return err
			}
			if err := safety.RequireYes(yes, "OpenAPI RBAC synchronization"); err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), err)
				return nil
			}
			if err := rbac.ApplySync(cmd.Context(), db, tables, project, manifest, plan, batchSize); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "synchronized %d APIs and %d response fields for project %q\n", len(manifest.APIs), len(manifest.BodyFields), project)
			return nil
		},
	}
	command.Flags().StringVar(&bodyPrefix, "body-prefix", "data", "root prefix for flattened response fields")
	command.Flags().StringVar(&project, "project", "", "managed project scope (required)")
	command.Flags().StringVar(&databaseName, "database", "rbac", "database name from the YAML config")
	command.Flags().IntVar(&batchSize, "batch-size", 500, "rows per write batch")
	command.Flags().BoolVar(&yes, "yes", false, "execute database writes after printing original rows and the plan")
	addTableFlags(command, &tables)
	_ = command.MarkFlagRequired("project")
	return command
}

func newOpenAPIBindRoleCommand() *cobra.Command {
	var project, roleCode, databaseName string
	var batchSize int
	var yes bool
	tables := rbac.DefaultTables()
	command := &cobra.Command{
		Use:   "bind-role",
		Short: "Bind all active APIs in a project to a role code without N+1 queries",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if batchSize <= 0 {
				return fmt.Errorf("--batch-size must be positive")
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
			plan, err := rbac.PlanBindRole(cmd.Context(), db, tables, project, roleCode)
			if err != nil {
				return err
			}
			if err := writeJSON(cmd.OutOrStdout(), plan); err != nil {
				return err
			}
			if err := safety.RequireYes(yes, "role-to-API binding"); err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), err)
				return nil
			}
			if err := rbac.ApplyBindRole(cmd.Context(), db, tables, plan, batchSize); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "bound %d APIs to role %q (%d already bound)\n", len(plan.APIIDs), roleCode, plan.AlreadyBound)
			return nil
		},
	}
	command.Flags().StringVar(&project, "project", "", "managed project scope (required)")
	command.Flags().StringVar(&roleCode, "role-code", "", "role code (required)")
	command.Flags().StringVar(&databaseName, "database", "rbac", "database name from the YAML config")
	command.Flags().IntVar(&batchSize, "batch-size", 500, "bindings per write batch")
	command.Flags().BoolVar(&yes, "yes", false, "execute database writes after printing the plan")
	addTableFlags(command, &tables)
	_ = command.MarkFlagRequired("project")
	_ = command.MarkFlagRequired("role-code")
	return command
}

func addTableFlags(command *cobra.Command, tables *rbac.Tables) {
	command.Flags().StringVar(&tables.API, "api-table", tables.API, "API metadata table")
	command.Flags().StringVar(&tables.Body, "body-table", tables.Body, "API response-field table")
	command.Flags().StringVar(&tables.Roles, "roles-table", tables.Roles, "roles table")
	command.Flags().StringVar(&tables.RoleAPI, "role-api-table", tables.RoleAPI, "role/API binding table")
}
