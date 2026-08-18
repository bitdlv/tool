package mysqlutil

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	mysql "github.com/go-sql-driver/mysql"
)

func OpenDSN(ctx context.Context, name, dsn string) (*sql.DB, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("database name is required")
	}
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, fmt.Errorf("database %q has an empty DSN", name)
	}
	config, err := parseDSN(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse MySQL DSN for database %q", name)
	}
	// Backups contain schema text. Disabling multi-statements at the driver
	// boundary ensures one ExecContext can never execute appended statements.
	config.MultiStatements = false
	db, err := sql.Open("mysql", config.FormatDSN())
	if err != nil {
		return nil, fmt.Errorf("open MySQL database %q", name)
	}
	db.SetConnMaxLifetime(3 * time.Minute)
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect MySQL database %q", name)
	}
	return db, nil
}

func parseDSN(dsn string) (config *mysql.Config, err error) {
	defer func() {
		if recover() != nil {
			config = nil
			err = fmt.Errorf("invalid MySQL DSN")
		}
	}()
	return mysql.ParseDSN(dsn)
}
