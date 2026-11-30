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

type gitlabIssue struct {
	ID          int    `json:"id"`
	IID         int    `json:"iid"`
	Title       string `json:"title"`
	Description string `json:"description"`
	State       string `json:"state"`
	WebURL      string `json:"web_url"`
	Author      struct {
		Username string `json:"username"`
	} `json:"author"`
	Labels    []string   `json:"labels"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	ClosedAt  *time.Time `json:"closed_at,omitempty"`
}

func (g gitlabIssue) toIssue() Issue {
	st := g.State
	if st == "opened" {
		st = "open"
	}
	return Issue{
		Number:    g.IID,
		Title:     g.Title,
		Body:      g.Description,
		State:     st,
		URL:       g.WebURL,
		HTMLURL:   g.WebURL,
		Author:    User{Login: g.Author.Username},
		Labels:    g.Labels,
		CreatedAt: g.CreatedAt,
		UpdatedAt: g.UpdatedAt,
		ClosedAt:  g.ClosedAt,
		IsPR:      false,
	}
}

type gitlabNote struct {
	ID        int       `json:"id"`
	Body      string    `json:"body"`
	System    bool      `json:"system"`
	WebURL    string    `json:"web_url"`
	CreatedAt time.Time `json:"created_at"`
	Author    struct {
		Username string `json:"username"`
	} `json:"author"`
}

// CreateIssue creates an issue on GitLab.
func (c *gitlabClient) CreateIssue(ctx context.Context, repo Repo, req CreateIssueRequest) (Issue, error) {
	if !c.Authenticated() {
		return Issue{}, ErrNoToken
	}
	if err := checkBodyLength("body", req.Body, c.MaxBodyLength()); err != nil {
		return Issue{}, err
	}
	repo = repo.or(c.repo)

	payload := map[string]any{
		"title":       req.Title,
		"description": req.Body,
	}
	if len(req.Labels) > 0 {
		payload["labels"] = strings.Join(req.Labels, ",")
	}

	path := fmt.Sprintf("/projects/%s/issues", projectPath(repo))
	var raw gitlabIssue
	if err := c.do(ctx, http.MethodPost, path, payload, &raw); err != nil {
		return Issue{}, err
	}
	return raw.toIssue(), nil
}

// ReadIssue reads an issue or merge request by iid with the first page of
// its comments, 100 of them, and the position that continues them.
func (c *gitlabClient) ReadIssue(ctx context.Context, ref IssueRef) (IssueThread, error) {
	ref.Repo = ref.Repo.or(c.repo)

	path := fmt.Sprintf("/projects/%s/%s/%d", projectPath(ref.Repo), threadKind(ref), ref.Number)
	var raw gitlabIssue
	if err := c.do(ctx, http.MethodGet, path, nil, &raw); err != nil {
		if IsNotFound(err) && !c.Authenticated() {
			return IssueThread{}, fmt.Errorf("%w: issue or project may be private and require setting GITLAB_TOKEN: %w", ErrNotFound, err)
		}
		return IssueThread{}, err
	}

	issue := raw.toIssue()
	issue.IsPR = issue.IsPR || ref.IsPullRequest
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
func (c *gitlabClient) UpdateIssue(ctx context.Context, ref IssueRef, req UpdateIssueRequest) (Issue, error) {
	if !c.Authenticated() {
		return Issue{}, ErrNoToken
	}
	if err := req.check(); err != nil {
		return Issue{}, err
	}
	// GitLab takes assignees by user id, not by name, so they are never
	// sent; an update that would send nothing else is refused.
	if req.Title == nil && req.Body == nil && req.State == nil && req.Labels == nil {
		return Issue{}, fmt.Errorf("%w: gitlab does not take assignees by name, and the update sets nothing but assignees", ErrUnsupportedForge)
	}
	if req.Body != nil {
		if err := checkBodyLength("body", *req.Body, c.MaxBodyLength()); err != nil {
			return Issue{}, err
		}
	}
	ref.Repo = ref.Repo.or(c.repo)

	// A set field is sent even when empty: an empty description clears the
	// body and an empty labels value removes every label.
	payload := make(map[string]any)
	if req.Title != nil {
		payload["title"] = *req.Title
	}
	if req.Body != nil {
		payload["description"] = *req.Body
	}
	if req.State != nil {
		event := "reopen"
		if *req.State == "closed" {
			event = "close"
		}
		payload["state_event"] = event
	}
	if req.Labels != nil {
		payload["labels"] = strings.Join(*req.Labels, ",")
	}

	path := fmt.Sprintf("/projects/%s/%s/%d", projectPath(ref.Repo), threadKind(ref), ref.Number)
	var raw gitlabIssue
	if err := c.do(ctx, http.MethodPut, path, payload, &raw); err != nil {
		return Issue{}, err
	}
	return raw.toIssue(), nil
}

// CloseIssue closes an issue with an optional closing comment.
func (c *gitlabClient) CloseIssue(ctx context.Context, ref IssueRef, comment string) error {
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

	payload := map[string]any{"state_event": "close"}
	path := fmt.Sprintf("/projects/%s/%s/%d", projectPath(ref.Repo), threadKind(ref), ref.Number)
	err := c.do(ctx, http.MethodPut, path, payload, nil)
	return err
}

// gitlabIssueStates are GitLab's names of the filter's states.
var gitlabIssueStates = map[string]string{"open": "opened", "closed": "closed", "all": "all"}

// ListIssues reads one page of the project's issues the filter selects, in
// GitLab's terms: state opened for open, order_by created_at or updated_at,
// and sort for the direction.
func (c *gitlabClient) ListIssues(ctx context.Context, repo Repo, filter IssueFilter, page Page) (List[Issue], error) {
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
	q.Set("state", gitlabIssueStates[filter.State])
	q.Set("order_by", filter.Sort+"_at")
	q.Set("sort", filter.Direction)
	if len(filter.Labels) > 0 {
		q.Set("labels", strings.Join(filter.Labels, ","))
	}
	if filter.Assignee != "" {
		q.Set("assignee_username", filter.Assignee)
	}
	q.Set("per_page", strconv.Itoa(pos.Size))
	q.Set("page", strconv.Itoa(pos.Page))
	path := fmt.Sprintf("/projects/%s/issues?%s", projectPath(repo), q.Encode())
	var batch []gitlabIssue
	resp, err := c.doWithResponse(ctx, http.MethodGet, path, nil, &batch)
	if err != nil {
		return List[Issue]{}, err
	}
	issues := make([]Issue, 0, len(batch))
	for _, item := range batch {
		issues = append(issues, item.toIssue())
	}
	return List[Issue]{Items: issues, Next: pos.next(len(batch), gitlabHasNextPage(resp))}, nil
}

// gitlabHasNextPage reports whether GitLab announced a page after resp's:
// it leaves X-Next-Page empty on the last one.
func gitlabHasNextPage(resp *http.Response) bool {
	return resp != nil && resp.Header.Get("X-Next-Page") != ""
}

// AddComment posts a new note (comment) to an issue.
func (c *gitlabClient) AddComment(ctx context.Context, ref IssueRef, body string) (string, error) {
	if !c.Authenticated() {
		return "", ErrNoToken
	}
	if err := checkBodyLength("comment", body, c.MaxBodyLength()); err != nil {
		return "", err
	}
	ref.Repo = ref.Repo.or(c.repo)

	payload := map[string]any{"body": body}
	path := fmt.Sprintf("/projects/%s/%s/%d/notes", projectPath(ref.Repo), threadKind(ref), ref.Number)
	var note gitlabNote
	if err := c.do(ctx, http.MethodPost, path, payload, &note); err != nil {
		return "", err
	}

	if note.WebURL != "" {
		return note.WebURL, nil
	}
	return c.noteURL(ref, note.ID), nil
}

// noteURL builds {issue web URL}#note_{id} for a note. GitLab's Notes API
// returns no web_url, so this is the URL a real instance gets. The web host is
// the API base URL without its /api/v4 suffix, which the GitLab adapter guarantees.
func (c *gitlabClient) noteURL(ref IssueRef, id int) string {
	webURL := strings.TrimSuffix(c.baseURL, "/api/v4")
	return fmt.Sprintf("%s/%s/-/%s/%d#note_%d", webURL, ref.Repo.String(), threadKind(ref), ref.Number, id)
}

// threadKind is the API collection a thread lives in. GitLab numbers issues
// and merge requests separately, so issue 5 and merge request 5 are two
// threads, and a merge-request ref sent to the issue endpoint names the
// wrong one.
func threadKind(ref IssueRef) string {
	if ref.IsPullRequest {
		return "merge_requests"
	}
	return "issues"
}

// ListComments reads one page of the notes of an issue or merge request,
// oldest first, and leaves out GitLab's system notes, so a page may hold
// fewer comments than its size.
func (c *gitlabClient) ListComments(ctx context.Context, ref IssueRef, page Page) (List[Comment], error) {
	ref.Repo = ref.Repo.or(c.repo)
	pos, err := startPage(threadScope("comments", ref), page)
	if err != nil {
		return List[Comment]{}, err
	}
	path := fmt.Sprintf("/projects/%s/%s/%d/notes?per_page=%d&page=%d&sort=asc&order_by=created_at",
		projectPath(ref.Repo), threadKind(ref), ref.Number, pos.Size, pos.Page)
	var batch []gitlabNote
	resp, err := c.doWithResponse(ctx, http.MethodGet, path, nil, &batch)
	if err != nil {
		return List[Comment]{}, err
	}
	comments := make([]Comment, 0, len(batch))
	for _, n := range batch {
		if n.System {
			continue
		}
		htmlURL := n.WebURL
		if htmlURL == "" {
			htmlURL = c.noteURL(ref, n.ID)
		}
		comments = append(comments, Comment{
			Body:      n.Body,
			User:      User{Login: n.Author.Username},
			CreatedAt: n.CreatedAt,
			HTMLURL:   htmlURL,
		})
	}
	return List[Comment]{Items: comments, Next: pos.next(len(batch), gitlabHasNextPage(resp))}, nil
}

// AddLabels adds one or more labels to an issue.
func (c *gitlabClient) AddLabels(ctx context.Context, ref IssueRef, labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	if !c.Authenticated() {
		return ErrNoToken
	}
	ref.Repo = ref.Repo.or(c.repo)

	payload := map[string]any{"add_labels": strings.Join(labels, ",")}
	path := fmt.Sprintf("/projects/%s/%s/%d", projectPath(ref.Repo), threadKind(ref), ref.Number)
	err := c.do(ctx, http.MethodPut, path, payload, nil)
	return err
}

// RemoveLabel removes a label from an issue, succeeding idempotently.
func (c *gitlabClient) RemoveLabel(ctx context.Context, ref IssueRef, label string) error {
	if !c.Authenticated() {
		return ErrNoToken
	}
	ref.Repo = ref.Repo.or(c.repo)

	payload := map[string]any{"remove_labels": label}
	path := fmt.Sprintf("/projects/%s/%s/%d", projectPath(ref.Repo), threadKind(ref), ref.Number)
	err := c.do(ctx, http.MethodPut, path, payload, nil)
	return err
}

// EnsureLabel creates the label in the project and returns it as GitLab
// stored it, with false. When the project already holds a label of the name,
// also one another caller created a moment before, it reads that label by its
// title and returns it unchanged, with true: a label is never changed here.
// GitLab requires a colour, which it takes with a leading #.
func (c *gitlabClient) EnsureLabel(ctx context.Context, repo Repo, label Label) (Label, bool, error) {
	if !c.Authenticated() {
		return Label{}, false, ErrNoToken
	}
	repo = repo.or(c.repo)

	color := label.Color
	if !strings.HasPrefix(color, "#") {
		color = "#" + color
	}
	payload := map[string]any{
		"name":  label.Name,
		"color": color,
	}
	if label.Description != "" {
		payload["description"] = label.Description
	}

	var created Label
	err := c.do(ctx, http.MethodPost, fmt.Sprintf("/projects/%s/labels", projectPath(repo)), payload, &created)
	if err == nil {
		return created, false, nil
	}
	if !gitlabLabelExists(err) {
		return Label{}, false, err
	}
	var held Label
	path := fmt.Sprintf("/projects/%s/labels/%s", projectPath(repo), pathSegment(label.Name))
	if err := c.do(ctx, http.MethodGet, path, nil, &held); err != nil {
		return Label{}, false, err
	}
	return held, true, nil
}

// gitlabLabelExists reports whether err is GitLab's answer to creating a
// label the project holds: a conflict, or 400 saying it already exists. The
// same words in another refusal, such as a 403, are that refusal.
func gitlabLabelExists(err error) bool {
	var e *Error
	if !errors.As(err, &e) || e.Kind != KindStatus {
		return false
	}
	return IsConflict(e) ||
		e.Status == http.StatusBadRequest && strings.Contains(strings.ToLower(e.message), "already exists")
}
