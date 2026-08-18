package mysqlutil

import (
	"context"
	"strings"
	"testing"
)

func TestOpenDSN_ParseFailureLeaksNoDSNComponent(t *testing.T) {
	const dsn = "secret-user:secret-password@secret-network(secret-host:3306/secret-database?attribute=secret-query-value"
	assertSafeDSNError(t, dsn)
}

func TestOpenDSN_LegacyStrictParameterDoesNotPanicOrLeak(t *testing.T) {
	const dsn = "secret-user:secret-password@tcp(secret-host:3306)/secret-database?strict=true&attribute=secret-query-value"
	assertSafeDSNError(t, dsn)
}

func TestOpenDSN_ConnectFailureLeaksNoDSNComponent(t *testing.T) {
	const dsn = "secret-user:secret-password@unix(/tmp/secret-host.sock)/secret-database?connectionAttributes=trace%3Asecret-query-value&timeout=10ms"
	assertSafeDSNError(t, dsn)
}

func assertSafeDSNError(t *testing.T, dsn string) {
	t.Helper()
	defer func() {
		if recovered := recover(); recovered != nil {
			t.Fatalf("OpenDSN panicked: %v", recovered)
		}
	}()
	_, err := OpenDSN(context.Background(), "yaml-profile", dsn)
	if err == nil {
		t.Fatal("expected DSN error")
	}
	if !strings.Contains(err.Error(), `database "yaml-profile"`) {
		t.Fatalf("error does not identify YAML database profile: %v", err)
	}
	for _, secret := range []string{
		"secret-user",
		"secret-password",
		"secret-network",
		"secret-host",
		"secret-database",
		"secret-query-value",
	} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked DSN component %q: %v", secret, err)
		}
	}
}
