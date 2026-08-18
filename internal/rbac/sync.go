package rbac

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/bitdlv/tool/internal/openapi"
)

const maxSQLPlaceholders = 65534

func PlanSync(ctx context.Context, db *sql.DB, tables Tables, project string, manifest openapi.Manifest) (SyncPlan, error) {
	if err := tables.Validate(); err != nil {
		return SyncPlan{}, err
	}
	if strings.TrimSpace(project) == "" {
		return SyncPlan{}, fmt.Errorf("project is required")
	}
	if err := validateSyncInput(project, manifest); err != nil {
		return SyncPlan{}, err
	}

	query := "SELECT id,project,service,service_name,name,method,path,operation_id,status FROM " + tables.quote(tables.API) + " WHERE project=?"
	rows, err := db.QueryContext(ctx, query, project)
	if err != nil {
		return SyncPlan{}, fmt.Errorf("load existing APIs: %w", err)
	}
	existing := make(map[string]ExistingAPI)
	for rows.Next() {
		var item ExistingAPI
		if err := rows.Scan(&item.ID, &item.Project, &item.Service, &item.ServiceName, &item.Name, &item.Method, &item.Path, &item.OperationID, &item.Status); err != nil {
			rows.Close()
			return SyncPlan{}, fmt.Errorf("scan existing API: %w", err)
		}
		existing[apiKey(item.Method, item.Path)] = item
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return SyncPlan{}, fmt.Errorf("load existing APIs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return SyncPlan{}, fmt.Errorf("close existing APIs: %w", err)
	}

	plan := SyncPlan{}
	for _, api := range manifest.APIs {
		key := apiKey(api.Method, api.Path)
		current, found := existing[key]
		if !found {
			plan.Insert = append(plan.Insert, key)
			continue
		}
		delete(existing, key)
		service := apiService(api)
		if current.Service != service || current.ServiceName != api.ServiceName || current.Name != api.Name || current.OperationID != api.OperationID || current.Status != 1 {
			plan.Update = append(plan.Update, current)
		} else {
			plan.Unchanged++
		}
	}
	for _, item := range existing {
		if item.Status != 0 {
			plan.Disable = append(plan.Disable, item)
		}
	}

	bodyQuery := "SELECT b.id,b.api_id,a.method,a.path,b.kkey,b.type,b.remark FROM " + tables.quote(tables.Body) + " b JOIN " + tables.quote(tables.API) + " a ON a.id=b.api_id WHERE a.project=?"
	bodyRows, err := db.QueryContext(ctx, bodyQuery, project)
	if err != nil {
		return SyncPlan{}, fmt.Errorf("load existing API body fields: %w", err)
	}
	existingBody := make(map[string]ExistingBody)
	for bodyRows.Next() {
		var item ExistingBody
		var method, path string
		if err := bodyRows.Scan(&item.ID, &item.APIID, &method, &path, &item.Key, &item.Type, &item.Remark); err != nil {
			bodyRows.Close()
			return SyncPlan{}, fmt.Errorf("scan existing API body field: %w", err)
		}
		item.OperationKey = apiKey(method, path)
		existingBody[bodyKey(item.OperationKey, item.Key)] = item
	}
	if err := bodyRows.Err(); err != nil {
		bodyRows.Close()
		return SyncPlan{}, fmt.Errorf("load existing API body fields: %w", err)
	}
	if err := bodyRows.Close(); err != nil {
		return SyncPlan{}, fmt.Errorf("close existing API body fields: %w", err)
	}

	for _, field := range manifest.BodyFields {
		field.OperationKey = canonicalOperationKey(field.OperationKey)
		key := bodyKey(field.OperationKey, field.Key)
		current, found := existingBody[key]
		if !found {
			plan.BodyInsert = append(plan.BodyInsert, field)
			continue
		}
		delete(existingBody, key)
		if current.Type != field.Type || current.Remark != field.Remark {
			plan.BodyUpdate = append(plan.BodyUpdate, current)
		} else {
			plan.BodyUnchanged++
		}
	}
	for _, item := range existingBody {
		plan.BodyDelete = append(plan.BodyDelete, item)
	}

	sort.Strings(plan.Insert)
	sort.Slice(plan.Update, func(i, j int) bool { return plan.Update[i].ID < plan.Update[j].ID })
	sort.Slice(plan.Disable, func(i, j int) bool { return plan.Disable[i].ID < plan.Disable[j].ID })
	sort.Slice(plan.BodyInsert, func(i, j int) bool {
		if plan.BodyInsert[i].OperationKey == plan.BodyInsert[j].OperationKey {
			return plan.BodyInsert[i].Key < plan.BodyInsert[j].Key
		}
		return plan.BodyInsert[i].OperationKey < plan.BodyInsert[j].OperationKey
	})
	sort.Slice(plan.BodyUpdate, func(i, j int) bool { return plan.BodyUpdate[i].ID < plan.BodyUpdate[j].ID })
	sort.Slice(plan.BodyDelete, func(i, j int) bool { return plan.BodyDelete[i].ID < plan.BodyDelete[j].ID })
	return plan, nil
}

type apiUpdate struct {
	original ExistingAPI
	desired  openapi.API
}

type bodyUpdate struct {
	original ExistingBody
	desired  openapi.BodyField
}

func ApplySync(ctx context.Context, db *sql.DB, tables Tables, project string, manifest openapi.Manifest, plan SyncPlan, batchSize int) (err error) {
	// ── 事务外：参数、标识符、批大小、约束和变更计划均已验证/组装。
	if err := tables.Validate(); err != nil {
		return err
	}
	if batchSize <= 0 || strings.TrimSpace(project) == "" {
		return fmt.Errorf("project and a positive batch size are required")
	}
	if err := validateSyncInput(project, manifest); err != nil {
		return err
	}
	insertAPIs, updateAPIs, updateBodies, err := prepareSyncChanges(manifest, plan)
	if err != nil {
		return err
	}
	if err := validateSyncUniqueConstraints(ctx, db, tables); err != nil {
		return err
	}

	// ── 事务内：仅执行计划列出的批量写，以及解析正文变更所需的单次 API ID 查询。
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if err = insertAPIBatches(ctx, tx, tables, project, insertAPIs, batchSize); err != nil {
		return err
	}
	if err = updateAPIBatches(ctx, tx, tables, project, updateAPIs, batchSize); err != nil {
		return err
	}
	if err = disableAPIBatches(ctx, tx, tables, project, plan.Disable, batchSize); err != nil {
		return err
	}

	var apiIDs map[string]int64
	if len(plan.BodyInsert) > 0 || len(updateBodies) > 0 {
		apiIDs, err = loadProjectAPIIDs(ctx, tx, tables, project)
		if err != nil {
			return err
		}
	}
	if err = insertBodyBatches(ctx, tx, tables, apiIDs, plan.BodyInsert, batchSize); err != nil {
		return err
	}
	if err = updateBodyBatches(ctx, tx, tables, project, updateBodies, batchSize); err != nil {
		return err
	}
	if err = deleteBodyBatches(ctx, tx, tables, project, plan.BodyDelete, batchSize); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return err
	}
	return nil
}

