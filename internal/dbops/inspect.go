package dbops

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/bitdlv/tool/internal/mysqlutil"
)

type TableState struct {
	Ref    TableRef
	Exists bool
	Rows   int64
}

func ServerIdentity(ctx context.Context, db *sql.DB) (string, error) {
	var identity string
	if err := db.QueryRowContext(ctx, "SELECT @@server_uuid").Scan(&identity); err != nil {
		return "", fmt.Errorf("read MySQL server identity: %w", err)
	}
	if identity == "" {
		return "", fmt.Errorf("MySQL server identity is empty")
	}
	return identity, nil
}

func ValidateDistinctLiveTables(sourceIdentity, targetIdentity string, mappings []Mapping) error {
	if !strings.EqualFold(sourceIdentity, targetIdentity) {
		return nil
	}
	for _, mapping := range mappings {
		if strings.EqualFold(mapping.Source.Database, mapping.Target.Database) && strings.EqualFold(mapping.Source.Table, mapping.Target.Table) {
			return fmt.Errorf("source and target are the same table on the live MySQL server: %s", mapping.Source)
		}
	}
	return nil
}

func InspectTable(ctx context.Context, db *sql.DB, ref TableRef) (TableState, error) {
	state := TableState{Ref: ref}
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=? AND table_name=? AND table_type='BASE TABLE'",
		ref.Database, ref.Table,
	).Scan(&state.Exists); err != nil {
		return state, fmt.Errorf("inspect table %s: %w", ref, err)
	}
	if !state.Exists {
		return state, nil
	}
	qualified, err := mysqlutil.QuoteTable(ref.Database, ref.Table)
	if err != nil {
		return state, err
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+qualified).Scan(&state.Rows); err != nil {
		return state, fmt.Errorf("count table %s: %w", ref, err)
	}
	return state, nil
}
