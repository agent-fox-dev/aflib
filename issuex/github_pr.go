package issuex

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type ghPullRequest struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	State   string `json:"state"`
	HTMLURL string `json:"html_url"`
	Draft   bool   `json:"draft"`
	Merged  bool   `json:"merged"`
	User    User   `json:"user"`
	Head    struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"base"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	ClosedAt  *time.Time `json:"closed_at,omitempty"`
	MergedAt  *time.Time `json:"merged_at,omitempty"`
}

// pullRequestState is a pull request's state in the one vocabulary every
// forge's pull requests share: merged when the forge says so by its state or
// a merged flag, or gives a merge time; else closed when it says closed; else
// open, GitLab's opened and locked and any state a forge adds included.
func pullRequestState(state string, merged bool, mergedAt *time.Time) string {
	st := strings.ToLower(strings.TrimSpace(state))
	switch {
	case st == "merged" || merged || mergedAt != nil:
		return "merged"
	case st == "closed":
		return "closed"
	}
	return "open"
}

func (g ghPullRequest) toPullRequest() PullRequest {
	state := pullRequestState(g.State, g.Merged, g.MergedAt)
	return PullRequest{
		Number:     g.Number,
		Title:      g.Title,
		Body:       g.Body,
		State:      state,
		URL:        g.HTMLURL,
		HTMLURL:    g.HTMLURL,
		Draft:      g.Draft,
		Merged:     state == "merged",
		HeadSHA:    g.Head.SHA,
		HeadBranch: g.Head.Ref,
		BaseBranch: g.Base.Ref,
		Author:     g.User,
		CreatedAt:  g.CreatedAt,
		UpdatedAt:  g.UpdatedAt,
		ClosedAt:   g.ClosedAt,
		MergedAt:   g.MergedAt,
	}
}

type ghChangedFile struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// githubFileStatus is a GitHub file status as one of the four every forge's
// changed files share: a copy is an added file, removed is deleted, renamed
// is renamed, and every other status is modified.
func githubFileStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "added", "copied":
		return "added"
	case "removed":
		return "deleted"
	case "renamed":
		return "renamed"
	}
	return "modified"
}

type ghCheckRunsResponse struct {
	CheckRuns []ghCheckRun `json:"check_runs"`
}

type ghCheckRun struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
	Output     struct {
		Summary string `json:"summary"`
	} `json:"output"`
}

// githubCheckRun is a GitHub check run's status and conclusion in the
// vocabulary every forge's check runs share. in_progress and completed are
// themselves, and every other status (queued, waiting, requested, pending)
// is queued. A completed run's success, failure, neutral, cancelled and
// skipped are themselves, timed_out, action_required and startup_failure are
// failure, stale is cancelled, and any other conclusion, or none, is "". A
// run that has not completed has no conclusion.
func githubCheckRun(status, conclusion string) (string, string) {
	switch status {
	case "in_progress":
		return status, ""
	case "completed":
	default:
		return "queued", ""
	}
	switch conclusion {
	case "success", "failure", "neutral", "cancelled", "skipped":
		return status, conclusion
	case "timed_out", "action_required", "startup_failure":
		return status, "failure"
	case "stale":
		return status, "cancelled"
	}
	return status, ""
}

// isCommitID reports whether s is a full commit id, 40 (SHA-1) or 64
// (SHA-256) lower-case hex digits: what a check-run position may carry.
func isCommitID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

type ghReview struct {
	User        User      `json:"user"`
	State       string    `json:"state"`
	Body        string    `json:"body"`
	SubmittedAt time.Time `json:"submitted_at"`
}

type ghMergeResponse struct {
	SHA     string `json:"sha"`
	Merged  bool   `json:"merged"`
	Message string `json:"message"`
}

// CreatePullRequest opens a pull request on GitHub.
func (c *githubClient) CreatePullRequest(ctx context.Context, repo Repo, req CreatePullRequestRequest) (PullRequest, error) {
	if !c.Authenticated() {
		return PullRequest{}, ErrNoToken
	}
	repo = repo.or(c.repo)
	payload := map[string]any{
		"title": req.Title,
		"body":  req.Body,
		"head":  req.Head,
		"base":  req.Base,
		"draft": req.Draft,
	}
	var raw ghPullRequest
	path := repoPath(repo) + "/pulls"
	if err := c.do(ctx, http.MethodPost, path, payload, &raw); err != nil {
		return PullRequest{}, err
	}
	out := raw.toPullRequest()
	out.Merged = false
	return out, nil
}

