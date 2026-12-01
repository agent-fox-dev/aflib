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

// issueState is an issue's state in the one vocabulary every forge's issues
// share: closed when the forge says closed, or merged (a merge request read
// as an issue, which GitHub's issue read reports as closed), and open for
// every other state, opened, locked and any state a forge adds included.
func issueState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "closed", "merged":
		return "closed"
	}
	return "open"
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
		State:     issueState(g.State),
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
	return List[Issue]{Items: issues, Next: pos.next(len(batch), hasNextPage(resp))}, nil
}

// AddComment posts a new comment to an issue or pull request.
func (c *githubClient) AddComment(ctx context.Context, ref IssueRef, body string) (string, error) {
	if !c.Authenticated() {
		return "", ErrNoToken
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
	pos, err := startPage(githubThreadScope("comments", ref), page)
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
	return List[Comment]{Items: batch, Next: pos.next(len(batch), hasNextPage(resp))}, nil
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

// RemoveLabel removes a label from an issue. GitHub answers 404 both when
// the issue does not carry the label and when the issue does not exist, so a
// 404 reads the issue to tell the two apart: the first is success, the
// second the read's not-found failure, and any other failure of the read is
// that failure.
func (c *githubClient) RemoveLabel(ctx context.Context, ref IssueRef, label string) error {
	if !c.Authenticated() {
		return ErrNoToken
	}
	ref.Repo = ref.Repo.or(c.repo)
	issue := repoPath(ref.Repo) + fmt.Sprintf("/issues/%d", ref.Number)
	err := c.do(ctx, http.MethodDelete, issue+"/labels/"+pathSegment(label), nil, nil)
	if err == nil || !IsNotFound(err) {
		return err
	}
	return c.do(ctx, http.MethodGet, issue, nil, nil)
}

// EnsureLabel returns the label the repository holds of the name, with true,
// sending no create; when it holds none, it creates the label and returns it
// as GitHub stored it, with false. A label is never changed here.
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
	return ensureLabel(
		func() (Label, error) {
			var held Label
			err := c.do(ctx, http.MethodGet, repoPath(repo)+"/labels/"+pathSegment(label.Name), nil, &held)
			return held, err
		},
		func() (Label, error) {
			var created Label
			err := c.do(ctx, http.MethodPost, repoPath(repo)+"/labels", payload, &created)
			return created, err
		},
		githubLabelExists)
}

// ensureLabel is EnsureLabel on every forge, from its read of the label, its
// create, and what tells a create refused because the label exists. It reads
// first, so a label that exists costs one request and is answered also to a
// credential that may not create labels. A label the read does not find
// (404) is created. A create refused because another caller created the
// label meanwhile reads it again; when that read finds none, the create's
// failure is returned. Every other failure is returned as it is.
func ensureLabel(read, create func() (Label, error), exists func(error) bool) (Label, bool, error) {
	held, err := read()
	if err == nil {
		return forgeLabel(held), true, nil
	}
	if !IsNotFound(err) {
		return Label{}, false, err
	}
	created, createErr := create()
	if createErr == nil {
		return forgeLabel(created), false, nil
	}
	if !exists(createErr) {
		return Label{}, false, createErr
	}
	held, err = read()
	switch {
	case err == nil:
		return forgeLabel(held), true, nil
	case IsNotFound(err):
		return Label{}, false, createErr
	}
	return Label{}, false, err
}

// forgeLabel is a label as a forge stored it, its colour as every forge
// reports it: without GitLab's leading # and in lower case.
func forgeLabel(l Label) Label {
	l.Color = strings.ToLower(strings.TrimPrefix(l.Color, "#"))
	return l
}

// githubLabelExists reports whether err is GitHub's answer to creating a
// label the repository holds: 422 with the field error already_exists.
// Another 422 is a label GitHub refused.
func githubLabelExists(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusUnprocessableEntity && strings.Contains(e.message, "already_exists")
}
