package dbops

import (
	"fmt"
	"strings"

	"github.com/bitdlv/tool/internal/mysqlutil"
)

type TableRef struct {
	Database string
	Table    string
}

func (r TableRef) String() string { return r.Database + "." + r.Table }

type Mapping struct {
	Source TableRef
	Target TableRef
}

func ParseTableRef(value string) (TableRef, error) {
	parts := strings.Split(value, ".")
	if len(parts) != 2 {
		return TableRef{}, fmt.Errorf("table reference must be database.table: %q", value)
	}
	ref := TableRef{Database: strings.TrimSpace(parts[0]), Table: strings.TrimSpace(parts[1])}
	if err := mysqlutil.ValidateIdentifier(ref.Database); err != nil {
		return TableRef{}, err
	}
	if err := mysqlutil.ValidateIdentifier(ref.Table); err != nil {
		return TableRef{}, err
	}
	return ref, nil
}

func ParseMapping(value string) (Mapping, error) {
	parts := strings.Split(value, ":")
	if len(parts) != 2 {
		return Mapping{}, fmt.Errorf("mapping must be source_db.source_table:target_db.target_table: %q", value)
	}
	source, err := ParseTableRef(parts[0])
	if err != nil {
		return Mapping{}, fmt.Errorf("source: %w", err)
	}
	target, err := ParseTableRef(parts[1])
	if err != nil {
		return Mapping{}, fmt.Errorf("target: %w", err)
	}
	return Mapping{Source: source, Target: target}, nil
}

func tableKey(ref TableRef) string {
	return strings.ToLower(ref.Database) + "." + strings.ToLower(ref.Table)
}

// ValidateMappings rejects ambiguous sets before any server is contacted. A
// table may appear only once and may not be both an input and an output; this
// excludes duplicates, fan-in/fan-out, chains, and swaps.
func ValidateMappings(mappings []Mapping) error {
	sources := make(map[string]int, len(mappings))
	targets := make(map[string]int, len(mappings))
	for index, mapping := range mappings {
		source := tableKey(mapping.Source)
		target := tableKey(mapping.Target)
		if previous, exists := sources[source]; exists {
			return fmt.Errorf("mapping %d duplicates source from mapping %d: %s", index+1, previous+1, mapping.Source)
		}
		if previous, exists := targets[target]; exists {
			return fmt.Errorf("mapping %d duplicates target from mapping %d: %s", index+1, previous+1, mapping.Target)
		}
		sources[source] = index
		targets[target] = index
	}
	for key, sourceIndex := range sources {
		if targetIndex, exists := targets[key]; exists {
			return fmt.Errorf("mappings overlap: source in mapping %d is also target in mapping %d", sourceIndex+1, targetIndex+1)
		}
	}
	return nil
}
