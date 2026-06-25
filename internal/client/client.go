// Package client provides a GitHub API client for retrieving repository
// metadata such as archived status and last push date. Responses are cached on
// disk by go-gh, so repeated invocations avoid redundant API calls.
package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

// cacheTTL is how long cached API responses remain valid. Archived status
// changes infrequently, so an hour keeps repeated runs fast without serving
// badly stale data.
const cacheTTL = time.Hour

// requestTimeout bounds each individual API request.
const requestTimeout = 30 * time.Second

// restClient defines the minimal interface needed by Client. It is satisfied by
// go-gh's *api.RESTClient and is stubbed in tests.
type restClient interface {
	DoWithContext(ctx context.Context, method, path string, body io.Reader, response any) error
}

// Client retrieves repository metadata from the GitHub API.
type Client struct {
	client restClient
}

// RepoResult contains metadata about a GitHub repository, including its
// archived status and last push date.
type RepoResult struct {
	Archived bool   `json:"archived"`
	PushedAt string `json:"pushed_at"`
}

// New creates a Client backed by go-gh's default REST client with on-disk
// caching enabled. It returns an error if the GitHub API client cannot be
// created.
func New() (*Client, error) {
	client, err := api.NewRESTClient(api.ClientOptions{
		EnableCache: true,
		CacheTTL:    cacheTTL,
		Timeout:     requestTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create GitHub API client: %w", err)
	}

	return &Client{client: client}, nil
}

// NewWithClient allows injecting a custom REST client (for testing).
func NewWithClient(client restClient) *Client {
	return &Client{client: client}
}

// GetRepoResult returns the archived status and last push date for a GitHub
// repository. The repo argument must be in the form "owner/repo".
func (c *Client) GetRepoResult(ctx context.Context, repo string) (RepoResult, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return RepoResult{}, fmt.Errorf("invalid repo: %s", repo)
	}

	path := fmt.Sprintf("repos/%s/%s", url.PathEscape(owner), url.PathEscape(name))

	var result RepoResult

	if err := c.client.DoWithContext(ctx, http.MethodGet, path, nil, &result); err != nil {
		return RepoResult{}, fmt.Errorf("failed to fetch repo %s: %w", repo, err)
	}

	return result, nil
}
