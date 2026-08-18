package rbac

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/bitdlv/tool/internal/openapi"
)

func TestPlanSync_BulkReadAndDiff(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	query := regexp.QuoteMeta("SELECT id,project,service,service_name,name,method,path,operation_id,status FROM `sys_api` WHERE project=?")
	rows := sqlmock.NewRows([]string{"id", "project", "service", "service_name", "name", "method", "path", "operation_id", "status"}).
		AddRow(1, "sample", "User", "Users", "Old name", "GET", "/users", "User_List", 1).
		AddRow(2, "sample", "Old", "Old", "Removed", "DELETE", "/removed", "Old_Delete", 1)
	mock.ExpectQuery(query).WithArgs("sample").WillReturnRows(rows)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT b.id,b.api_id,a.method,a.path,b.kkey,b.type,b.remark FROM `sys_api_body` b JOIN `sys_api` a ON a.id=b.api_id WHERE a.project=?")).
		WithArgs("sample").
		WillReturnRows(sqlmock.NewRows([]string{"id", "api_id", "method", "path", "kkey", "type", "remark"}))
	manifest := openapi.Manifest{APIs: []openapi.API{
		{Method: "GET", Path: "/users", Name: "New name", OperationID: "User_List", Service: "User", ServiceName: "Users"},
		{Method: "POST", Path: "/users", Name: "Create", OperationID: "User_Create", Service: "User", ServiceName: "Users"},
	}}
	plan, err := PlanSync(context.Background(), db, DefaultTables(), "sample", manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Insert) != 1 || len(plan.Update) != 1 || len(plan.Disable) != 1 {
		t.Fatalf("unexpected plan: %#v", plan)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPlanSync_BulkReadsAndDiffsBodyFieldsWithOriginalRows(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT id,project,service,service_name,name,method,path,operation_id,status FROM `sys_api` WHERE project=?")).
		WithArgs("sample").
		WillReturnRows(sqlmock.NewRows([]string{"id", "project", "service", "service_name", "name", "method", "path", "operation_id", "status"}).
			AddRow(1, "sample", "User", "Users", "List", "GET", "/users", "User_List", 1).
			AddRow(2, "sample", "Old", "Old", "Removed", "DELETE", "/removed", "Old_Delete", 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT b.id,b.api_id,a.method,a.path,b.kkey,b.type,b.remark FROM `sys_api_body` b JOIN `sys_api` a ON a.id=b.api_id WHERE a.project=?")).
		WithArgs("sample").
		WillReturnRows(sqlmock.NewRows([]string{"id", "api_id", "method", "path", "kkey", "type", "remark"}).
			AddRow(10, 1, "GET", "/users", "data.id", "string", "old remark").
			AddRow(11, 1, "GET", "/users", "data.name", "string", "name").
			AddRow(12, 1, "GET", "/users", "data.stale", "string", "stale").
			AddRow(13, 2, "DELETE", "/removed", "data.old", "string", "removed API field"))

	manifest := openapi.Manifest{
		APIs: []openapi.API{
			{Method: "GET", Path: "/users", Name: "List", OperationID: "User_List", Service: "User", ServiceName: "Users"},
			{Method: "POST", Path: "/users", Name: "Create", OperationID: "User_Create", Service: "User", ServiceName: "Users"},
		},
		BodyFields: []openapi.BodyField{
			{OperationKey: "GET:/users", Key: "data.id", Type: "int", Remark: "new remark"},
			{OperationKey: "GET:/users", Key: "data.name", Type: "string", Remark: "name"},
			{OperationKey: "POST:/users", Key: "data.created", Type: "bool", Remark: "created"},
		},
	}

	plan, err := PlanSync(context.Background(), db, DefaultTables(), "sample", manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.BodyInsert) != 1 || plan.BodyInsert[0].OperationKey != "POST:/users" {
		t.Fatalf("unexpected body inserts: %#v", plan.BodyInsert)
	}
	if len(plan.BodyUpdate) != 1 || plan.BodyUpdate[0].ID != 10 || plan.BodyUpdate[0].Remark != "old remark" {
		t.Fatalf("body update must preview the original row: %#v", plan.BodyUpdate)
	}
	if len(plan.BodyDelete) != 2 || plan.BodyDelete[0].ID != 12 || plan.BodyDelete[1].ID != 13 {
		t.Fatalf("body deletes must preview sorted original rows: %#v", plan.BodyDelete)
	}
	if plan.BodyUnchanged != 1 {
		t.Fatalf("expected one unchanged body field, got %d", plan.BodyUnchanged)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplySync_BatchesWritesWithoutNPlusOne(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	manifest := openapi.Manifest{
		APIs: []openapi.API{
			{Method: "GET", Path: "/users", Name: "List new", OperationID: "User_List", Service: "User", ServiceName: "Users"},
			{Method: "POST", Path: "/users", Name: "Create", OperationID: "User_Create", Service: "User", ServiceName: "Users"},
			{Method: "PATCH", Path: "/users", Name: "Unchanged", OperationID: "User_Patch", Service: "User", ServiceName: "Users"},
		},
		BodyFields: []openapi.BodyField{
			{OperationKey: "GET:/users", Key: "data.id", Type: "int", Remark: "identifier"},
			{OperationKey: "POST:/users", Key: "data.created", Type: "bool", Remark: "created"},
			{OperationKey: "PATCH:/users", Key: "data.unchanged", Type: "string", Remark: "unchanged"},
		},
	}
	plan := SyncPlan{
		Insert:     []string{"POST:/users"},
		Update:     []ExistingAPI{{ID: 1, Project: "sample", Method: "GET", Path: "/users", Name: "List old"}},
		Disable:    []ExistingAPI{{ID: 9, Project: "sample", Method: "DELETE", Path: "/removed"}},
		BodyInsert: []openapi.BodyField{{OperationKey: "POST:/users", Key: "data.created", Type: "bool", Remark: "created"}},
		BodyUpdate: []ExistingBody{{ID: 10, APIID: 1, OperationKey: "GET:/users", Key: "data.id", Type: "string", Remark: "old"}},
		BodyDelete: []ExistingBody{{ID: 11, APIID: 1, OperationKey: "GET:/users", Key: "data.stale", Type: "string", Remark: "stale"}},
	}
	expectSyncUniqueConstraints(mock, true)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `sys_api`").
		WithArgs("sample", "User", "Users", "Create", "POST", "/users", "User_Create").
		WillReturnResult(sqlmock.NewResult(2, 1))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sys_api` SET service=CASE id WHEN ? THEN ? END,service_name=CASE id WHEN ? THEN ? END,name=CASE id WHEN ? THEN ? END,operation_id=CASE id WHEN ? THEN ? END,status=1 WHERE project=? AND id IN (?)")).
		WithArgs(int64(1), "User", int64(1), "Users", int64(1), "List new", int64(1), "User_List", "sample", int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sys_api` SET status=0 WHERE project=? AND id IN (?)")).WithArgs("sample", int64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id,method,path FROM `sys_api` WHERE project=?")).WithArgs("sample").
		WillReturnRows(sqlmock.NewRows([]string{"id", "method", "path"}).AddRow(1, "GET", "/users").AddRow(2, "POST", "/users").AddRow(3, "PATCH", "/users"))
	mock.ExpectExec("INSERT INTO `sys_api_body`").WithArgs(int64(2), "data.created", "bool", "created").WillReturnResult(sqlmock.NewResult(20, 1))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sys_api_body` SET type=CASE id WHEN ? THEN ? END,remark=CASE id WHEN ? THEN ? END WHERE id IN (?) AND api_id IN (SELECT id FROM `sys_api` WHERE project=?)")).
		WithArgs(int64(10), "int", int64(10), "identifier", int64(10), "sample").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `sys_api_body` WHERE id IN (?) AND api_id IN (SELECT id FROM `sys_api` WHERE project=?)")).
		WithArgs(int64(11), "sample").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := ApplySync(context.Background(), db, DefaultTables(), "sample", manifest, plan, 100); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplySync_BatchesDisablesAndBodyDeletes(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	plan := SyncPlan{
		Disable:    []ExistingAPI{{ID: 8}, {ID: 9}},
		BodyDelete: []ExistingBody{{ID: 18, APIID: 8}, {ID: 19, APIID: 9}},
	}
	expectSyncUniqueConstraints(mock, true)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sys_api` SET status=0 WHERE project=? AND id IN (?)")).WithArgs("sample", int64(8)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sys_api` SET status=0 WHERE project=? AND id IN (?)")).WithArgs("sample", int64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `sys_api_body` WHERE id IN (?) AND api_id IN (SELECT id FROM `sys_api` WHERE project=?)")).WithArgs(int64(18), "sample").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `sys_api_body` WHERE id IN (?) AND api_id IN (SELECT id FROM `sys_api` WHERE project=?)")).WithArgs(int64(19), "sample").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := ApplySync(context.Background(), db, DefaultTables(), "sample", openapi.Manifest{}, plan, 1); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplySync_RequiresActualUniqueConstraintsBeforeTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	expectSyncUniqueConstraints(mock, false)
	err = ApplySync(context.Background(), db, DefaultTables(), "sample", openapi.Manifest{}, SyncPlan{}, 100)
	if err == nil || !strings.Contains(err.Error(), "unique constraint") || !strings.Contains(err.Error(), "sys_api_body(api_id,kkey)") {
		t.Fatalf("expected missing unique constraint error, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSQLBatchSize_CapsPlaceholdersBelowMySQLLimit(t *testing.T) {
	rows := sqlBatchSize(100000, 9, 1)
	if rows <= 0 || rows > 100000 || rows*9+1 >= 65535 {
		t.Fatalf("unsafe capped batch size: %d", rows)
	}
}

func expectSyncUniqueConstraints(mock sqlmock.Sqlmock, includeBody bool) {
	rows := sqlmock.NewRows([]string{"table_name", "index_name", "column_name", "seq_in_index"}).
		AddRow("sys_api", "uq_sys_api_project_method_path", "project", 1).
		AddRow("sys_api", "uq_sys_api_project_method_path", "method", 2).
		AddRow("sys_api", "uq_sys_api_project_method_path", "path", 3)
	if includeBody {
		rows.AddRow("sys_api_body", "uq_sys_api_body_api_key", "api_id", 1).
			AddRow("sys_api_body", "uq_sys_api_body_api_key", "kkey", 2)
	}
	mock.ExpectQuery(regexp.QuoteMeta("SELECT table_name,index_name,column_name,seq_in_index FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name IN (?,?) AND non_unique=0 ORDER BY table_name,index_name,seq_in_index")).
		WithArgs("sys_api", "sys_api_body").
		WillReturnRows(rows)
}

func TestPlanBindRole_UsesThreeBulkQueries(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM `sys_roles` WHERE code=?")).WithArgs("admin").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM `sys_api` WHERE project=? AND status=1")).WithArgs("sample").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1).AddRow(2))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT api_id FROM `sys_role_api` WHERE role_id=? AND enable=1")).WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"api_id"}).AddRow(1))
	plan, err := PlanBindRole(context.Background(), db, DefaultTables(), "sample", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Project != "sample" || plan.RoleCode != "admin" || plan.RoleID != 7 || len(plan.APIIDs) != 1 || plan.APIIDs[0] != 2 || plan.AlreadyBound != 1 {
		t.Fatalf("unexpected plan: %#v", plan)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPlanSync_RejectsValuesBeyondMigrationLimitsBeforeQuery(t *testing.T) {
	tests := []struct {
		name    string
		project string
		change  func(*openapi.Manifest)
		want    string
	}{
		{name: "project", project: strings.Repeat("p", 129), want: "project"},
		{name: "service", project: "sample", change: func(m *openapi.Manifest) { m.APIs[0].Service = strings.Repeat("s", 192) }, want: "service"},
		{name: "service fallback", project: "sample", change: func(m *openapi.Manifest) { m.APIs[0].Service = ""; m.APIs[0].ServiceName = strings.Repeat("s", 192) }, want: "service"},
		{name: "service name", project: "sample", change: func(m *openapi.Manifest) { m.APIs[0].ServiceName = strings.Repeat("s", 256) }, want: "service_name"},
		{name: "name", project: "sample", change: func(m *openapi.Manifest) { m.APIs[0].Name = strings.Repeat("n", 256) }, want: "name"},
		{name: "method", project: "sample", change: func(m *openapi.Manifest) { m.APIs[0].Method = strings.Repeat("m", 17) }, want: "method"},
		{name: "path", project: "sample", change: func(m *openapi.Manifest) { m.APIs[0].Path = strings.Repeat("p", 513) }, want: "path"},
		{name: "operation ID", project: "sample", change: func(m *openapi.Manifest) { m.APIs[0].OperationID = strings.Repeat("o", 256) }, want: "operation_id"},
		{name: "body key", project: "sample", change: func(m *openapi.Manifest) { m.BodyFields[0].Key = strings.Repeat("k", 701) }, want: "body field key"},
		{name: "body type", project: "sample", change: func(m *openapi.Manifest) { m.BodyFields[0].Type = strings.Repeat("t", 33) }, want: "body field type"},
		{name: "remark bytes", project: "sample", change: func(m *openapi.Manifest) { m.BodyFields[0].Remark = strings.Repeat("界", 21846) }, want: "remark"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			manifest := validSyncManifest()
			if test.change != nil {
				test.change(&manifest)
			}
			_, err = PlanSync(context.Background(), db, DefaultTables(), test.project, manifest)
			if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "must not exceed") {
				t.Fatalf("expected %q limit error, got %v", test.want, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPlanSync_RejectsNonASCIIMethodBeforeQuery(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	manifest := validSyncManifest()
	manifest.APIs[0].Method = "读取"

	_, err = PlanSync(context.Background(), db, DefaultTables(), "sample", manifest)
	if err == nil || !strings.Contains(err.Error(), "method") || !strings.Contains(err.Error(), "ASCII") {
		t.Fatalf("expected ASCII method error, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPlanBindRole_RejectsRoleCodeBeyondMigrationLimitBeforeQuery(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, err = PlanBindRole(context.Background(), db, DefaultTables(), "sample", strings.Repeat("r", 129))
	if err == nil || !strings.Contains(err.Error(), "role code") || !strings.Contains(err.Error(), "must not exceed") {
		t.Fatalf("expected role-code limit error, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyBindRole_ConditionallyBindsAndVerifiesBatch(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	plan := BindPlan{Project: "sample", RoleID: 7, RoleCode: "admin", APIIDs: []int64{1, 2}}
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sys_role_api` (role_id,api_id,enable) SELECT r.id,a.id,1 FROM `sys_roles` r JOIN `sys_api` a ON a.id IN (?) WHERE r.id=? AND r.code=? AND a.project=? AND a.status=1 ON DUPLICATE KEY UPDATE enable=1")).
		WithArgs(int64(1), int64(7), "admin", "sample").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM `sys_role_api` ra JOIN `sys_roles` r ON r.id=ra.role_id JOIN `sys_api` a ON a.id=ra.api_id WHERE ra.role_id=? AND r.code=? AND a.project=? AND a.status=1 AND ra.enable=1 AND ra.api_id IN (?)")).
		WithArgs(int64(7), "admin", "sample", int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sys_role_api` (role_id,api_id,enable) SELECT r.id,a.id,1 FROM `sys_roles` r JOIN `sys_api` a ON a.id IN (?) WHERE r.id=? AND r.code=? AND a.project=? AND a.status=1 ON DUPLICATE KEY UPDATE enable=1")).
		WithArgs(int64(2), int64(7), "admin", "sample").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM `sys_role_api` ra JOIN `sys_roles` r ON r.id=ra.role_id JOIN `sys_api` a ON a.id=ra.api_id WHERE ra.role_id=? AND r.code=? AND a.project=? AND a.status=1 AND ra.enable=1 AND ra.api_id IN (?)")).
		WithArgs(int64(7), "admin", "sample", int64(2)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectCommit()

	if err := ApplyBindRole(context.Background(), db, DefaultTables(), plan, 1); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyBindRole_RollsBackWhenPlannedAPIIsStale(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	plan := BindPlan{Project: "sample", RoleID: 7, RoleCode: "admin", APIIDs: []int64{1, 2}}
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sys_role_api` (role_id,api_id,enable) SELECT r.id,a.id,1 FROM `sys_roles` r JOIN `sys_api` a ON a.id IN (?,?) WHERE r.id=? AND r.code=? AND a.project=? AND a.status=1 ON DUPLICATE KEY UPDATE enable=1")).
		WithArgs(int64(1), int64(2), int64(7), "admin", "sample").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM `sys_role_api` ra JOIN `sys_roles` r ON r.id=ra.role_id JOIN `sys_api` a ON a.id=ra.api_id WHERE ra.role_id=? AND r.code=? AND a.project=? AND a.status=1 AND ra.enable=1 AND ra.api_id IN (?,?)")).
		WithArgs(int64(7), "admin", "sample", int64(1), int64(2)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectRollback()

	err = ApplyBindRole(context.Background(), db, DefaultTables(), plan, 100)
	if err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("expected stale-plan error, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBindRoleBatchSize_CapsPlaceholdersBelowMySQLLimit(t *testing.T) {
	rows := bindRoleBatchSize(100000)
	if rows <= 0 || rows > 100000 || rows+3 >= 65535 {
		t.Fatalf("unsafe capped bind-role batch size: %d", rows)
	}
}

func TestPlanSync_ReportsAPIRowsError(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	iterationErr := errors.New("API rows failed")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id,project,service,service_name,name,method,path,operation_id,status FROM `sys_api` WHERE project=?")).
		WithArgs("sample").
		WillReturnRows(sqlmock.NewRows([]string{"id", "project", "service", "service_name", "name", "method", "path", "operation_id", "status"}).
			AddRow(1, "sample", "User", "Users", "List", "GET", "/users", "User_List", 1).
			RowError(0, iterationErr))

	_, err = PlanSync(context.Background(), db, DefaultTables(), "sample", validSyncManifest())
	if !errors.Is(err, iterationErr) {
		t.Fatalf("expected API rows error, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPlanSync_ReportsBodyRowsError(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	iterationErr := errors.New("body rows failed")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id,project,service,service_name,name,method,path,operation_id,status FROM `sys_api` WHERE project=?")).
		WithArgs("sample").
		WillReturnRows(sqlmock.NewRows([]string{"id", "project", "service", "service_name", "name", "method", "path", "operation_id", "status"}))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT b.id,b.api_id,a.method,a.path,b.kkey,b.type,b.remark FROM `sys_api_body` b JOIN `sys_api` a ON a.id=b.api_id WHERE a.project=?")).
		WithArgs("sample").
		WillReturnRows(sqlmock.NewRows([]string{"id", "api_id", "method", "path", "kkey", "type", "remark"}).
			AddRow(10, 1, "GET", "/users", "data.id", "string", "remark").
			RowError(0, iterationErr))

	_, err = PlanSync(context.Background(), db, DefaultTables(), "sample", validSyncManifest())
	if !errors.Is(err, iterationErr) {
		t.Fatalf("expected body rows error, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplySync_ReportsLoadProjectAPIIDRowsError(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	iterationErr := errors.New("API ID rows failed")
	manifest := validSyncManifest()
	plan := SyncPlan{BodyInsert: append([]openapi.BodyField(nil), manifest.BodyFields...)}
	expectSyncUniqueConstraints(mock, true)
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id,method,path FROM `sys_api` WHERE project=?")).
		WithArgs("sample").
		WillReturnRows(sqlmock.NewRows([]string{"id", "method", "path"}).
			AddRow(1, "GET", "/users").
			RowError(0, iterationErr))
	mock.ExpectRollback()

	err = ApplySync(context.Background(), db, DefaultTables(), "sample", manifest, plan, 100)
	if !errors.Is(err, iterationErr) {
		t.Fatalf("expected API ID rows error, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPlanBindRole_ReportsListRowsErrors(t *testing.T) {
	tests := []struct {
		name   string
		expect func(sqlmock.Sqlmock, error)
	}{
		{
			name: "project APIs",
			expect: func(mock sqlmock.Sqlmock, iterationErr error) {
				mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM `sys_roles` WHERE code=?")).WithArgs("admin").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
				mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM `sys_api` WHERE project=? AND status=1")).WithArgs("sample").
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1).RowError(0, iterationErr))
			},
		},
		{
			name: "existing bindings",
			expect: func(mock sqlmock.Sqlmock, iterationErr error) {
				mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM `sys_roles` WHERE code=?")).WithArgs("admin").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
				mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM `sys_api` WHERE project=? AND status=1")).WithArgs("sample").
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
				mock.ExpectQuery(regexp.QuoteMeta("SELECT api_id FROM `sys_role_api` WHERE role_id=? AND enable=1")).WithArgs(int64(7)).
					WillReturnRows(sqlmock.NewRows([]string{"api_id"}).AddRow(1).RowError(0, iterationErr))
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()

			iterationErr := errors.New(test.name + " rows failed")
			test.expect(mock, iterationErr)
			_, err = PlanBindRole(context.Background(), db, DefaultTables(), "sample", "admin")
			if !errors.Is(err, iterationErr) {
				t.Fatalf("expected rows error, got %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func validSyncManifest() openapi.Manifest {
	return openapi.Manifest{
		APIs: []openapi.API{{
			Method: "GET", Path: "/users", Name: "List", OperationID: "User_List", Service: "User", ServiceName: "Users",
		}},
		BodyFields: []openapi.BodyField{{
			OperationKey: "GET:/users", Key: "data.id", Type: "int", Remark: "identifier",
		}},
	}
}
