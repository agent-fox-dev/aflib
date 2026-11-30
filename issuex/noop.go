package issuex

import (
	"context"
	"errors"
)

var errNoOpPR = errors.New("pull request operations require an active forge client")

// Ensure NoOpClient implements Client at compile time.
var _ Client = (*NoOpClient)(nil)

// NoOpClient is an offline, forge-disabled client implementation.
// It returns zero values for issue reads and repository info, performs silent
// no-ops for issue writes, and returns an error for pull request operations.
type NoOpClient struct{}

// NewNoOp creates a new NoOpClient satisfying the Client interface.
func NewNoOp() Client {
	return &NoOpClient{}
}

// Authenticated returns false for NoOpClient.
func (c *NoOpClient) Authenticated() bool {
	return false
}

// Close returns nil for NoOpClient.
func (c *NoOpClient) Close() error {
	return nil
}

// GetRepository returns a zero-value Repository and nil error.
func (c *NoOpClient) GetRepository(ctx context.Context, repo Repo) (Repository, error) {
	return Repository{}, nil
}

// CreateIssue performs no remote operation and returns a zero-value Issue and nil.
func (c *NoOpClient) CreateIssue(ctx context.Context, repo Repo, req CreateIssueRequest) (Issue, error) {
	return Issue{}, nil
}

// ReadIssue returns a zero-value IssueThread and nil.
func (c *NoOpClient) ReadIssue(ctx context.Context, ref IssueRef) (IssueThread, error) {
	return IssueThread{}, nil
}

// UpdateIssue performs no remote operation and returns a zero-value Issue and nil.
func (c *NoOpClient) UpdateIssue(ctx context.Context, ref IssueRef, req UpdateIssueRequest) (Issue, error) {
	return Issue{}, nil
}

// CloseIssue performs no remote operation and returns nil.
func (c *NoOpClient) CloseIssue(ctx context.Context, ref IssueRef, comment string) error {
	return nil
}

// ListIssues returns an empty List and nil.
func (c *NoOpClient) ListIssues(ctx context.Context, repo Repo, filter IssueFilter, page Page) (List[Issue], error) {
	return List[Issue]{}, nil
}

// AddComment performs no remote operation and returns an empty ID and nil.
func (c *NoOpClient) AddComment(ctx context.Context, ref IssueRef, body string) (string, error) {
	return "", nil
}

// ListComments returns an empty List and nil.
func (c *NoOpClient) ListComments(ctx context.Context, ref IssueRef, page Page) (List[Comment], error) {
	return List[Comment]{}, nil
}

// AddLabels performs no remote operation and returns nil.
func (c *NoOpClient) AddLabels(ctx context.Context, ref IssueRef, labels []string) error {
	return nil
}

// RemoveLabel performs no remote operation and returns nil.
func (c *NoOpClient) RemoveLabel(ctx context.Context, ref IssueRef, label string) error {
	return nil
}

// EnsureLabel performs no remote operation and returns label, false and nil.
func (c *NoOpClient) EnsureLabel(ctx context.Context, repo Repo, label Label) (Label, bool, error) {
	return label, false, nil
}

// CreatePullRequest returns an error indicating that PR operations require an active forge client.
func (c *NoOpClient) CreatePullRequest(ctx context.Context, repo Repo, req CreatePullRequestRequest) (PullRequest, error) {
	return PullRequest{}, errNoOpPR
}

// ReadPullRequest returns an error indicating that PR operations require an active forge client.
func (c *NoOpClient) ReadPullRequest(ctx context.Context, ref IssueRef) (PullRequest, error) {
	return PullRequest{}, errNoOpPR
}

// ListChangedFiles returns an error indicating that PR operations require an active forge client.
func (c *NoOpClient) ListChangedFiles(ctx context.Context, ref IssueRef, page Page) (List[ChangedFile], error) {
	return List[ChangedFile]{}, errNoOpPR
}

// GetPRState returns an error indicating that PR operations require an active forge client.
func (c *NoOpClient) GetPRState(ctx context.Context, ref IssueRef) (PRState, error) {
	return PRState{}, errNoOpPR
}

// ListCheckRuns returns an error indicating that PR operations require an active forge client.
func (c *NoOpClient) ListCheckRuns(ctx context.Context, ref IssueRef, page Page) (List[CheckRun], error) {
	return List[CheckRun]{}, errNoOpPR
}

// ListReviews returns an error indicating that PR operations require an active forge client.
func (c *NoOpClient) ListReviews(ctx context.Context, ref IssueRef, page Page) (List[Review], error) {
	return List[Review]{}, errNoOpPR
}

// PostReviewComment returns an error indicating that PR operations require an active forge client.
func (c *NoOpClient) PostReviewComment(ctx context.Context, ref IssueRef, body string) error {
	return errNoOpPR
}

// MergePullRequest returns an error indicating that PR operations require an active forge client.
func (c *NoOpClient) MergePullRequest(ctx context.Context, ref IssueRef, opts MergeOptions) (MergeResult, error) {
	return MergeResult{}, errNoOpPR
}

// ClosePullRequest returns an error indicating that PR operations require an active forge client.
func (c *NoOpClient) ClosePullRequest(ctx context.Context, ref IssueRef) error {
	return errNoOpPR
}
