package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const DefaultPath = "resources/tool.yaml"

type Config struct {
	Version   int                 `yaml:"version"`
	Resources Resources           `yaml:"resources"`
	Databases map[string]Database `yaml:"databases"`
}

type Database struct {
	DSN string `yaml:"dsn"`
}

type Resources struct {
	Root      string `yaml:"root"`
	Backups   string `yaml:"backups"`
	Templates string `yaml:"templates"`
	OpenAPI   string `yaml:"openapi"`
	Generated string `yaml:"generated"`
}

func Load(path string) (*Config, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("YAML config path is required")
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve config path %q: %w", path, err)
	}
	file, err := os.Open(absolutePath)
	if err != nil {
		return nil, fmt.Errorf("open YAML config %s: %w", absolutePath, err)
	}
	defer file.Close()

	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("decode YAML config %s: %w", absolutePath, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("decode YAML config %s: multiple YAML documents are not allowed", absolutePath)
		}
		return nil, fmt.Errorf("decode YAML config %s: %w", absolutePath, err)
	}
	if cfg.Version != 1 {
		return nil, fmt.Errorf("config version must be 1, got %d", cfg.Version)
	}
	for name, database := range cfg.Databases {
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("database name cannot be empty")
		}
		if strings.TrimSpace(database.DSN) == "" {
			return nil, fmt.Errorf("database %q has an empty DSN", name)
		}
		database.DSN = strings.TrimSpace(database.DSN)
		cfg.Databases[name] = database
	}
	cfg.Resources, err = resolveResources(filepath.Dir(absolutePath), cfg.Resources)
	if err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) DatabaseDSN(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("database name is required")
	}
	database, ok := c.Databases[name]
	if !ok {
		return "", fmt.Errorf("database %q is not configured", name)
	}
	if strings.TrimSpace(database.DSN) == "" {
		return "", fmt.Errorf("database %q has an empty DSN", name)
	}
	return database.DSN, nil
}

func resolveResources(configDir string, resources Resources) (Resources, error) {
	root, err := resolveContained(configDir, resources.Root, ".", "resources.root")
	if err != nil {
		return Resources{}, err
	}
	resources.Root = root
	children := []struct {
		field    string
		value    string
		fallback string
		dest     *string
	}{
		{field: "resources.backups", value: resources.Backups, fallback: "backups", dest: &resources.Backups},
		{field: "resources.templates", value: resources.Templates, fallback: "templates", dest: &resources.Templates},
		{field: "resources.openapi", value: resources.OpenAPI, fallback: "openapi", dest: &resources.OpenAPI},
		{field: "resources.generated", value: resources.Generated, fallback: "generated", dest: &resources.Generated},
	}
	for _, child := range children {
		resolved, err := resolveContained(root, child.value, child.fallback, child.field)
		if err != nil {
			return Resources{}, err
		}
		*child.dest = resolved
	}
	return resources, nil
}

func resolveContained(base, value, fallback, field string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = fallback
	}
	if filepath.IsAbs(value) {
		return "", fmt.Errorf("%s must be a relative path confined to its resource directory", field)
	}
	candidate := filepath.Clean(filepath.Join(base, value))
	if !within(base, candidate) {
		return "", fmt.Errorf("%s escapes its resource directory", field)
	}
	resolvedBase, err := resolveExistingPrefix(base)
	if err != nil {
		return "", fmt.Errorf("validate %s base path: %w", field, err)
	}
	resolvedCandidate, err := resolveExistingPrefix(candidate)
	if err != nil {
		return "", fmt.Errorf("validate %s path: %w", field, err)
	}
	if !within(resolvedBase, resolvedCandidate) {
		return "", fmt.Errorf("%s escapes its resource directory through a symlink", field)
	}
	return candidate, nil
}

func within(base, candidate string) bool {
	relative, err := filepath.Rel(base, candidate)
	if err != nil {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// resolveExistingPrefix evaluates symlinks in the longest existing prefix and
// appends any missing suffix lexically, so validation does not require resource
// targets to have been created yet.
func resolveExistingPrefix(path string) (string, error) {
	path = filepath.Clean(path)
	cursor := path
	var missing []string
	for {
		if _, err := os.Lstat(cursor); err == nil {
			resolved, err := filepath.EvalSymlinks(cursor)
			if err != nil {
				return "", err
			}
			for index := len(missing) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, missing[index])
			}
			return filepath.Clean(resolved), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cursor)
		if parent == cursor {
			return "", fmt.Errorf("no existing path prefix for %s", path)
		}
		missing = append(missing, filepath.Base(cursor))
		cursor = parent
	}
}