// ReadPullRequest retrieves pull request metadata.
func (c *githubClient) ReadPullRequest(ctx context.Context, ref IssueRef) (PullRequest, error) {
	ref.Repo = ref.Repo.or(c.repo)
	var raw ghPullRequest
	path := repoPath(ref.Repo) + fmt.Sprintf("/pulls/%d", ref.Number)
	if err := c.do(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return PullRequest{}, err
	}
	return raw.toPullRequest(), nil
}

// githubThreadScope is the scope of the read op of a thread's lists.
// GitHub numbers issues and pull requests together, so a position does not
// depend on whether the ref says the thread is a pull request.
func githubThreadScope(op string, ref IssueRef) pageScope {
	ref.IsPullRequest = false
	return threadScope(op, ref)
}

// ListChangedFiles reads one page of the files a pull request changes.
func (c *githubClient) ListChangedFiles(ctx context.Context, ref IssueRef, page Page) (List[ChangedFile], error) {
	ref.Repo = ref.Repo.or(c.repo)
	pos, err := startPage(githubThreadScope("files", ref), page)
	if err != nil {
		return List[ChangedFile]{}, err
	}
	path := repoPath(ref.Repo) + fmt.Sprintf("/pulls/%d/files?per_page=%d&page=%d", ref.Number, pos.Size, pos.Page)
	var batch []ghChangedFile
	resp, err := c.doWithResponse(ctx, http.MethodGet, path, nil, &batch)
	if err != nil {
		return List[ChangedFile]{}, err
	}
	files := make([]ChangedFile, len(batch))
	for i, f := range batch {
		files[i] = ChangedFile{
			Filename:  f.Filename,
			Status:    githubFileStatus(f.Status),
			Additions: f.Additions,
			Deletions: f.Deletions,
		}
	}
	return List[ChangedFile]{Items: files, Next: pos.next(len(batch), hasNextPage(resp))}, nil
}

// GetPRState retrieves lightweight state information for a pull request.
func (c *githubClient) GetPRState(ctx context.Context, ref IssueRef) (PRState, error) {
	ref.Repo = ref.Repo.or(c.repo)
	pr, err := c.ReadPullRequest(ctx, ref)
	if err != nil {
		return PRState{}, err
	}
	return PRState{
		Number:  pr.Number,
		State:   pr.State,
		Merged:  pr.Merged,
		HeadSHA: pr.HeadSHA,
	}, nil
}

// ClosePullRequest closes a pull request without merging.
func (c *githubClient) ClosePullRequest(ctx context.Context, ref IssueRef) error {
	if !c.Authenticated() {
		return ErrNoToken
	}
	ref.Repo = ref.Repo.or(c.repo)
	path := repoPath(ref.Repo) + fmt.Sprintf("/pulls/%d", ref.Number)
	return c.do(ctx, http.MethodPatch, path, map[string]any{"state": "closed"}, nil)
}

// ListCheckRuns reads one page of the check runs of the pull request's head
// commit. The first page reads the head and its position carries the
// commit, so a later page lists that commit's runs however the head has
// moved since, and never reads the head again. A pull request whose head the
// forge does not give has no check runs, and a position whose head is not a
// full commit id is refused before anything is sent.
func (c *githubClient) ListCheckRuns(ctx context.Context, ref IssueRef, page Page) (List[CheckRun], error) {
	ref.Repo = ref.Repo.or(c.repo)
	pos, err := startPage(githubThreadScope("check_runs", ref), page)
	if err != nil {
		return List[CheckRun]{}, err
	}
	if page.Position != "" && !isCommitID(pos.Extra) {
		return List[CheckRun]{}, fmt.Errorf("%w: the page position names no full commit id", ErrInvalidRequest)
	}
	if pos.Extra == "" {
		pr, err := c.ReadPullRequest(ctx, ref)
		if err != nil {
			return List[CheckRun]{}, err
		}
		if pr.HeadSHA == "" {
			return List[CheckRun]{Items: []CheckRun{}}, nil
		}
		pos.Extra = pr.HeadSHA
	}
	path := repoPath(ref.Repo) + "/commits/" + pathSegment(pos.Extra) + fmt.Sprintf("/check-runs?per_page=%d&page=%d", pos.Size, pos.Page)
	var batch ghCheckRunsResponse
	resp, err := c.doWithResponse(ctx, http.MethodGet, path, nil, &batch)
	if err != nil {
		return List[CheckRun]{}, err
	}
	checks := make([]CheckRun, len(batch.CheckRuns))
	for i, cr := range batch.CheckRuns {
		status, conclusion := githubCheckRun(cr.Status, cr.Conclusion)
		checks[i] = CheckRun{
			Name:       cr.Name,
			Status:     status,
			Conclusion: conclusion,
			Summary:    cr.Output.Summary,
			URL:        cr.HTMLURL,
		}
	}
	return List[CheckRun]{Items: checks, Next: pos.next(len(batch.CheckRuns), hasNextPage(resp))}, nil
}

