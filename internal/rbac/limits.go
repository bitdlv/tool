package rbac

import (
	"fmt"
	"unicode/utf8"

	"github.com/bitdlv/tool/internal/openapi"
)

const (
	maxProjectCharacters     = 128
	maxServiceCharacters     = 191
	maxServiceNameCharacters = 255
	maxAPINameCharacters     = 255
	maxMethodCharacters      = 16
	maxPathCharacters        = 512
	maxOperationIDCharacters = 255
	maxBodyKeyCharacters     = 700
	maxBodyTypeCharacters    = 32
	maxBodyRemarkBytes       = 65535
	maxRoleCodeCharacters    = 128
)

func validateSyncInput(project string, manifest openapi.Manifest) error {
	if err := validateVarchar("project", project, maxProjectCharacters); err != nil {
		return err
	}
	for index, api := range manifest.APIs {
		fields := []struct {
			name  string
			value string
			limit int
		}{
			{name: "service", value: apiService(api), limit: maxServiceCharacters},
			{name: "service_name", value: api.ServiceName, limit: maxServiceNameCharacters},
			{name: "name", value: api.Name, limit: maxAPINameCharacters},
			{name: "method", value: api.Method, limit: maxMethodCharacters},
			{name: "path", value: api.Path, limit: maxPathCharacters},
			{name: "operation_id", value: api.OperationID, limit: maxOperationIDCharacters},
		}
		for _, field := range fields {
			if err := validateVarchar(fmt.Sprintf("API[%d] %s", index, field.name), field.value, field.limit); err != nil {
				return err
			}
		}
		if !isASCII(api.Method) {
			return fmt.Errorf("API[%d] method must contain ASCII characters only", index)
		}
	}
	for index, field := range manifest.BodyFields {
		if err := validateVarchar(fmt.Sprintf("body field key[%d]", index), field.Key, maxBodyKeyCharacters); err != nil {
			return err
		}
		if err := validateVarchar(fmt.Sprintf("body field type[%d]", index), field.Type, maxBodyTypeCharacters); err != nil {
			return err
		}
		if !utf8.ValidString(field.Remark) {
			return fmt.Errorf("body field remark[%d] must be valid UTF-8", index)
		}
		if len(field.Remark) > maxBodyRemarkBytes {
			return fmt.Errorf("body field remark[%d] must not exceed %d UTF-8 bytes, got %d", index, maxBodyRemarkBytes, len(field.Remark))
		}
	}
	return nil
}

func validateRoleInput(project, roleCode string) error {
	if err := validateVarchar("project", project, maxProjectCharacters); err != nil {
		return err
	}
	return validateVarchar("role code", roleCode, maxRoleCodeCharacters)
}

func validateVarchar(label, value string, limit int) error {
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s must be valid UTF-8", label)
	}
	characters := utf8.RuneCountInString(value)
	if characters > limit {
		return fmt.Errorf("%s must not exceed %d characters, got %d", label, limit, characters)
	}
	return nil
}

func isASCII(value string) bool {
	for index := 0; index < len(value); index++ {
		if value[index] > 0x7f {
			return false
		}
	}
	return true
}
