package gomod

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const testRepo = "owner/repo"

func TestGithubRepo(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		modPath  string
		wantRepo string
		wantOK   bool
	}{
		"simple":           {"github.com/owner/repo", testRepo, true},
		"major version":    {"github.com/owner/repo/v2", testRepo, true},
		"submodule":        {"github.com/owner/repo/sub", testRepo, true},
		"not github":       {"golang.org/x/mod", "", false},
		"missing repo":     {"github.com/owner", "", false},
		"empty":            {"", "", false},
		"prefix lookalike": {"github.community/owner/repo", "", false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			repo, ok := githubRepo(tc.modPath)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantRepo, repo)
		})
	}
}

func TestAllIndirect(t *testing.T) {
	t.Parallel()

	require.True(t, allIndirect(nil))
	require.True(t, allIndirect([]RepoInfo{{indirect: true}}))
	require.False(t, allIndirect([]RepoInfo{{indirect: true}, {indirect: false}}))
	require.False(t, allIndirect([]RepoInfo{{indirect: false}}))
}

func TestCollector_Flush_Direct(t *testing.T) {
	t.Parallel()

	col := &collector{}
	col.Add(finding{goModPath: "foo/go.mod", repo: testRepo, pushedAt: "2025-07-18T12:00:00Z"})

	var buf bytes.Buffer

	count, err := col.Flush(&buf)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	expected := "foo/go.mod: https://github.com/owner/repo (last push: 2025-07-18T12:00:00Z)\n"
	require.Equal(t, expected, buf.String())
}

func TestCollector_Flush_Indirect(t *testing.T) {
	t.Parallel()

	col := &collector{}
	col.Add(finding{goModPath: "bar/go.mod", repo: testRepo, pushedAt: "2025-07-18T12:00:00Z", indirect: true})

	var buf bytes.Buffer

	count, err := col.Flush(&buf)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	expected := "bar/go.mod: https://github.com/owner/repo (last push: 2025-07-18T12:00:00Z) // indirect\n"
	require.Equal(t, expected, buf.String())
}

func TestCollector_Flush_SortsDeterministically(t *testing.T) {
	t.Parallel()

	col := &collector{}
	col.Add(finding{goModPath: "b/go.mod", repo: "owner/zeta", pushedAt: "t"})
	col.Add(finding{goModPath: "a/go.mod", repo: "owner/beta", pushedAt: "t"})
	col.Add(finding{goModPath: "a/go.mod", repo: "owner/alpha", pushedAt: "t"})

	var buf bytes.Buffer

	count, err := col.Flush(&buf)
	require.NoError(t, err)
	require.Equal(t, 3, count)

	expected := "a/go.mod: https://github.com/owner/alpha (last push: t)\n" +
		"a/go.mod: https://github.com/owner/beta (last push: t)\n" +
		"b/go.mod: https://github.com/owner/zeta (last push: t)\n"
	require.Equal(t, expected, buf.String())
}

func TestCollector_Flush_TieBreakIndirect(t *testing.T) {
	t.Parallel()

	// Same go.mod and repo, differing only by indirect, inserted indirect-first.
	col := &collector{}
	col.Add(finding{goModPath: "go.mod", repo: testRepo, pushedAt: "t", indirect: true})
	col.Add(finding{goModPath: "go.mod", repo: testRepo, pushedAt: "t", indirect: false})

	var buf bytes.Buffer

	count, err := col.Flush(&buf)
	require.NoError(t, err)
	require.Equal(t, 2, count)

	// Direct must always sort before indirect, regardless of insertion order.
	expected := "go.mod: https://github.com/owner/repo (last push: t)\n" +
		"go.mod: https://github.com/owner/repo (last push: t) // indirect\n"
	require.Equal(t, expected, buf.String())
}

func writeTempFile(t *testing.T, dir, name, content string) string {
	t.Helper()

	path := filepath.Join(dir, name)

	err := os.WriteFile(path, []byte(content), 0o644) //nolint: gosec
	require.NoError(t, err, "failed to write temp file")

	return path
}

func TestDiscoverGitHubDependencies(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()

	// Create a go.mod file with direct and indirect github.com dependencies
	goModContent := `module example.com/foo

require (
	github.com/wayneashleyberry/gh-arc v1.2.3
	github.com/other/repo v0.1.0 // indirect
	golang.org/x/tools v0.1.0
)
replace github.com/wayneashleyberry/gh-arc => github.com/wayneashleyberry/gh-arc v1.2.4
`
	goModPath := writeTempFile(t, dir, "go.mod", goModContent)

	// Create another go.mod file with a different github.com dependency
	goModContent2 := `module example.com/bar

require (
	github.com/foo/bar v0.2.0
)
`
	goModPath2 := writeTempFile(t, dir, "go2.mod", goModContent2)

	files := []string{goModPath, goModPath2}
	repos := DiscoverGitHubDependencies(ctx, files)

	// Should find wayneashleyberry/gh-arc and other/repo and foo/bar
	require.Len(t, repos, 3, "expected 3 repos")

	// Check for wayneashleyberry/gh-arc
	infos, ok := repos["wayneashleyberry/gh-arc"]
	require.True(t, ok, "expected wayneashleyberry/gh-arc in repos")

	foundDirect := false

	for _, info := range infos {
		if info.goModPath == goModPath && !info.indirect {
			foundDirect = true
		}
	}

	require.True(t, foundDirect, "expected direct dependency for wayneashleyberry/gh-arc")

	// Check for other/repo (indirect)
	infos, ok = repos["other/repo"]
	require.True(t, ok, "expected other/repo in repos")

	foundIndirect := false

	for _, info := range infos {
		if info.goModPath == goModPath && info.indirect {
			foundIndirect = true
		}
	}

	require.True(t, foundIndirect, "expected indirect dependency for other/repo")

	// Check for foo/bar in second file
	infos, ok = repos["foo/bar"]
	require.True(t, ok, "expected foo/bar in repos")

	found := false

	for _, info := range infos {
		if info.goModPath == goModPath2 && !info.indirect {
			found = true
		}
	}

	require.True(t, found, "expected direct dependency for foo/bar in go2.mod")

	// Should not include non-github.com modules
	for repo := range repos {
		require.Contains(t, repo, "/", "unexpected repo key: %s", repo)
	}
}