func prepareSyncChanges(manifest openapi.Manifest, plan SyncPlan) ([]openapi.API, []apiUpdate, []bodyUpdate, error) {
	apis := make(map[string]openapi.API, len(manifest.APIs))
	for _, api := range manifest.APIs {
		apis[apiKey(api.Method, api.Path)] = api
	}
	bodies := make(map[string]openapi.BodyField, len(manifest.BodyFields))
	for _, field := range manifest.BodyFields {
		field.OperationKey = canonicalOperationKey(field.OperationKey)
		bodies[bodyKey(field.OperationKey, field.Key)] = field
	}

	insertAPIs := make([]openapi.API, 0, len(plan.Insert))
	for _, key := range plan.Insert {
		desired, found := apis[canonicalOperationKey(key)]
		if !found {
			return nil, nil, nil, fmt.Errorf("sync plan insert %q is absent from manifest", key)
		}
		insertAPIs = append(insertAPIs, desired)
	}
	updateAPIs := make([]apiUpdate, 0, len(plan.Update))
	for _, original := range plan.Update {
		desired, found := apis[apiKey(original.Method, original.Path)]
		if !found {
			return nil, nil, nil, fmt.Errorf("sync plan update %s is absent from manifest", apiKey(original.Method, original.Path))
		}
		updateAPIs = append(updateAPIs, apiUpdate{original: original, desired: desired})
	}
	updateBodies := make([]bodyUpdate, 0, len(plan.BodyUpdate))
	for _, original := range plan.BodyUpdate {
		desired, found := bodies[bodyKey(canonicalOperationKey(original.OperationKey), original.Key)]
		if !found {
			return nil, nil, nil, fmt.Errorf("sync plan body update %s/%s is absent from manifest", original.OperationKey, original.Key)
		}
		updateBodies = append(updateBodies, bodyUpdate{original: original, desired: desired})
	}
	return insertAPIs, updateAPIs, updateBodies, nil
}

