package dbops

import "testing"

func TestParseMapping_Valid(t *testing.T) {
	mapping, err := ParseMapping("source_db.users:target_db.accounts")
	if err != nil {
		t.Fatal(err)
	}
	if mapping.Source.String() != "source_db.users" || mapping.Target.String() != "target_db.accounts" {
		t.Fatalf("unexpected mapping: %#v", mapping)
	}
}

func TestParseMapping_Invalid(t *testing.T) {
	for _, value := range []string{"users", "a.b", "a.b:c", "a.b:c.d:e.f", "a.bad\x00name:c.d"} {
		t.Run(value, func(t *testing.T) {
			if _, err := ParseMapping(value); err == nil {
				t.Fatalf("expected %q to fail", value)
			}
		})
	}
}
