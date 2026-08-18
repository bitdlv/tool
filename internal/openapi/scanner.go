package openapi

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func Scan(inputs []string) ([]string, error) {
	seen := make(map[string]struct{})
	for _, input := range inputs {
		info, err := fs.Stat(osFS{}, input)
		if err != nil {
			return nil, fmt.Errorf("inspect input %s: %w", input, err)
		}
		if !info.IsDir() {
			if strings.HasSuffix(strings.ToLower(input), ".json") {
				seen[filepath.Clean(input)] = struct{}{}
			}
			continue
		}
		err = filepath.WalkDir(input, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), ".swagger.json") {
				seen[filepath.Clean(path)] = struct{}{}
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("scan input %s: %w", input, err)
		}
	}
	files := make([]string, 0, len(seen))
	for path := range seen {
		files = append(files, path)
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("no Swagger JSON files found")
	}
	return files, nil
}

// osFS adapts os.Stat while keeping Scan straightforward to test at the path level.
type osFS struct{}

func (osFS) Open(name string) (fs.File, error) { return os.Open(name) }
