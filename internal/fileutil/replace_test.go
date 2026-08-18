package fileutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPublish_NoClobberPreservesDestinationCreatedAfterPrecheck(t *testing.T) {
	dir := t.TempDir()
	tempPath := writeFile(t, dir, "temporary", "new")
	destination := filepath.Join(dir, "output")

	// Simulate another process publishing after the caller's non-existence check.
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("destination unexpectedly exists before race: %v", err)
	}
	if err := os.WriteFile(destination, []byte("racer"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Publish(tempPath, destination, false); err == nil {
		t.Fatal("Publish() unexpectedly clobbered a concurrently-created destination")
	}
	assertFileContent(t, destination, "racer")
}

func TestReplace_PreservesOriginalWhenPublicationFails(t *testing.T) {
	dir := t.TempDir()
	destination := writeFile(t, dir, "output", "original")
	missingTemp := filepath.Join(dir, "missing")

	if err := Replace(missingTemp, destination); err == nil {
		t.Fatal("Replace() unexpectedly succeeded with a missing temporary file")
	}
	assertFileContent(t, destination, "original")
}

func TestReplace_ReplacesExistingRealFile(t *testing.T) {
	dir := t.TempDir()
	tempPath := writeFile(t, dir, "temporary", "replacement")
	destination := writeFile(t, dir, "output", "original")

	if err := Replace(tempPath, destination); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, destination, "replacement")
}

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(content); got != want {
		t.Fatalf("%s content = %q, want %q", path, got, want)
	}
}
