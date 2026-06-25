// Package files provides utility functions for file discovery and related helpers.
package files

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

// skipDirs are directories that are pruned during traversal. They never
// contain go.mod files relevant to the current project and can be very large.
var skipDirs = map[string]struct{}{
	".git":         {},
	"vendor":       {},
	"node_modules": {},
}

// RecursiveFind searches recursively from the current directory for files with the
// given name. It returns a slice of matching file paths or an error if
// directory traversal fails. Well-known directories such as .git, vendor and
// node_modules are pruned. Logging is performed for each found file using slog
// with the provided context.
func RecursiveFind(ctx context.Context, name string) ([]string, error) {
	var files []string

	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("error accessing path %s: %w", path, err)
		}

		if d.IsDir() {
			if _, skip := skipDirs[d.Name()]; skip {
				return filepath.SkipDir
			}

			return nil
		}

		if d.Name() == name {
			files = append(files, path)

			slog.DebugContext(ctx, "found "+name+" file", slog.String("path", path))
		}

		return nil
	})
	if err != nil {
		return files, fmt.Errorf("error walking directories: %w", err)
	}

	return files, nil
}
