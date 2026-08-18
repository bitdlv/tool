package rbac

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

func PlanBindRole(ctx context.Context, db *sql.DB, tables Tables, project, roleCode string) (BindPlan, error) {
	if err := tables.Validate(); err != nil {
		return BindPlan{}, err
	}
	if strings.TrimSpace(project) == "" || strings.TrimSpace(roleCode) == "" {
		return BindPlan{}, fmt.Errorf("project and role code are required")
	}
	if err := validateRoleInput(project, roleCode); err != nil {
		return BindPlan{}, err
	}
	plan := BindPlan{Project: project, RoleCode: roleCode}
	query := "SELECT id FROM " + tables.quote(tables.Roles) + " WHERE code=?"
	if err := db.QueryRowContext(ctx, query, roleCode).Scan(&plan.RoleID); err != nil {
		return BindPlan{}, fmt.Errorf("resolve role code %q: %w", roleCode, err)
	}

	rows, err := db.QueryContext(ctx, "SELECT id FROM "+tables.quote(tables.API)+" WHERE project=? AND status=1", project)
	if err != nil {
		return BindPlan{}, fmt.Errorf("load project APIs: %w", err)
	}
	var desired []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return BindPlan{}, err
		}
		desired = append(desired, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return BindPlan{}, fmt.Errorf("load project APIs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return BindPlan{}, fmt.Errorf("close project APIs: %w", err)
	}

	boundRows, err := db.QueryContext(ctx, "SELECT api_id FROM "+tables.quote(tables.RoleAPI)+" WHERE role_id=? AND enable=1", plan.RoleID)
	if err != nil {
		return BindPlan{}, fmt.Errorf("load existing role bindings: %w", err)
	}
	bound := make(map[int64]struct{})
	for boundRows.Next() {
		var id int64
		if err := boundRows.Scan(&id); err != nil {
			boundRows.Close()
			return BindPlan{}, err
		}
		bound[id] = struct{}{}
	}
	if err := boundRows.Err(); err != nil {
		boundRows.Close()
		return BindPlan{}, fmt.Errorf("load existing role bindings: %w", err)
	}
	if err := boundRows.Close(); err != nil {
		return BindPlan{}, fmt.Errorf("close existing role bindings: %w", err)
	}
	for _, id := range desired {
		if _, exists := bound[id]; exists {
			plan.AlreadyBound++
			continue
		}
		plan.APIIDs = append(plan.APIIDs, id)
	}
	sort.Slice(plan.APIIDs, func(i, j int) bool { return plan.APIIDs[i] < plan.APIIDs[j] })
	return plan, nil
}

func ApplyBindRole(ctx context.Context, db *sql.DB, tables Tables, plan BindPlan, batchSize int) (err error) {
	// ── 事务外：角色、项目、API ID 集合、表名与批大小已查询并验证。
	if err := tables.Validate(); err != nil {
		return err
	}
	if plan.RoleID <= 0 || batchSize <= 0 || strings.TrimSpace(plan.Project) == "" || strings.TrimSpace(plan.RoleCode) == "" {
		return fmt.Errorf("project, role identity, and positive batch size are required")
	}
	if err := validateRoleInput(plan.Project, plan.RoleCode); err != nil {
		return err
	}
	seen := make(map[int64]struct{}, len(plan.APIIDs))
	for _, apiID := range plan.APIIDs {
		if apiID <= 0 {
			return fmt.Errorf("planned API IDs must be positive")
		}
		if _, exists := seen[apiID]; exists {
			return fmt.Errorf("planned API ID %d is duplicated", apiID)
		}
		seen[apiID] = struct{}{}
	}
	cappedBatchSize := bindRoleBatchSize(batchSize)

	// ── 事务内：仅执行受角色身份与 API 项目/状态约束的批量写，以及逐批验证写入结果的读取。
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	for start := 0; start < len(plan.APIIDs); start += cappedBatchSize {
		end := min(start+cappedBatchSize, len(plan.APIIDs))
		batch := plan.APIIDs[start:end]
		placeholders := make([]string, len(batch))
		writeArgs := make([]any, 0, len(batch)+3)
		for index, apiID := range batch {
			placeholders[index] = "?"
			writeArgs = append(writeArgs, apiID)
		}
		writeArgs = append(writeArgs, plan.RoleID, plan.RoleCode, plan.Project)
		query := "INSERT INTO " + tables.quote(tables.RoleAPI) + " (role_id,api_id,enable)" +
			" SELECT r.id,a.id,1 FROM " + tables.quote(tables.Roles) + " r JOIN " + tables.quote(tables.API) + " a ON a.id IN (" + strings.Join(placeholders, ",") + ")" +
			" WHERE r.id=? AND r.code=? AND a.project=? AND a.status=1 ON DUPLICATE KEY UPDATE enable=1"
		if _, err = tx.ExecContext(ctx, query, writeArgs...); err != nil {
			return fmt.Errorf("bind role APIs: %w", err)
		}

		verifyArgs := make([]any, 0, len(batch)+3)
		verifyArgs = append(verifyArgs, plan.RoleID, plan.RoleCode, plan.Project)
		for _, apiID := range batch {
			verifyArgs = append(verifyArgs, apiID)
		}
		verifyQuery := "SELECT COUNT(*) FROM " + tables.quote(tables.RoleAPI) + " ra" +
			" JOIN " + tables.quote(tables.Roles) + " r ON r.id=ra.role_id" +
			" JOIN " + tables.quote(tables.API) + " a ON a.id=ra.api_id" +
			" WHERE ra.role_id=? AND r.code=? AND a.project=? AND a.status=1 AND ra.enable=1 AND ra.api_id IN (" + strings.Join(placeholders, ",") + ")"
		var verified int
		if err = tx.QueryRowContext(ctx, verifyQuery, verifyArgs...).Scan(&verified); err != nil {
			return fmt.Errorf("verify bound role APIs: %w", err)
		}
		if verified != len(batch) {
			return fmt.Errorf("bind role plan is stale: verified %d of %d planned API IDs", verified, len(batch))
		}
	}
	return tx.Commit()
}

func bindRoleBatchSize(requested int) int {
	return sqlBatchSize(requested, 1, 3)
}
