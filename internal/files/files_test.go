package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func mkdir(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(path, 0o750))
}

func writeFile(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte("module example.com/x\n"), 0o600))
}

//nolint:paralleltest // uses t.Chdir, which is incompatible with t.Parallel.
func TestRecursiveFind(t *testing.T) {
	dir := t.TempDir()

	writeFile(t, filepath.Join(dir, "go.mod"))

	mkdir(t, filepath.Join(dir, "sub"))
	writeFile(t, filepath.Join(dir, "sub", "go.mod"))

	// These directories must be pruned.
	for _, pruned := range []string{".git", "vendor", "node_modules"} {
		mkdir(t, filepath.Join(dir, pruned))
		writeFile(t, filepath.Join(dir, pruned, "go.mod"))
	}

	// A non-matching file must be ignored.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("x"), 0o600))

	t.Chdir(dir)

	got, err := RecursiveFind(context.Background(), "go.mod")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"go.mod", filepath.Join("sub", "go.mod")}, got)
}

//nolint:paralleltest // uses t.Chdir, which is incompatible with t.Parallel.
func TestRecursiveFind_NoMatches(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	got, err := RecursiveFind(context.Background(), "go.mod")
	require.NoError(t, err)
	require.Empty(t, got)
}