func validateSyncUniqueConstraints(ctx context.Context, db *sql.DB, tables Tables) error {
	query := "SELECT table_name,index_name,column_name,seq_in_index FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name IN (?,?) AND non_unique=0 ORDER BY table_name,index_name,seq_in_index"
	rows, err := db.QueryContext(ctx, query, tables.API, tables.Body)
	if err != nil {
		return fmt.Errorf("inspect RBAC unique constraints: %w", err)
	}
	defer rows.Close()

	indexes := make(map[string]map[string][]string)
	for rows.Next() {
		var table, index, column string
		var sequence int
		if err := rows.Scan(&table, &index, &column, &sequence); err != nil {
			return fmt.Errorf("scan RBAC unique constraint: %w", err)
		}
		if indexes[table] == nil {
			indexes[table] = make(map[string][]string)
		}
		indexes[table][index] = append(indexes[table][index], strings.ToLower(column))
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("inspect RBAC unique constraints: %w", err)
	}

	missing := make([]string, 0, 2)
	if !hasExactUniqueIndex(indexes[tables.API], []string{"project", "method", "path"}) {
		missing = append(missing, tables.API+"(project,method,path)")
	}
	if !hasExactUniqueIndex(indexes[tables.Body], []string{"api_id", "kkey"}) {
		missing = append(missing, tables.Body+"(api_id,kkey)")
	}
	if len(missing) > 0 {
		return fmt.Errorf("required unique constraint missing: %s", strings.Join(missing, ", "))
	}
	return nil
}

