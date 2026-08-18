package fileutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Publish moves tempPath to destination. When overwrite is false it uses an
// exclusive hard-link operation, so a destination created after any caller
// precheck is never clobbered.
func Publish(tempPath, destination string, overwrite bool) error {
	if overwrite {
		return Replace(tempPath, destination)
	}
	if err := os.Link(tempPath, destination); err != nil {
		return fmt.Errorf("publish output without overwrite: %w", err)
	}
	if err := os.Remove(tempPath); err != nil {
		return fmt.Errorf("remove published temporary link: %w", err)
	}
	return nil
}

// Replace publishes tempPath at destination without first deleting an existing
// destination. On platforms where rename cannot overwrite, the old file is
// moved aside and restored if publication fails.
func Replace(tempPath, destination string) error {
	if _, err := os.Stat(tempPath); err != nil {
		return fmt.Errorf("validate replacement output: %w", err)
	}
	if err := os.Rename(tempPath, destination); err == nil {
		return nil
	}
	if _, err := os.Stat(destination); errors.Is(err, os.ErrNotExist) {
		if renameErr := os.Rename(tempPath, destination); renameErr != nil {
			return fmt.Errorf("publish output: %w", renameErr)
		}
		return nil
	} else if err != nil {
		return fmt.Errorf("inspect existing output: %w", err)
	}

	aside, err := reserveAside(filepath.Dir(destination))
	if err != nil {
		return fmt.Errorf("reserve replacement path: %w", err)
	}
	_ = os.Remove(aside)
	if err := os.Rename(destination, aside); err != nil {
		return fmt.Errorf("move old output aside: %w", err)
	}
	if err := os.Rename(tempPath, destination); err != nil {
		if restoreErr := os.Rename(aside, destination); restoreErr != nil {
			return fmt.Errorf("publish output: %v; restore old output: %w", err, restoreErr)
		}
		return fmt.Errorf("publish output: %w", err)
	}
	if err := os.Remove(aside); err != nil {
		return fmt.Errorf("remove replaced output: %w", err)
	}
	return nil
}

func reserveAside(dir string) (string, error) {
	file, err := os.CreateTemp(dir, ".tool-replaced-*")
	if err != nil {
		return "", err
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}
