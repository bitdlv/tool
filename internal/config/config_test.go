package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad_ResolvesNamedDatabasesAndResourceDirectories(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "resources", "tool.yaml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	content := `version: 1
resources:
  root: .
  backups: backups
  templates: templates
  openapi: openapi
  generated: generated
databases:
  source:
    dsn: source_user:source_password@tcp(127.0.0.1:3306)/?charset=utf8mb4
  target:
    dsn: target_user:target_password@tcp(127.0.0.1:3306)/?charset=utf8mb4
  rbac:
    dsn: app_user:app_password@tcp(127.0.0.1:3306)/app?charset=utf8mb4
`
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := loaded.DatabaseDSN("source"); err != nil || !strings.HasPrefix(got, "source_user:") {
		t.Fatalf("unexpected source database: dsn=%q err=%v", got, err)
	}
	resourceRoot := filepath.Dir(configPath)
	for name, got := range map[string]string{
		"root":      loaded.Resources.Root,
		"backups":   loaded.Resources.Backups,
		"templates": loaded.Resources.Templates,
		"openapi":   loaded.Resources.OpenAPI,
		"generated": loaded.Resources.Generated,
	} {
		want := resourceRoot
		if name != "root" {
			want = filepath.Join(resourceRoot, name)
		}
		if got != want {
			t.Fatalf("%s path = %q, want %q", name, got, want)
		}
	}
}

func TestLoad_RejectsUnknownFieldsAndMissingDatabaseDSN(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name: "unknown field",
			content: `version: 1
unexpected: true
`,
			want: "field unexpected not found",
		},
		{
			name: "empty database dsn",
			content: `version: 1
databases:
  source:
    dsn: ""
`,
			want: `database "source" has an empty DSN`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tool.yaml")
			if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want substring %q", err, test.want)
			}
		})
	}
}

func TestConfig_DatabaseDSNRejectsMissingNameWithoutLeakingAvailableDSNs(t *testing.T) {
	cfg := &Config{Databases: map[string]Database{
		"source": {DSN: "user:secret@tcp(127.0.0.1:3306)/app"},
	}}
	_, err := cfg.DatabaseDSN("missing")
	if err == nil || !strings.Contains(err.Error(), `database "missing" is not configured`) {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("error leaked DSN: %v", err)
	}
}

func TestLoad_RejectsResourcePathsOutsideConfigAndRoot(t *testing.T) {
	dir := t.TempDir()
	absolute := filepath.Join(dir, "absolute")
	tests := []struct {
		name      string
		resources string
		want      string
	}{
		{name: "absolute root", resources: "  root: " + absolute + "\n", want: "resources.root"},
		{name: "escaping root", resources: "  root: ../outside\n", want: "resources.root"},
		{name: "absolute child", resources: "  root: .\n  backups: " + absolute + "\n", want: "resources.backups"},
		{name: "escaping child", resources: "  root: .\n  templates: ../outside\n", want: "resources.templates"},
		{name: "nested child escape", resources: "  root: nested\n  openapi: ../../outside\n", want: "resources.openapi"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(test.name, " ", "-")+".yaml")
			content := "version: 1\nresources:\n" + test.resources
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Load() error = %v, want rejection mentioning %q", err, test.want)
			}
		})
	}
}

func TestLoad_AllowsConfinedResourcePathsThatDoNotExistYet(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tool.yaml")
	content := `version: 1
resources:
  root: runtime
  backups: data/backups
  templates: assets/templates
  openapi: inputs/openapi
  generated: output/generated
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := loaded.Resources.Generated, filepath.Join(dir, "runtime", "output", "generated"); got != want {
		t.Fatalf("generated path = %q, want %q", got, want)
	}
}

func TestLoad_RejectsExistingSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "runtime")
	outside := t.TempDir()
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "templates")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	path := filepath.Join(dir, "tool.yaml")
	content := `version: 1
resources:
  root: runtime
  templates: templates
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "resources.templates") {
		t.Fatalf("Load() error = %v, want symlink escape rejection", err)
	}
}

func TestLoad_RejectsRootSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "runtime")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	path := filepath.Join(dir, "tool.yaml")
	content := `version: 1
resources:
  root: runtime
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "resources.root") {
		t.Fatalf("Load() error = %v, want root symlink escape rejection", err)
	}
}