func hasExactUniqueIndex(indexes map[string][]string, required []string) bool {
	for _, columns := range indexes {
		if len(columns) != len(required) {
			continue
		}
		match := true
		for index := range required {
			if columns[index] != required[index] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func insertAPIBatches(ctx context.Context, tx *sql.Tx, tables Tables, project string, apis []openapi.API, requested int) error {
	batchSize := sqlBatchSize(requested, 7, 0)
	for start := 0; start < len(apis); start += batchSize {
		end := min(start+batchSize, len(apis))
		placeholders := make([]string, end-start)
		args := make([]any, 0, (end-start)*7)
		for index, api := range apis[start:end] {
			placeholders[index] = "(?,?,?,?,?,?,?,1)"
			args = append(args, project, apiService(api), api.ServiceName, api.Name, strings.ToUpper(api.Method), api.Path, api.OperationID)
		}
		query := "INSERT INTO " + tables.quote(tables.API) + " (project,service,service_name,name,method,path,operation_id,status) VALUES " + strings.Join(placeholders, ",")
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("insert APIs: %w", err)
		}
	}
	return nil
}

func updateAPIBatches(ctx context.Context, tx *sql.Tx, tables Tables, project string, updates []apiUpdate, requested int) error {
	batchSize := sqlBatchSize(requested, 9, 1)
	for start := 0; start < len(updates); start += batchSize {
		end := min(start+batchSize, len(updates))
		batch := updates[start:end]
		serviceCases := make([]string, len(batch))
		serviceNameCases := make([]string, len(batch))
		nameCases := make([]string, len(batch))
		operationCases := make([]string, len(batch))
		ids := make([]string, len(batch))
		args := make([]any, 0, len(batch)*9+1)
		for index, update := range batch {
			serviceCases[index] = "WHEN ? THEN ?"
			args = append(args, update.original.ID, apiService(update.desired))
		}
		for index, update := range batch {
			serviceNameCases[index] = "WHEN ? THEN ?"
			args = append(args, update.original.ID, update.desired.ServiceName)
		}
		for index, update := range batch {
			nameCases[index] = "WHEN ? THEN ?"
			args = append(args, update.original.ID, update.desired.Name)
		}
		for index, update := range batch {
			operationCases[index] = "WHEN ? THEN ?"
			args = append(args, update.original.ID, update.desired.OperationID)
		}
		args = append(args, project)
		for index, update := range batch {
			ids[index] = "?"
			args = append(args, update.original.ID)
		}
		query := "UPDATE " + tables.quote(tables.API) + " SET service=CASE id " + strings.Join(serviceCases, " ") + " END," +
			"service_name=CASE id " + strings.Join(serviceNameCases, " ") + " END," +
			"name=CASE id " + strings.Join(nameCases, " ") + " END," +
			"operation_id=CASE id " + strings.Join(operationCases, " ") + " END,status=1 WHERE project=? AND id IN (" + strings.Join(ids, ",") + ")"
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("update APIs: %w", err)
		}
	}
	return nil
}

func disableAPIBatches(ctx context.Context, tx *sql.Tx, tables Tables, project string, disabled []ExistingAPI, requested int) error {
	batchSize := sqlBatchSize(requested, 1, 1)
	for start := 0; start < len(disabled); start += batchSize {
		end := min(start+batchSize, len(disabled))
		placeholders := make([]string, end-start)
		args := make([]any, 0, end-start+1)
		args = append(args, project)
		for index, item := range disabled[start:end] {
			placeholders[index] = "?"
			args = append(args, item.ID)
		}
		query := "UPDATE " + tables.quote(tables.API) + " SET status=0 WHERE project=? AND id IN (" + strings.Join(placeholders, ",") + ")"
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("disable removed APIs: %w", err)
		}
	}
	return nil
}

func loadProjectAPIIDs(ctx context.Context, tx *sql.Tx, tables Tables, project string) (map[string]int64, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id,method,path FROM "+tables.quote(tables.API)+" WHERE project=?", project)
	if err != nil {
		return nil, fmt.Errorf("load API IDs after sync: %w", err)
	}
	apiIDs := make(map[string]int64)
	for rows.Next() {
		var id int64
		var method, path string
		if err := rows.Scan(&id, &method, &path); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan API ID after sync: %w", err)
		}
		apiIDs[apiKey(method, path)] = id
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("load API IDs after sync: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close API IDs after sync: %w", err)
	}
	return apiIDs, nil
}

