package client

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

// mockRESTClient implements the minimal interface needed for testing.
type mockRESTClient struct {
	doFunc func(ctx context.Context, method, path string, body io.Reader, response any) error
}

func (m *mockRESTClient) DoWithContext(ctx context.Context, method, path string, body io.Reader, response any) error {
	return m.doFunc(ctx, method, path, body, response)
}

func TestNew(t *testing.T) {
	t.Parallel()

	c, err := New()
	require.NoError(t, err)
	require.NotNil(t, c)
	require.NotNil(t, c.client)
}

func TestGetRepoResult_InvalidRepo(t *testing.T) {
	t.Parallel()

	c := NewWithClient(&mockRESTClient{})

	for _, repo := range []string{"invalidrepo", "owner/", "/repo", "owner/repo/extra", ""} {
		_, err := c.GetRepoResult(context.Background(), repo)
		require.Error(t, err, "expected error for %q", repo)
	}
}

func TestGetRepoResult_APIFailure(t *testing.T) {
	t.Parallel()

	c := NewWithClient(&mockRESTClient{
		doFunc: func(_ context.Context, _, _ string, _ io.Reader, _ any) error {
			return errors.New("api error")
		},
	})

	_, err := c.GetRepoResult(context.Background(), "owner/repo")
	require.Error(t, err)
	require.Equal(t, "failed to fetch repo owner/repo: api error", err.Error())
}

func TestGetRepoResult_APISuccess(t *testing.T) {
	t.Parallel()

	c := NewWithClient(&mockRESTClient{
		doFunc: func(_ context.Context, method, path string, _ io.Reader, response any) error {
			require.Equal(t, "GET", method)
			require.Equal(t, "repos/owner/repo", path)

			r, ok := response.(*RepoResult)
			if !ok {
				return errors.New("wrong type")
			}

			r.Archived = false
			r.PushedAt = "2025-07-18T12:00:00Z"

			return nil
		},
	})

	got, err := c.GetRepoResult(context.Background(), "owner/repo")
	require.NoError(t, err)
	require.False(t, got.Archived)
	require.Equal(t, "2025-07-18T12:00:00Z", got.PushedAt)
}
