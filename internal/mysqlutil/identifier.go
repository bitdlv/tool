package mysqlutil

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

func ValidateIdentifier(value string) error {
	if value == "" || !utf8.ValidString(value) {
		return fmt.Errorf("invalid empty or non-UTF-8 MySQL identifier")
	}
	if utf8.RuneCountInString(value) > 64 {
		return fmt.Errorf("MySQL identifier is longer than 64 characters")
	}
	for _, r := range value {
		if r == 0 || unicode.IsControl(r) {
			return fmt.Errorf("MySQL identifier contains a NUL or control character")
		}
	}
	return nil
}

func QuoteIdentifier(value string) (string, error) {
	if err := ValidateIdentifier(value); err != nil {
		return "", err
	}
	return "`" + strings.ReplaceAll(value, "`", "``") + "`", nil
}

func QuoteTable(database, table string) (string, error) {
	db, err := QuoteIdentifier(database)
	if err != nil {
		return "", err
	}
	tbl, err := QuoteIdentifier(table)
	if err != nil {
		return "", err
	}
	return db + "." + tbl, nil
}