func insertBodyBatches(ctx context.Context, tx *sql.Tx, tables Tables, apiIDs map[string]int64, fields []openapi.BodyField, requested int) error {
	type bodyInsert struct {
		apiID int64
		field openapi.BodyField
	}
	inserts := make([]bodyInsert, 0, len(fields))
	for _, field := range fields {
		apiID, found := apiIDs[canonicalOperationKey(field.OperationKey)]
		if !found {
			return fmt.Errorf("resolve API ID for planned body insert %s/%s", field.OperationKey, field.Key)
		}
		inserts = append(inserts, bodyInsert{apiID: apiID, field: field})
	}

	batchSize := sqlBatchSize(requested, 4, 0)
	for start := 0; start < len(inserts); start += batchSize {
		end := min(start+batchSize, len(inserts))
		placeholders := make([]string, end-start)
		args := make([]any, 0, (end-start)*4)
		for index, insert := range inserts[start:end] {
			placeholders[index] = "(?,?,?,?)"
			args = append(args, insert.apiID, insert.field.Key, insert.field.Type, insert.field.Remark)
		}
		query := "INSERT INTO " + tables.quote(tables.Body) + " (api_id,kkey,type,remark) VALUES " + strings.Join(placeholders, ",")
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("insert API body fields: %w", err)
		}
	}
	return nil
}

func updateBodyBatches(ctx context.Context, tx *sql.Tx, tables Tables, project string, updates []bodyUpdate, requested int) error {
	batchSize := sqlBatchSize(requested, 5, 1)
	for start := 0; start < len(updates); start += batchSize {
		end := min(start+batchSize, len(updates))
		batch := updates[start:end]
		typeCases := make([]string, len(batch))
		remarkCases := make([]string, len(batch))
		ids := make([]string, len(batch))
		args := make([]any, 0, len(batch)*5+1)
		for index, update := range batch {
			typeCases[index] = "WHEN ? THEN ?"
			args = append(args, update.original.ID, update.desired.Type)
		}
		for index, update := range batch {
			remarkCases[index] = "WHEN ? THEN ?"
			args = append(args, update.original.ID, update.desired.Remark)
		}
		for index, update := range batch {
			ids[index] = "?"
			args = append(args, update.original.ID)
		}
		args = append(args, project)
		query := "UPDATE " + tables.quote(tables.Body) + " SET type=CASE id " + strings.Join(typeCases, " ") + " END," +
			"remark=CASE id " + strings.Join(remarkCases, " ") + " END WHERE id IN (" + strings.Join(ids, ",") + ")" +
			" AND api_id IN (SELECT id FROM " + tables.quote(tables.API) + " WHERE project=?)"
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("update API body fields: %w", err)
		}
	}
	return nil
}

func deleteBodyBatches(ctx context.Context, tx *sql.Tx, tables Tables, project string, deleted []ExistingBody, requested int) error {
	batchSize := sqlBatchSize(requested, 1, 1)
	for start := 0; start < len(deleted); start += batchSize {
		end := min(start+batchSize, len(deleted))
		placeholders := make([]string, end-start)
		args := make([]any, 0, end-start+1)
		for index, item := range deleted[start:end] {
			placeholders[index] = "?"
			args = append(args, item.ID)
		}
		args = append(args, project)
		query := "DELETE FROM " + tables.quote(tables.Body) + " WHERE id IN (" + strings.Join(placeholders, ",") + ")" +
			" AND api_id IN (SELECT id FROM " + tables.quote(tables.API) + " WHERE project=?)"
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("delete stale API body fields: %w", err)
		}
	}
	return nil
}

func sqlBatchSize(requested, placeholdersPerRow, fixedPlaceholders int) int {
	maximum := (maxSQLPlaceholders - fixedPlaceholders) / placeholdersPerRow
	if requested < maximum {
		return requested
	}
	return maximum
}

func apiService(api openapi.API) string {
	if api.Service != "" {
		return api.Service
	}
	return api.ServiceName
}

func apiKey(method, path string) string {
	return strings.ToUpper(method) + ":" + path
}

func canonicalOperationKey(key string) string {
	method, path, found := strings.Cut(key, ":")
	if !found {
		return key
	}
	return apiKey(method, path)
}

func bodyKey(operationKey, key string) string {
	return canonicalOperationKey(operationKey) + "\x00" + key
}