// githubReviewStates are the review states every forge's reviews share.
var githubReviewStates = map[string]bool{"approved": true, "changes_requested": true, "commented": true, "dismissed": true}

// ListReviews reads one page of a pull request's reviews, oldest first, the
// order GitHub lists them in. Pending reviews, and reviews in a state outside
// the four every forge shares, are left out once the page is read, so a page
// may hold fewer than its size; the next position is named from the forge's
// answer as it was sent.
func (c *githubClient) ListReviews(ctx context.Context, ref IssueRef, page Page) (List[Review], error) {
	ref.Repo = ref.Repo.or(c.repo)
	pos, err := startPage(githubThreadScope("reviews", ref), page)
	if err != nil {
		return List[Review]{}, err
	}
	path := repoPath(ref.Repo) + fmt.Sprintf("/pulls/%d/reviews?per_page=%d&page=%d", ref.Number, pos.Size, pos.Page)
	var batch []ghReview
	resp, err := c.doWithResponse(ctx, http.MethodGet, path, nil, &batch)
	if err != nil {
		return List[Review]{}, err
	}
	reviews := make([]Review, 0, len(batch))
	for _, r := range batch {
		state := strings.ToLower(strings.TrimSpace(r.State))
		if !githubReviewStates[state] {
			// A pending review is one its author has not submitted; a state
			// outside the four is none a consumer can name.
			continue
		}
		reviews = append(reviews, Review{
			Author:      r.User,
			State:       state,
			Body:        r.Body,
			SubmittedAt: r.SubmittedAt,
		})
	}
	return List[Review]{Items: reviews, Next: pos.next(len(batch), hasNextPage(resp))}, nil
}

// PostReviewComment submits a top-level review comment on a pull request.
func (c *githubClient) PostReviewComment(ctx context.Context, ref IssueRef, body string) error {
	if !c.Authenticated() {
		return ErrNoToken
	}
	ref.Repo = ref.Repo.or(c.repo)
	path := repoPath(ref.Repo) + fmt.Sprintf("/pulls/%d/reviews", ref.Number)
	payload := map[string]any{
		"event": "COMMENT",
		"body":  body,
	}
	return c.do(ctx, http.MethodPost, path, payload, nil)
}

// MergePullRequest executes a merge of a pull request using explicit or repository default strategies.
func (c *githubClient) MergePullRequest(ctx context.Context, ref IssueRef, opts MergeOptions) (MergeResult, error) {
	if !c.Authenticated() {
		return MergeResult{}, ErrNoToken
	}
	ref.Repo = ref.Repo.or(c.repo)

	method := string(opts.Method)
	if opts.Method == MergeMethodDefault {
		repo, err := c.GetRepository(ctx, ref.Repo)
		if err != nil {
			return MergeResult{}, err
		}
		// A setting the forge does not report is not allowed.
		if allowed(repo.AllowMergeCommit) {
			method = "merge"
		} else if allowed(repo.AllowSquashMerge) {
			method = "squash"
		} else if allowed(repo.AllowRebaseMerge) {
			method = "rebase"
		}
	}

	payload := make(map[string]any)
	if method != "" {
		payload["merge_method"] = method
	}
	if opts.CommitTitle != "" {
		payload["commit_title"] = opts.CommitTitle
	}
	if opts.CommitMessage != "" {
		payload["commit_message"] = opts.CommitMessage
	}
	if opts.SHA != "" {
		payload["sha"] = opts.SHA
	}

	path := repoPath(ref.Repo) + fmt.Sprintf("/pulls/%d/merge", ref.Number)
	var raw ghMergeResponse
	if err := c.do(ctx, http.MethodPut, path, payload, &raw); err != nil {
		return MergeResult{}, err
	}
	return MergeResult{
		Merged:  raw.Merged,
		SHA:     raw.SHA,
		Message: raw.Message,
	}, nil
}

// allowed reports whether a merge setting is reported and allows its method.
func allowed(setting *bool) bool {
	return setting != nil && *setting
}
