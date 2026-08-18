package cli

import (
	"bytes"
	"go/format"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRootHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := Execute(&stdout, &stderr, []string{"--help"}); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"gateway", "db", "openapi"} {
		if !strings.Contains(stdout.String(), command) {
			t.Fatalf("help does not mention %s: %s", command, stdout.String())
		}
	}
}

func TestDBMigrateRejectsInvalidMappingBeforeConnecting(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := Execute(&stdout, &stderr, []string{"db", "migrate", "invalid"})
	if err == nil || !strings.Contains(err.Error(), "mapping must be") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRootHelpDocumentsFixedYAMLConfig(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := Execute(&stdout, &stderr, []string{"--help"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "--config") || !strings.Contains(stdout.String(), "resources/tool.yaml") {
		t.Fatalf("root help does not document the fixed YAML config: %s", stdout.String())
	}
}

func TestDatabaseCommandsUseNamedYAMLDatabasesNotEnvironmentVariables(t *testing.T) {
	tests := []struct {
		args      []string
		wantFlags []string
	}{
		{args: []string{"db", "migrate", "--help"}, wantFlags: []string{"--source-db", "--target-db"}},
		{args: []string{"db", "restore", "--help"}, wantFlags: []string{"--database"}},
		{args: []string{"openapi", "sync", "--help"}, wantFlags: []string{"--database"}},
		{args: []string{"openapi", "bind-role", "--help"}, wantFlags: []string{"--database"}},
	}
	for _, test := range tests {
		var stdout, stderr bytes.Buffer
		if err := Execute(&stdout, &stderr, test.args); err != nil {
			t.Fatalf("%v: %v", test.args, err)
		}
		for _, flag := range test.wantFlags {
			if !strings.Contains(stdout.String(), flag) {
				t.Fatalf("%v help does not contain %s: %s", test.args, flag, stdout.String())
			}
		}
		if strings.Contains(stdout.String(), "dsn-env") || strings.Contains(stdout.String(), "environment variable") {
			t.Fatalf("%v help still exposes environment-based database configuration: %s", test.args, stdout.String())
		}
	}
}

func TestGatewayGenerateUsesTemplateFromFixedResourceDirectory(t *testing.T) {
	resourceDir := t.TempDir()
	templateDir := filepath.Join(resourceDir, "templates")
	if err := os.MkdirAll(templateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	copyTestFile(t, filepath.Join("..", "..", "examples", "gateway_routes.tpl"), filepath.Join(templateDir, "gateway_routes.tpl"))
	configPath := writeTestConfig(t, resourceDir)
	output := filepath.Join(resourceDir, "generated", "routes.go")

	var stdout, stderr bytes.Buffer
	err := Execute(&stdout, &stderr, []string{
		"--config", configPath,
		"gateway", "generate",
		"--proto", filepath.Join("..", "..", "examples", "service.proto"),
		"--out", output,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(output); err != nil {
		t.Fatalf("generated output is missing: %v", err)
	}
	generated, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	formatted, err := format.Source(generated)
	if err != nil {
		t.Fatalf("generated Go is not syntactically valid: %v", err)
	}
	if !bytes.Equal(generated, formatted) {
		t.Fatal("generated Go was not gofmt-formatted before publication")
	}
}

func TestOpenAPIInspectUsesFixedResourceDirectoryWhenInputIsOmitted(t *testing.T) {
	resourceDir := t.TempDir()
	openapiDir := filepath.Join(resourceDir, "openapi")
	if err := os.MkdirAll(openapiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	copyTestFile(t, filepath.Join("..", "..", "examples", "service.swagger.json"), filepath.Join(openapiDir, "service.swagger.json"))
	configPath := writeTestConfig(t, resourceDir)

	var stdout, stderr bytes.Buffer
	if err := Execute(&stdout, &stderr, []string{"--config", configPath, "openapi", "inspect"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "service.swagger.json") {
		t.Fatalf("manifest does not include configured OpenAPI resource: %s", stdout.String())
	}
}

func TestLeafCommandsRejectUnexpectedPositionalArguments(t *testing.T) {
	tests := [][]string{
		{"gateway", "generate", "unexpected"},
		{"openapi", "bind-role", "unexpected"},
		{"db", "list", "unexpected"},
	}
	for _, args := range tests {
		var stdout, stderr bytes.Buffer
		err := Execute(&stdout, &stderr, args)
		if err == nil || !strings.Contains(err.Error(), "unknown command") {
			t.Fatalf("Execute(%v) error = %v, want unexpected argument rejection", args, err)
		}
	}
}

func TestGatewayGenerate_InvalidGoDoesNotReplaceExistingOutput(t *testing.T) {
	dir := t.TempDir()
	protoPath := filepath.Join("..", "..", "examples", "service.proto")
	templatePath := filepath.Join(dir, "invalid.tpl")
	if err := os.WriteFile(templatePath, []byte("package broken {\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "routes.go")
	if err := os.WriteFile(output, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	err := Execute(&stdout, &stderr, []string{
		"gateway", "generate",
		"--proto", protoPath,
		"--template", templatePath,
		"--out", output,
		"--yes",
	})
	if err == nil || !strings.Contains(err.Error(), "format generated Go") {
		t.Fatalf("unexpected error: %v", err)
	}
	content, readErr := os.ReadFile(output)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if got := string(content); got != "original" {
		t.Fatalf("output = %q, want original preserved", got)
	}
}

func writeTestConfig(t *testing.T, resourceDir string) string {
	t.Helper()
	path := filepath.Join(resourceDir, "tool.yaml")
	content := `version: 1
resources:
  root: .
  backups: backups
  templates: templates
  openapi: openapi
  generated: generated
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func copyTestFile(t *testing.T, source, target string) {
	t.Helper()
	content, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, content, 0o600); err != nil {
		t.Fatal(err)
	}
}
