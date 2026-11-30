package issuex

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type ghIssue struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	State   string `json:"state"`
	HTMLURL string `json:"html_url"`
	User    User   `json:"user"`
	Labels  []struct {
		Name string `json:"name"`
	} `json:"labels"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	PullRequest *struct {
		URL     string `json:"url,omitempty"`
		HTMLURL string `json:"html_url,omitempty"`
	} `json:"pull_request,omitempty"`
}

func (g ghIssue) toIssue() Issue {
	var labelNames []string
	if len(g.Labels) > 0 {
		labelNames = make([]string, 0, len(g.Labels))
		for _, l := range g.Labels {
			if l.Name != "" {
				labelNames = append(labelNames, l.Name)
			}
		}
	}
	return Issue{
		Number:    g.Number,
		Title:     g.Title,
		Body:      g.Body,
		State:     g.State,
		URL:       g.HTMLURL,
		HTMLURL:   g.HTMLURL,
		Author:    g.User,
		Labels:    labelNames,
		CreatedAt: g.CreatedAt,
		UpdatedAt: g.UpdatedAt,
		ClosedAt:  g.ClosedAt,
		IsPR:      g.PullRequest != nil,
	}
}

// CreateIssue creates a new issue in the repository.
func (c *githubClient) CreateIssue(ctx context.Context, repo Repo, req CreateIssueRequest) (Issue, error) {
	if !c.Authenticated() {
		return Issue{}, ErrNoToken
	}
	if err := checkBodyLength("body", req.Body, c.MaxBodyLength()); err != nil {
		return Issue{}, err
	}
	repo = repo.or(c.repo)
	payload := map[string]any{
		"title": req.Title,
		"body":  req.Body,
	}
	if len(req.Labels) > 0 {
		payload["labels"] = req.Labels
	}
	if len(req.Assignees) > 0 {
		payload["assignees"] = req.Assignees
	}
	var raw ghIssue
	path := repoPath(repo) + "/issues"
	if err := c.do(ctx, http.MethodPost, path, payload, &raw); err != nil {
		return Issue{}, err
	}
	out := raw.toIssue()
	out.IsPR = false
	return out, nil
}

// ReadIssue retrieves an issue by number with the first page of its
// comments, 100 of them, and the position that continues them.
func (c *githubClient) ReadIssue(ctx context.Context, ref IssueRef) (IssueThread, error) {
	ref.Repo = ref.Repo.or(c.repo)
	var raw ghIssue
	path := repoPath(ref.Repo) + fmt.Sprintf("/issues/%d", ref.Number)
	if err := c.do(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return IssueThread{}, err
	}
	issue := raw.toIssue()
	cmts, cErr := c.ListComments(ctx, ref, Page{Size: maxPageSize})
	if cErr != nil {
		return IssueThread{
			Issue:       issue,
			CommentsErr: cErr,
		}, nil
	}
	return IssueThread{
		Issue:        issue,
		Comments:     cmts.Items,
		CommentsNext: cmts.Next,
	}, nil
}

// UpdateIssue updates fields on an existing issue.
func (c *githubClient) UpdateIssue(ctx context.Context, ref IssueRef, req UpdateIssueRequest) (Issue, error) {
	if !c.Authenticated() {
		return Issue{}, ErrNoToken
	}
	if err := req.check(); err != nil {
		return Issue{}, err
	}
	if req.Body != nil {
		if err := checkBodyLength("body", *req.Body, c.MaxBodyLength()); err != nil {
			return Issue{}, err
		}
	}
	ref.Repo = ref.Repo.or(c.repo)
	// A set field is sent even when empty: GitHub clears the body, and
	// removes every label or assignee, on an empty value.
	payload := make(map[string]any)
	if req.Title != nil {
		payload["title"] = *req.Title
	}
	if req.Body != nil {
		payload["body"] = *req.Body
	}
	if req.State != nil {
		payload["state"] = *req.State
	}
	if req.Labels != nil {
		payload["labels"] = emptyIfNil(*req.Labels)
	}
	if req.Assignees != nil {
		payload["assignees"] = emptyIfNil(*req.Assignees)
	}
	var raw ghIssue
	path := repoPath(ref.Repo) + fmt.Sprintf("/issues/%d", ref.Number)
	if err := c.do(ctx, http.MethodPatch, path, payload, &raw); err != nil {
		return Issue{}, err
	}
	return raw.toIssue(), nil
}

// emptyIfNil is l, or an empty list when l is nil, so that it is sent as []
// and not as null.
func emptyIfNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// CloseIssue closes an issue with an optional closing comment.
func (c *githubClient) CloseIssue(ctx context.Context, ref IssueRef, comment string) error {
	if !c.Authenticated() {
		return ErrNoToken
	}
	if err := checkBodyLength("comment", comment, c.MaxBodyLength()); err != nil {
		return err
	}
	ref.Repo = ref.Repo.or(c.repo)
	if comment != "" {
		if _, err := c.AddComment(ctx, ref, comment); err != nil {
			return err
		}
	}
	payload := map[string]any{"state": "closed"}
	path := repoPath(ref.Repo) + fmt.Sprintf("/issues/%d", ref.Number)
	return c.do(ctx, http.MethodPatch, path, payload, nil)
}

// ListIssues reads one page of the repository's issues the filter selects.
// GitHub's issue list holds pull requests too; they are left out, so a page
// may hold fewer issues than its size, or none, and still have a next one.
func (c *githubClient) ListIssues(ctx context.Context, repo Repo, filter IssueFilter, page Page) (List[Issue], error) {
	repo = repo.or(c.repo)
	filter, err := checkFilter(filter)
	if err != nil {
		return List[Issue]{}, err
	}
	pos, err := startPage(issuesScope(repo, filter), page)
	if err != nil {
		return List[Issue]{}, err
	}

	q := make(url.Values)
	q.Set("state", filter.State)
	q.Set("sort", filter.Sort)
	q.Set("direction", filter.Direction)
	if len(filter.Labels) > 0 {
		q.Set("labels", strings.Join(filter.Labels, ","))
	}
	if filter.Assignee != "" {
		q.Set("assignee", filter.Assignee)
	}
	q.Set("per_page", strconv.Itoa(pos.Size))
	q.Set("page", strconv.Itoa(pos.Page))
	path := repoPath(repo) + "/issues?" + q.Encode()
	var batch []ghIssue
	resp, err := c.doWithResponse(ctx, http.MethodGet, path, nil, &batch)
	if err != nil {
		return List[Issue]{}, err
	}
	issues := make([]Issue, 0, len(batch))
	for _, item := range batch {
		if item.PullRequest == nil {
			issues = append(issues, item.toIssue())
		}
	}
	return List[Issue]{Items: issues, Next: pos.next(hasNextPage(resp))}, nil
}

// AddComment posts a new comment to an issue or pull request.
func (c *githubClient) AddComment(ctx context.Context, ref IssueRef, body string) (string, error) {
	if !c.Authenticated() {
		return "", ErrNoToken
	}
	if err := checkBodyLength("comment", body, c.MaxBodyLength()); err != nil {
		return "", err
	}
	ref.Repo = ref.Repo.or(c.repo)
	payload := map[string]any{"body": body}
	path := repoPath(ref.Repo) + fmt.Sprintf("/issues/%d/comments", ref.Number)
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	if err := c.do(ctx, http.MethodPost, path, payload, &out); err != nil {
		return "", err
	}
	return out.HTMLURL, nil
}

// ListComments reads one page of the comments of an issue or pull request,
// oldest first, GitHub's order for them.
func (c *githubClient) ListComments(ctx context.Context, ref IssueRef, page Page) (List[Comment], error) {
	ref.Repo = ref.Repo.or(c.repo)
	// GitHub numbers issues and pull requests together, and their comments
	// are one list, so the position does not depend on which ref names.
	thread := ref
	thread.IsPullRequest = false
	pos, err := startPage(threadScope("comments", thread), page)
	if err != nil {
		return List[Comment]{}, err
	}
	path := repoPath(ref.Repo) + fmt.Sprintf("/issues/%d/comments?per_page=%d&page=%d", ref.Number, pos.Size, pos.Page)
	var batch []Comment
	resp, err := c.doWithResponse(ctx, http.MethodGet, path, nil, &batch)
	if err != nil {
		return List[Comment]{}, err
	}
	if batch == nil {
		batch = []Comment{}
	}
	return List[Comment]{Items: batch, Next: pos.next(hasNextPage(resp))}, nil
}

// AddLabels adds one or more labels to an issue.
func (c *githubClient) AddLabels(ctx context.Context, ref IssueRef, labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	if !c.Authenticated() {
		return ErrNoToken
	}
	ref.Repo = ref.Repo.or(c.repo)
	payload := map[string]any{"labels": labels}
	path := repoPath(ref.Repo) + fmt.Sprintf("/issues/%d/labels", ref.Number)
	return c.do(ctx, http.MethodPost, path, payload, nil)
}

// RemoveLabel removes a label from an issue, treating 404 as success.
func (c *githubClient) RemoveLabel(ctx context.Context, ref IssueRef, label string) error {
	if !c.Authenticated() {
		return ErrNoToken
	}
	ref.Repo = ref.Repo.or(c.repo)
	path := repoPath(ref.Repo) + fmt.Sprintf("/issues/%d/labels/", ref.Number) + pathSegment(label)
	if err := c.do(ctx, http.MethodDelete, path, nil, nil); err != nil && !IsNotFound(err) {
		return err
	}
	return nil
}

// EnsureLabel creates the label in the repository and returns it as GitHub
// stored it, with false. When the repository already holds a label of the
// name, also one another caller created a moment before, it reads that label
// and returns it unchanged, with true: a label is never changed here.
func (c *githubClient) EnsureLabel(ctx context.Context, repo Repo, label Label) (Label, bool, error) {
	if !c.Authenticated() {
		return Label{}, false, ErrNoToken
	}
	repo = repo.or(c.repo)
	payload := map[string]any{
		"name": label.Name,
	}
	if color := strings.TrimPrefix(label.Color, "#"); color != "" {
		payload["color"] = color
	}
	if label.Description != "" {
		payload["description"] = label.Description
	}
	var created Label
	err := c.do(ctx, http.MethodPost, repoPath(repo)+"/labels", payload, &created)
	if err == nil {
		return created, false, nil
	}
	if !githubLabelExists(err) {
		return Label{}, false, err
	}
	var held Label
	if err := c.do(ctx, http.MethodGet, repoPath(repo)+"/labels/"+pathSegment(label.Name), nil, &held); err != nil {
		return Label{}, false, err
	}
	return held, true, nil
}

// githubLabelExists reports whether err is GitHub's answer to creating a
// label the repository holds: 422 with the field error already_exists.
// Another 422 is a label GitHub refused.
func githubLabelExists(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusUnprocessableEntity && strings.Contains(e.message, "already_exists")
}
