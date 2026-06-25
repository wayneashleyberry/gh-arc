// Package gomod provides commands for scanning Go module dependencies and
// reporting archived GitHub repositories.
package gomod

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/wayneashleyberry/gh-arc/internal/client"
	"github.com/wayneashleyberry/gh-arc/internal/files"
	"golang.org/x/mod/modfile"
)

// finding describes a single archived dependency discovered in a go.mod file.
type finding struct {
	goModPath string
	repo      string
	pushedAt  string
	indirect  bool
}

// collector gathers archived findings from concurrent workers and renders them
// in a deterministic order. It is safe for concurrent use.
type collector struct {
	mu       sync.Mutex
	findings []finding
}

// Add records an archived finding. It is safe to call from multiple goroutines.
func (c *collector) Add(f finding) {
	c.mu.Lock()
	c.findings = append(c.findings, f)
	c.mu.Unlock()
}

// Flush writes all collected findings to w in a stable order (by go.mod path,
// then repository) and returns the number of findings written.
func (c *collector) Flush(w io.Writer) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	slices.SortFunc(c.findings, func(a, b finding) int {
		if n := strings.Compare(a.goModPath, b.goModPath); n != 0 {
			return n
		}

		return strings.Compare(a.repo, b.repo)
	})

	for _, f := range c.findings {
		line := fmt.Sprintf("%s: https://github.com/%s (last push: %s)", f.goModPath, f.repo, f.pushedAt)
		if f.indirect {
			line += " // indirect"
		}

		if _, err := fmt.Fprintln(w, line); err != nil {
			return 0, fmt.Errorf("failed to write output: %w", err)
		}
	}

	return len(c.findings), nil
}

// RepoInfo holds information about a discovered repository in a go.mod file.
type RepoInfo struct {
	indirect  bool
	goModPath string
}

// DiscoverGitHubDependencies parses the provided go.mod files and returns a map of GitHub repositories to their info.
func DiscoverGitHubDependencies(ctx context.Context, goModFileNames []string) map[string][]RepoInfo {
	repos := map[string][]RepoInfo{}

	for _, name := range goModFileNames {
		data, err := os.ReadFile(name) // #nosec G304
		if err != nil {
			slog.WarnContext(ctx, fmt.Sprintf("could not open %s: %v", name, err))

			continue
		}

		mf, err := modfile.Parse(name, data, nil)
		if err != nil {
			slog.WarnContext(ctx, fmt.Sprintf("failed to parse %s: %v", name, err))

			continue
		}

		addDep := func(modPath string, indirect bool) {
			if !strings.HasPrefix(modPath, "github.com/") {
				return
			}

			parts := strings.Split(modPath, "/")
			if len(parts) < 3 {
				return
			}

			repo := fmt.Sprintf("%s/%s", parts[1], parts[2])
			repos[repo] = append(repos[repo], RepoInfo{indirect, name})
		}

		for _, req := range mf.Require {
			addDep(req.Mod.Path, req.Indirect)
		}

		for _, rep := range mf.Replace {
			if !strings.HasPrefix(rep.New.Path, "github.com/") {
				continue
			}

			parts := strings.Split(rep.New.Path, "/")
			if len(parts) < 3 {
				continue
			}

			repo := fmt.Sprintf("%s/%s", parts[1], parts[2])
			found := false

			for _, info := range repos[repo] {
				if info.goModPath == name {
					found = true

					break
				}
			}

			if !found {
				repos[repo] = append(repos[repo], RepoInfo{false, name})
			}
		}
	}

	return repos
}

// ListArchived lists archived Go modules, optionally including indirect ones.
// Results are written to w in a stable order and the count of archived
// findings is returned.
func ListArchived(ctx context.Context, w io.Writer, checkIndirect bool) (int, error) {
	goModFileNames, err := files.RecursiveFind(ctx, "go.mod")
	if err != nil {
		return 0, fmt.Errorf("failed to find go.mod files: %w", err)
	}

	repos := DiscoverGitHubDependencies(ctx, goModFileNames)

	if len(repos) == 0 {
		slog.DebugContext(ctx, "no github.com modules found in any go.mod file")

		return 0, nil
	}

	gh, err := client.New()
	if err != nil {
		return 0, fmt.Errorf("failed to create github api client: %w", err)
	}

	var wg sync.WaitGroup

	col := &collector{}

	for repo, infos := range repos {
		// Skip this repository if the user does not want to include indirect
		// dependencies and all references to this repository are indirect. This
		// ensures that only directly required repositories are processed unless
		// indirects are explicitly requested.
		if !checkIndirect && allIndirect(infos) {
			continue
		}

		wg.Add(1)

		go func() {
			defer wg.Done()

			result, err := gh.GetRepoResult(repo)
			if err != nil {
				slog.WarnContext(ctx, fmt.Sprintf("error fetching repo %s: %v", repo, err))

				return
			}

			if !result.Archived {
				return
			}

			for _, info := range infos {
				if !checkIndirect && info.indirect {
					continue
				}

				col.Add(finding{
					goModPath: info.goModPath,
					repo:      repo,
					pushedAt:  result.PushedAt,
					indirect:  info.indirect,
				})
			}
		}()
	}

	wg.Wait()

	count, err := col.Flush(w)
	if err != nil {
		return 0, err
	}

	return count, nil
}

// allIndirect reports whether every reference to a repository is an indirect
// dependency.
func allIndirect(infos []RepoInfo) bool {
	for _, info := range infos {
		if !info.indirect {
			return false
		}
	}

	return true
}
