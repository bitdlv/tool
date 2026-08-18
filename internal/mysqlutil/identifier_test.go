package mysqlutil

import (
	"strings"
	"testing"
)

func TestQuoteTable_Valid(t *testing.T) {
	got, err := QuoteTable("sample_db", "order_items")
	if err != nil {
		t.Fatal(err)
	}
	if got != "`sample_db`.`order_items`" {
		t.Fatalf("unexpected quoted table: %s", got)
	}
}

func TestQuoteIdentifier_SafelyQuotesSupportedNames(t *testing.T) {
	tests := map[string]string{
		"db.table":  "`db.table`",
		"name`drop": "`name``drop`",
		"a b":       "`a b`",
		"表":         "`表`",
	}
	for value, want := range tests {
		t.Run(value, func(t *testing.T) {
			got, err := QuoteIdentifier(value)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("QuoteIdentifier(%q) = %q, want %q", value, got, want)
			}
		})
	}
}

func TestQuoteIdentifier_RejectsEmptyControlAndOverlengthNames(t *testing.T) {
	cases := []string{"", "line\nbreak", "nul\x00byte", strings.Repeat("a", 65)}
	for _, value := range cases {
		if _, err := QuoteIdentifier(value); err == nil {
			t.Fatalf("expected %q to be rejected", value)
		}
	}
}
