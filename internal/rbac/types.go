package rbac

import (
	"fmt"

	"github.com/bitdlv/tool/internal/mysqlutil"
	"github.com/bitdlv/tool/internal/openapi"
)

type Tables struct {
	API     string
	Body    string
	Roles   string
	RoleAPI string
}

func DefaultTables() Tables {
	return Tables{API: "sys_api", Body: "sys_api_body", Roles: "sys_roles", RoleAPI: "sys_role_api"}
}

func (t Tables) Validate() error {
	for label, value := range map[string]string{"api table": t.API, "body table": t.Body, "roles table": t.Roles, "role-api table": t.RoleAPI} {
		if err := mysqlutil.ValidateIdentifier(value); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
	}
	return nil
}

func (t Tables) quote(value string) string {
	quoted, _ := mysqlutil.QuoteIdentifier(value)
	return quoted
}

type ExistingAPI struct {
	ID          int64  `json:"id"`
	Project     string `json:"project"`
	Service     string `json:"service"`
	ServiceName string `json:"service_name"`
	Name        string `json:"name"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	OperationID string `json:"operation_id"`
	Status      int    `json:"status"`
}

type ExistingBody struct {
	ID           int64  `json:"id"`
	APIID        int64  `json:"api_id"`
	OperationKey string `json:"operation_key"`
	Key          string `json:"kkey"`
	Type         string `json:"type"`
	Remark       string `json:"remark"`
}

type SyncPlan struct {
	Insert        []string            `json:"insert"`
	Update        []ExistingAPI       `json:"update_original_rows"`
	Disable       []ExistingAPI       `json:"disable_original_rows"`
	Unchanged     int                 `json:"unchanged"`
	BodyInsert    []openapi.BodyField `json:"body_insert"`
	BodyUpdate    []ExistingBody      `json:"body_update_original_rows"`
	BodyDelete    []ExistingBody      `json:"body_delete_original_rows"`
	BodyUnchanged int                 `json:"body_unchanged"`
}

type BindPlan struct {
	Project      string  `json:"project"`
	RoleID       int64   `json:"role_id"`
	RoleCode     string  `json:"role_code"`
	APIIDs       []int64 `json:"api_ids"`
	AlreadyBound int     `json:"already_bound"`
}
