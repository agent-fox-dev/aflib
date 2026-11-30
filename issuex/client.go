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
//
// The client holds every call to the rules of the forge's registration: an
// operation it does not list is ErrUnsupportedForge, a body or comment longer
// than its MaxBodyLength is a *BodyLimitError, and a forge that does not take
// assignees by name gets none, all before anything is sent.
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
	cfg = cfg.withDefaults()
	if cfg.APIURL == "" {
		return nil, fmt.Errorf("%w: no API URL named, and the forge %s registers no default for it", ErrInvalidConfig, ft)
	}
	// Only a client held to the registration's rules is returned: never the
	// adapter beside a constructor's error, nor no client without one.
	adapter, err := forge.New(cfg)
	switch {
	case err != nil:
		return nil, fmt.Errorf("%s: %w", ft, err)
	case adapter == nil:
		return nil, fmt.Errorf("%w: the forge %s built no client", ErrUnsupportedForge, ft)
	}
	return newRegisteredClient(forge, adapter), nil
}

// registeredClient is the client New returns for every forge: it applies the rules
// of the forge's registration (the operations it supports, whether it takes
// assignees by name and its body limit) before passing a call to the forge's
// adapter, so that no adapter can forget them (ADR 04).
//
// A write is refused, in this order: an operation the registration does not
// list; a client without a token, by the adapter itself (ErrNoToken); an
// update that sets nothing, or nothing a forge without assignees by name
// takes; a body or comment over the limit. Only then does the adapter see it.
type registeredClient struct {
	forge   Forge
	ops     map[Operation]bool
	adapter Client
}

var (
	_ Client      = (*registeredClient)(nil)
	_ BodyLimiter = (*registeredClient)(nil)
)

func newRegisteredClient(forge Forge, adapter Client) *registeredClient {
	ops := make(map[Operation]bool, len(forge.Operations))
	for _, op := range forge.Operations {
		ops[op] = true
	}
	return &registeredClient{forge: forge, ops: ops, adapter: adapter}
}

// MaxBodyLength is the body limit of the forge's registration; GitHub's, the
// smallest known, when the registration gives none.
func (c *registeredClient) MaxBodyLength() int {
	if c.forge.MaxBodyLength > 0 {
		return c.forge.MaxBodyLength
	}
	return GitHubMaxBodyLength
}

// supports refuses an operation the registration does not list, before
// anything is sent.
func (c *registeredClient) supports(op Operation) error {
	if c.ops[op] {
		return nil
	}
	return fmt.Errorf("%w: %s does not support %s", ErrUnsupportedForge, c.forge.Name, op)
}

// checked reports whether a write is checked here before the adapter sees it.
// A client without a token passes it straight on: its adapter refuses every
// write with ErrNoToken first, whatever else is wrong with it.
func (c *registeredClient) checked() bool { return c.adapter.Authenticated() }

// checkText refuses a text of a write longer than the forge's body limit.
func (c *registeredClient) checkText(field, text string) error {
	if !c.checked() {
		return nil
	}
	return checkBodyLength(field, text, c.MaxBodyLength())
}

func (c *registeredClient) Authenticated() bool { return c.adapter.Authenticated() }

func (c *registeredClient) Close() error { return c.adapter.Close() }

func (c *registeredClient) GetRepository(ctx context.Context, repo Repo) (Repository, error) {
	if err := c.supports(OperationGetRepository); err != nil {
		return Repository{}, err
	}
	return c.adapter.GetRepository(ctx, repo)
}

// CreateIssue leaves out the assignees of a forge that does not take them by
// name.
func (c *registeredClient) CreateIssue(ctx context.Context, repo Repo, req CreateIssueRequest) (Issue, error) {
	if err := c.supports(OperationCreateIssue); err != nil {
		return Issue{}, err
	}
	if !c.forge.AssigneesByName {
		req.Assignees = nil
	}
	if err := c.checkText("body", req.Body); err != nil {
		return Issue{}, err
	}
	return c.adapter.CreateIssue(ctx, repo, req)
}

func (c *registeredClient) ReadIssue(ctx context.Context, ref IssueRef) (IssueThread, error) {
	if err := c.supports(OperationReadIssue); err != nil {
		return IssueThread{}, err
	}
	return c.adapter.ReadIssue(ctx, ref)
}

// UpdateIssue leaves out the assignees of a forge that does not take them by
// name, and refuses an update that would then set nothing.
func (c *registeredClient) UpdateIssue(ctx context.Context, ref IssueRef, req UpdateIssueRequest) (Issue, error) {
	if err := c.supports(OperationUpdateIssue); err != nil {
		return Issue{}, err
	}
	if c.checked() {
		if err := req.check(); err != nil {
			return Issue{}, err
		}
		if !c.forge.AssigneesByName && req.Assignees != nil {
			if req.Title == nil && req.Body == nil && req.State == nil && req.Labels == nil {
				return Issue{}, fmt.Errorf("%w: %s does not take assignees by name, and the update sets nothing but assignees", ErrUnsupportedForge, c.forge.Name)
			}
			req.Assignees = nil
		}
		if req.Body != nil {
			if err := c.checkText("body", *req.Body); err != nil {
				return Issue{}, err
			}
		}
	}
	return c.adapter.UpdateIssue(ctx, ref, req)
}

