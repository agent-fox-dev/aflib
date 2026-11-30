package issuex

import (
	"context"
	"fmt"
	"strings"
)

// Client is the forge-neutral client interface declaring unified repository,
// issue, and pull request operations across Git forges like GitHub and GitLab.
type Client interface {
	// Lifecycle methods
	Authenticated() bool
	Close() error

	// Repository operations
	GetRepository(ctx context.Context, repo Repo) (Repository, error)

	// Issue operations
	CreateIssue(ctx context.Context, repo Repo, req CreateIssueRequest) (Issue, error)
	ReadIssue(ctx context.Context, ref IssueRef) (IssueThread, error)
	UpdateIssue(ctx context.Context, ref IssueRef, req UpdateIssueRequest) (Issue, error)
	CloseIssue(ctx context.Context, ref IssueRef, comment string) error
	ListIssues(ctx context.Context, repo Repo, filter IssueFilter, page Page) (List[Issue], error)
	AddComment(ctx context.Context, ref IssueRef, body string) (string, error)
	ListComments(ctx context.Context, ref IssueRef, page Page) (List[Comment], error)
	AddLabels(ctx context.Context, ref IssueRef, labels []string) error
	RemoveLabel(ctx context.Context, ref IssueRef, label string) error
	EnsureLabel(ctx context.Context, repo Repo, label Label) (Label, bool, error)

	// Pull request operations
	CreatePullRequest(ctx context.Context, repo Repo, req CreatePullRequestRequest) (PullRequest, error)
	ReadPullRequest(ctx context.Context, ref IssueRef) (PullRequest, error)
	ListChangedFiles(ctx context.Context, ref IssueRef, page Page) (List[ChangedFile], error)
	GetPRState(ctx context.Context, ref IssueRef) (PRState, error)
	ListCheckRuns(ctx context.Context, ref IssueRef, page Page) (List[CheckRun], error)
	ListReviews(ctx context.Context, ref IssueRef, page Page) (List[Review], error)
	PostReviewComment(ctx context.Context, ref IssueRef, body string) error
	MergePullRequest(ctx context.Context, ref IssueRef, opts MergeOptions) (MergeResult, error)
	ClosePullRequest(ctx context.Context, ref IssueRef) error
}

// ForgeClient is an alias for Client.
type ForgeClient = Client

// New builds the client cfg describes, from cfg alone: it reads no
// environment variable and starts no subprocess, and an empty setting is its
// default, never a value found elsewhere. An API URL that is not an absolute
// https or http URL with a host, or that carries userinfo, a query or a
// fragment, is ErrInvalidConfig; a forge that is not registered is
// ErrUnsupportedForge; a Config that names no forge and whose API URL and
// remote URL do not tell one is ErrAmbiguousForge. A refused Config sends
// nothing.
func New(cfg Config) (Client, error) {
	cfg.APIURL = strings.TrimSpace(cfg.APIURL)
	if cfg.APIURL != "" {
		apiURL, err := checkAPIURL(cfg.APIURL)
		if err != nil {
			return nil, err
		}
		cfg.APIURL = apiURL
	}
	ft, err := tellForge(cfg)
	if err != nil {
		return nil, err
	}
	forge, ok := registered(ft)
	if !ok {
		return nil, fmt.Errorf("%w: %q is not a registered forge", ErrUnsupportedForge, string(ft))
	}
	cfg.Forge = ft
	cfg.Token = strings.TrimSpace(cfg.Token)
	return forge.New(cfg.withDefaults())
}
