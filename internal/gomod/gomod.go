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
	"golang.org/x/sync/errgroup"
)

// maxConcurrency bounds the number of concurrent GitHub API requests. GitHub
// applies secondary rate limits to bursts of concurrent requests, so the scan
// is capped to a modest number of in-flight calls.
const maxConcurrency = 10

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

		if n := strings.Compare(a.repo, b.repo); n != 0 {
			return n
		}

		// A repo can be referenced both directly and indirectly within one
		// go.mod (e.g. via different major versions). Sort direct before
		// indirect so the order is fully determined regardless of the
		// (concurrent) insertion order.
		switch {
		case a.indirect == b.indirect:
			return 0
		case a.indirect:
			return 1
		default:
			return -1
		}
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

// githubRepo returns the "owner/repo" identifier for a github.com module path.
// It reports false for non-GitHub or malformed module paths.
func githubRepo(modPath string) (string, bool) {
	if !strings.HasPrefix(modPath, "github.com/") {
		return "", false
	}

	parts := strings.Split(modPath, "/")
	if len(parts) < 3 {
		return "", false
	}

	return parts[1] + "/" + parts[2], true
}

// hasRepoForFile reports whether infos already contains an entry for goModPath.
func hasRepoForFile(infos []RepoInfo, goModPath string) bool {
	for _, info := range infos {
		if info.goModPath == goModPath {
			return true
		}
	}

	return false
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

		for _, req := range mf.Require {
			if repo, ok := githubRepo(req.Mod.Path); ok {
				repos[repo] = append(repos[repo], RepoInfo{indirect: req.Indirect, goModPath: name})
			}
		}

		for _, rep := range mf.Replace {
			repo, ok := githubRepo(rep.New.Path)
			if !ok || hasRepoForFile(repos[repo], name) {
				continue
			}

			repos[repo] = append(repos[repo], RepoInfo{indirect: false, goModPath: name})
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

	col := &collector{}

	var g errgroup.Group

	g.SetLimit(maxConcurrency)

	for repo, infos := range repos {
		// Skip this repository if the user does not want to include indirect
		// dependencies and all references to this repository are indirect. This
		// ensures that only directly required repositories are processed unless
		// indirects are explicitly requested.
		if !checkIndirect && allIndirect(infos) {
			continue
		}

		g.Go(func() error {
			result, err := gh.GetRepoResult(ctx, repo)
			if err != nil {
				// A single repository failing (e.g. a 404 or rate limit) means
				// its archived status could not be determined. That is logged
				// at error level so it is visible without --debug, but it does
				// not abort the rest of the scan.
				slog.ErrorContext(ctx, fmt.Sprintf("error fetching repo %s: %v", repo, err))

				return nil
			}

			if !result.Archived {
				return nil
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

			return nil
		})
	}

	// The worker function never returns an error, so Wait cannot fail; the
	// result is checked regardless to satisfy errcheck and guard future change.
	if err := g.Wait(); err != nil {
		return 0, fmt.Errorf("failed while scanning repositories: %w", err)
	}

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