func (c *registeredClient) CloseIssue(ctx context.Context, ref IssueRef, comment string) error {
	if err := c.supports(OperationCloseIssue); err != nil {
		return err
	}
	if err := c.checkText("comment", comment); err != nil {
		return err
	}
	return c.adapter.CloseIssue(ctx, ref, comment)
}

func (c *registeredClient) ListIssues(ctx context.Context, repo Repo, filter IssueFilter, page Page) (List[Issue], error) {
	if err := c.supports(OperationListIssues); err != nil {
		return List[Issue]{}, err
	}
	return c.adapter.ListIssues(ctx, repo, filter, page)
}

func (c *registeredClient) AddComment(ctx context.Context, ref IssueRef, body string) (string, error) {
	if err := c.supports(OperationAddComment); err != nil {
		return "", err
	}
	if err := c.checkText("comment", body); err != nil {
		return "", err
	}
	return c.adapter.AddComment(ctx, ref, body)
}

func (c *registeredClient) ListComments(ctx context.Context, ref IssueRef, page Page) (List[Comment], error) {
	if err := c.supports(OperationListComments); err != nil {
		return List[Comment]{}, err
	}
	return c.adapter.ListComments(ctx, ref, page)
}

func (c *registeredClient) AddLabels(ctx context.Context, ref IssueRef, labels []string) error {
	if err := c.supports(OperationAddLabels); err != nil {
		return err
	}
	return c.adapter.AddLabels(ctx, ref, labels)
}

func (c *registeredClient) RemoveLabel(ctx context.Context, ref IssueRef, label string) error {
	if err := c.supports(OperationRemoveLabel); err != nil {
		return err
	}
	return c.adapter.RemoveLabel(ctx, ref, label)
}

func (c *registeredClient) EnsureLabel(ctx context.Context, repo Repo, label Label) (Label, bool, error) {
	if err := c.supports(OperationEnsureLabel); err != nil {
		return Label{}, false, err
	}
	return c.adapter.EnsureLabel(ctx, repo, label)
}

func (c *registeredClient) CreatePullRequest(ctx context.Context, repo Repo, req CreatePullRequestRequest) (PullRequest, error) {
	if err := c.supports(OperationCreatePullRequest); err != nil {
		return PullRequest{}, err
	}
	if err := c.checkText("body", req.Body); err != nil {
		return PullRequest{}, err
	}
	return c.adapter.CreatePullRequest(ctx, repo, req)
}

func (c *registeredClient) ReadPullRequest(ctx context.Context, ref IssueRef) (PullRequest, error) {
	if err := c.supports(OperationReadPullRequest); err != nil {
		return PullRequest{}, err
	}
	return c.adapter.ReadPullRequest(ctx, ref)
}

func (c *registeredClient) ListChangedFiles(ctx context.Context, ref IssueRef, page Page) (List[ChangedFile], error) {
	if err := c.supports(OperationListChangedFiles); err != nil {
		return List[ChangedFile]{}, err
	}
	return c.adapter.ListChangedFiles(ctx, ref, page)
}

func (c *registeredClient) GetPRState(ctx context.Context, ref IssueRef) (PRState, error) {
	if err := c.supports(OperationGetPRState); err != nil {
		return PRState{}, err
	}
	return c.adapter.GetPRState(ctx, ref)
}

func (c *registeredClient) ListCheckRuns(ctx context.Context, ref IssueRef, page Page) (List[CheckRun], error) {
	if err := c.supports(OperationListCheckRuns); err != nil {
		return List[CheckRun]{}, err
	}
	return c.adapter.ListCheckRuns(ctx, ref, page)
}

func (c *registeredClient) ListReviews(ctx context.Context, ref IssueRef, page Page) (List[Review], error) {
	if err := c.supports(OperationListReviews); err != nil {
		return List[Review]{}, err
	}
	return c.adapter.ListReviews(ctx, ref, page)
}

func (c *registeredClient) PostReviewComment(ctx context.Context, ref IssueRef, body string) error {
	if err := c.supports(OperationPostReviewComment); err != nil {
		return err
	}
	if err := c.checkText("comment", body); err != nil {
		return err
	}
	return c.adapter.PostReviewComment(ctx, ref, body)
}

func (c *registeredClient) MergePullRequest(ctx context.Context, ref IssueRef, opts MergeOptions) (MergeResult, error) {
	if err := c.supports(OperationMergePullRequest); err != nil {
		return MergeResult{}, err
	}
	return c.adapter.MergePullRequest(ctx, ref, opts)
}

func (c *registeredClient) ClosePullRequest(ctx context.Context, ref IssueRef) error {
	if err := c.supports(OperationClosePullRequest); err != nil {
		return err
	}
	return c.adapter.ClosePullRequest(ctx, ref)
}
