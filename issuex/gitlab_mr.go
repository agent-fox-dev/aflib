package issuex

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type gitlabMergeRequest struct {
	ID             int    `json:"id"`
	IID            int    `json:"iid"`
	Title          string `json:"title"`
	Description    string `json:"description"`
	State          string `json:"state"`
	Draft          bool   `json:"draft"`
	WorkInProgress bool   `json:"work_in_progress"`
	SourceBranch   string `json:"source_branch"`
	TargetBranch   string `json:"target_branch"`
	SHA            string `json:"sha"`
	WebURL         string `json:"web_url"`
	Author         struct {
		Username string `json:"username"`
	} `json:"author"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	MergedAt  *time.Time `json:"merged_at,omitempty"`
	ClosedAt  *time.Time `json:"closed_at,omitempty"`
}

func (g gitlabMergeRequest) toPullRequest() PullRequest {
	st := pullRequestState(g.State, false, g.MergedAt)
	draft := g.Draft || g.WorkInProgress
	return PullRequest{
		Number:     g.IID,
		Title:      g.Title,
		Body:       g.Description,
		State:      st,
		URL:        g.WebURL,
		HTMLURL:    g.WebURL,
		Draft:      draft,
		Merged:     st == "merged",
		HeadSHA:    g.SHA,
		HeadBranch: g.SourceBranch,
		BaseBranch: g.TargetBranch,
		Author:     User{Login: g.Author.Username},
		CreatedAt:  g.CreatedAt,
		UpdatedAt:  g.UpdatedAt,
		ClosedAt:   g.ClosedAt,
		MergedAt:   g.MergedAt,
	}
}

type gitlabDiff struct {
	OldPath     string `json:"old_path"`
	NewPath     string `json:"new_path"`
	NewFile     bool   `json:"new_file"`
	DeletedFile bool   `json:"deleted_file"`
	RenamedFile bool   `json:"renamed_file"`
	Diff        string `json:"diff"`
}

// toChangedFile names the file by its path after the change (before it, for
// a deleted file), takes its status from the diff's flags, new_file before
// deleted_file before renamed_file, and counts the diff's added and removed
// lines. GitLab's diff text holds no file headers, so a +++ or --- line is
// a header only before the first hunk header (@@); after it, or in a diff
// without one, it is a line whose text starts with ++ or --.
func (d gitlabDiff) toChangedFile() ChangedFile {
	filename := d.NewPath
	if d.DeletedFile && d.OldPath != "" {
		filename = d.OldPath
	} else if filename == "" {
		filename = d.OldPath
	}

	status := "modified"
	switch {
	case d.NewFile:
		status = "added"
	case d.DeletedFile:
		status = "deleted"
	case d.RenamedFile:
		status = "renamed"
	}

	var additions, deletions int
	inHunk := !strings.HasPrefix(d.Diff, "@@") && !strings.Contains(d.Diff, "\n@@")
	for line := range strings.SplitSeq(d.Diff, "\n") {
		if strings.HasPrefix(line, "@@") {
			inHunk = true
			continue
		}
		if !inHunk && (strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---")) {
			continue
		}
		if strings.HasPrefix(line, "+") {
			additions++
		} else if strings.HasPrefix(line, "-") {
			deletions++
		}
	}

	return ChangedFile{
		Filename:  filename,
		Status:    status,
		Additions: additions,
		Deletions: deletions,
	}
}

type gitlabPipeline struct {
	ID     int    `json:"id"`
	Status string `json:"status"`
}

type gitlabJob struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	Stage        string `json:"stage"`
	Status       string `json:"status"`
	AllowFailure bool   `json:"allow_failure"`
	WebURL       string `json:"web_url"`
}

// toCheckRun is the job as a check run in the vocabulary every forge's
// check runs share: running is in_progress; success, failed, canceled and
// skipped are completed with conclusion success, failure, cancelled and
// skipped, a failed job allowed to fail neutral; every other status
// (created, pending, preparing, waiting_for_resource, manual, scheduled and
// any status GitLab adds) is queued. GitLab gives a job no summary.
func (job gitlabJob) toCheckRun() CheckRun {
	status, conclusion := "queued", ""
	switch strings.ToLower(strings.TrimSpace(job.Status)) {
	case "running":
		status = "in_progress"
	case "success":
		status, conclusion = "completed", "success"
	case "failed":
		status, conclusion = "completed", "failure"
		if job.AllowFailure {
			conclusion = "neutral"
		}
	case "canceled":
		status, conclusion = "completed", "cancelled"
	case "skipped":
		status, conclusion = "completed", "skipped"
	}
	return CheckRun{
		Name:       job.Name,
		Status:     status,
		Conclusion: conclusion,
		URL:        job.WebURL,
	}
}

// isPipelineID reports whether s is a pipeline id as GitLab gives one: a
// positive decimal integer without sign or leading zero, what a check-run
// position may carry.
func isPipelineID(s string) bool {
	if s == "" || s[0] == '0' {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

type gitlabApprovalsResponse struct {
	ApprovedBy []struct {
		User struct {
			Username string `json:"username"`
		} `json:"user"`
	} `json:"approved_by"`
}

type gitlabMergeResponse struct {
	SHA            string `json:"sha"`
	MergeCommitSHA string `json:"merge_commit_sha"`
}

// CreatePullRequest opens a new merge request on GitLab.
func (c *gitlabClient) CreatePullRequest(ctx context.Context, repo Repo, req CreatePullRequestRequest) (PullRequest, error) {
	if !c.Authenticated() {
		return PullRequest{}, ErrNoToken
	}
	repo = repo.or(c.repo)

	title := req.Title
	if req.Draft && !strings.HasPrefix(title, "Draft: ") {
		title = "Draft: " + title
	}

	payload := map[string]any{
		"source_branch": req.Head,
		"target_branch": req.Base,
		"title":         title,
		"description":   req.Body,
	}

	path := fmt.Sprintf("/projects/%s/merge_requests", projectPath(repo))
	var raw gitlabMergeRequest
	if err := c.do(ctx, http.MethodPost, path, payload, &raw); err != nil {
		return PullRequest{}, err
	}
	out := raw.toPullRequest()
	out.Merged = false
	return out, nil
}

// ReadPullRequest retrieves merge request metadata by MR iid.
func (c *gitlabClient) ReadPullRequest(ctx context.Context, ref IssueRef) (PullRequest, error) {
	ref.Repo = ref.Repo.or(c.repo)

	path := fmt.Sprintf("/projects/%s/merge_requests/%d", projectPath(ref.Repo), ref.Number)
	var raw gitlabMergeRequest
	if err := c.do(ctx, http.MethodGet, path, nil, &raw); err != nil {
		if IsNotFound(err) && !c.Authenticated() {
			return PullRequest{}, fmt.Errorf("%w: repository or merge request may be private and require setting GITLAB_TOKEN: %w", ErrNotFound, err)
		}
		return PullRequest{}, err
	}
	return raw.toPullRequest(), nil
}

// ListChangedFiles reads one page of the files a merge request changes,
// from its diffs.
func (c *gitlabClient) ListChangedFiles(ctx context.Context, ref IssueRef, page Page) (List[ChangedFile], error) {
	ref.Repo = ref.Repo.or(c.repo)
	pos, err := startPage(threadScope("files", ref), page)
	if err != nil {
		return List[ChangedFile]{}, err
	}
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/diffs?per_page=%d&page=%d", projectPath(ref.Repo), ref.Number, pos.Size, pos.Page)
	var batch []gitlabDiff
	resp, err := c.doWithResponse(ctx, http.MethodGet, path, nil, &batch)
	if err != nil {
		return List[ChangedFile]{}, err
	}
	files := make([]ChangedFile, len(batch))
	for i, d := range batch {
		files[i] = d.toChangedFile()
	}
	return List[ChangedFile]{Items: files, Next: pos.next(len(batch), gitlabHasNextPage(resp))}, nil
}

// GetPRState retrieves lightweight state information for a merge request.
func (c *gitlabClient) GetPRState(ctx context.Context, ref IssueRef) (PRState, error) {
	ref.Repo = ref.Repo.or(c.repo)

	path := fmt.Sprintf("/projects/%s/merge_requests/%d", projectPath(ref.Repo), ref.Number)
	var raw gitlabMergeRequest
	if err := c.do(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return PRState{}, err
	}

	pr := raw.toPullRequest()
	return PRState{
		Number:  pr.Number,
		State:   pr.State,
		Merged:  pr.Merged,
		HeadSHA: pr.HeadSHA,
	}, nil
}

// ClosePullRequest closes a merge request without merging.
func (c *gitlabClient) ClosePullRequest(ctx context.Context, ref IssueRef) error {
	if !c.Authenticated() {
		return ErrNoToken
	}
	ref.Repo = ref.Repo.or(c.repo)

	path := fmt.Sprintf("/projects/%s/merge_requests/%d", projectPath(ref.Repo), ref.Number)
	err := c.do(ctx, http.MethodPut, path, map[string]any{"state_event": "close"}, nil)
	return err
}

// ListCheckRuns reads one page of the jobs of the merge request's latest
// pipeline, as check runs. The first page reads which pipeline is the latest
// and its position carries it, so a later page lists that pipeline's jobs
// however many pipelines have started since, and never reads the merge
// request's pipelines again. A merge request without a pipeline has no check
// runs, and a position whose pipeline is not a pipeline id is refused before
// anything is sent.
func (c *gitlabClient) ListCheckRuns(ctx context.Context, ref IssueRef, page Page) (List[CheckRun], error) {
	ref.Repo = ref.Repo.or(c.repo)
	pos, err := startPage(threadScope("check_runs", ref), page)
	if err != nil {
		return List[CheckRun]{}, err
	}
	if page.Position != "" && !isPipelineID(pos.Extra) {
		return List[CheckRun]{}, fmt.Errorf("%w: the page position names no pipeline", ErrInvalidRequest)
	}
	if pos.Extra == "" {
		path := fmt.Sprintf("/projects/%s/merge_requests/%d/pipelines?per_page=1", projectPath(ref.Repo), ref.Number)
		var pipelines []gitlabPipeline
		if err := c.do(ctx, http.MethodGet, path, nil, &pipelines); err != nil {
			return List[CheckRun]{}, err
		}
		if len(pipelines) == 0 {
			return List[CheckRun]{Items: []CheckRun{}}, nil
		}
		pos.Extra = strconv.Itoa(pipelines[0].ID)
	}
	path := fmt.Sprintf("/projects/%s/pipelines/%s/jobs?per_page=%d&page=%d", projectPath(ref.Repo), pathSegment(pos.Extra), pos.Size, pos.Page)
	var jobs []gitlabJob
	resp, err := c.doWithResponse(ctx, http.MethodGet, path, nil, &jobs)
	if err != nil {
		return List[CheckRun]{}, err
	}
	checks := make([]CheckRun, len(jobs))
	for i, job := range jobs {
		checks[i] = job.toCheckRun()
	}
	return List[CheckRun]{Items: checks, Next: pos.next(len(jobs), gitlabHasNextPage(resp))}, nil
}

// reviewNotes is the prefix of the Extra of a review position in its notes,
// followed by the size of the note pages it reads. Before the notes, Extra
// is how many approvals earlier pages listed.
const reviewNotes = "notes:"

// ListReviews reads one page of a merge request's reviews: first its
// approvals, which carry no time, then its notes that are not system notes,
// oldest first. The approvals are one answer the forge does not page, so
// their pages are cut from it, size to a page. The page where they end is
// filled with the notes of the first note page of the places left (L), and
// the notes continue in pages of L, so no page holds more than its size.
// When the approvals fill their last page exactly, a next page is named only
// when the merge request has a note, and the notes continue in pages of the
// page size. A note page holds fewer reviews than its size where system
// notes are left out.
func (c *gitlabClient) ListReviews(ctx context.Context, ref IssueRef, page Page) (List[Review], error) {
	ref.Repo = ref.Repo.or(c.repo)
	pos, err := startPage(threadScope("reviews", ref), page)
	if err != nil {
		return List[Review]{}, err
	}
	if size, ok := strings.CutPrefix(pos.Extra, reviewNotes); ok {
		n, err := strconv.Atoi(size)
		if err != nil || n < 1 || n > pos.Size || strconv.Itoa(n) != size {
			return List[Review]{}, fmt.Errorf("%w: the page position names no note page size", ErrInvalidRequest)
		}
		return c.reviewNotes(ctx, ref, pos, n, nil)
	}

	listed := 0
	if pos.Extra != "" {
		n, err := strconv.Atoi(pos.Extra)
		if err != nil || n < 1 || strconv.Itoa(n) != pos.Extra {
			return List[Review]{}, fmt.Errorf("%w: the page position names no count of approvals", ErrInvalidRequest)
		}
		listed = n
	}
	approvals, err := c.approvals(ctx, ref)
	if err != nil {
		return List[Review]{}, err
	}
	rest := approvals[min(listed, len(approvals)):]
	n := min(len(rest), pos.Size)
	items := rest[:n]
	if n < len(rest) {
		next := pos
		next.Extra = strconv.Itoa(listed + n)
		return List[Review]{Items: items, Next: next.String()}, nil
	}

	// The approvals end on this page. With places left, the notes fill
	// them; without, the notes start on the next page, if there are any.
	if left := pos.Size - n; left > 0 {
		pos.Page = 1
		return c.reviewNotes(ctx, ref, pos, left, items)
	}
	probe, err := c.notesPage(ctx, ref, 1, 1)
	if err != nil {
		return List[Review]{}, err
	}
	var next string
	if len(probe.notes) > 0 {
		at := pos
		at.Page = 1
		at.Extra = reviewNotes + strconv.Itoa(pos.Size)
		next = at.String()
	}
	return List[Review]{Items: items, Next: next}, nil
}

// reviewNotes reads note page pos.Page of size as reviews, after the reviews
// before, and names the note page after it when the forge names one.
func (c *gitlabClient) reviewNotes(ctx context.Context, ref IssueRef, pos position, size int, before []Review) (List[Review], error) {
	p, err := c.notesPage(ctx, ref, pos.Page, size)
	if err != nil {
		return List[Review]{}, err
	}
	reviews := append(make([]Review, 0, len(before)+len(p.notes)), before...)
	for _, n := range p.notes {
		if n.System {
			continue
		}
		reviews = append(reviews, Review{
			Author:      User{Login: n.Author.Username},
			State:       "commented",
			Body:        n.Body,
			SubmittedAt: n.CreatedAt,
		})
	}
	pos.Extra = reviewNotes + strconv.Itoa(size)
	return List[Review]{Items: reviews, Next: pos.next(len(p.notes), p.more)}, nil
}

// gitlabNotesPage is one page of a merge request's notes as the forge
// answered it, system notes included, and whether it named a next page.
type gitlabNotesPage struct {
	notes []gitlabNote
	more  bool
}

// notesPage reads page of a merge request's notes, size to a page, oldest
// first.
func (c *gitlabClient) notesPage(ctx context.Context, ref IssueRef, page, size int) (gitlabNotesPage, error) {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/notes?per_page=%d&page=%d&sort=asc&order_by=created_at",
		projectPath(ref.Repo), ref.Number, size, page)
	var notes []gitlabNote
	resp, err := c.doWithResponse(ctx, http.MethodGet, path, nil, &notes)
	if err != nil {
		return gitlabNotesPage{}, err
	}
	return gitlabNotesPage{notes: notes, more: gitlabHasNextPage(resp)}, nil
}

// approvals reads who approved a merge request, as approved reviews.
func (c *gitlabClient) approvals(ctx context.Context, ref IssueRef) ([]Review, error) {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/approvals", projectPath(ref.Repo), ref.Number)
	var approvals gitlabApprovalsResponse
	if err := c.do(ctx, http.MethodGet, path, nil, &approvals); err != nil {
		return nil, err
	}
	reviews := make([]Review, len(approvals.ApprovedBy))
	for i, app := range approvals.ApprovedBy {
		reviews[i] = Review{
			Author: User{Login: app.User.Username},
			State:  "approved",
		}
	}
	return reviews, nil
}

// PostReviewComment posts a top-level review discussion comment on a merge request.
func (c *gitlabClient) PostReviewComment(ctx context.Context, ref IssueRef, body string) error {
	if !c.Authenticated() {
		return ErrNoToken
	}
	ref.Repo = ref.Repo.or(c.repo)

	path := fmt.Sprintf("/projects/%s/merge_requests/%d/notes", projectPath(ref.Repo), ref.Number)
	err := c.do(ctx, http.MethodPost, path, map[string]any{"body": body}, nil)
	return err
}

// MergePullRequest merges a merge request using explicit or repository merge strategies.
func (c *gitlabClient) MergePullRequest(ctx context.Context, ref IssueRef, opts MergeOptions) (MergeResult, error) {
	if !c.Authenticated() {
		return MergeResult{}, ErrNoToken
	}
	ref.Repo = ref.Repo.or(c.repo)

	payload := make(map[string]any)
	commitMsg := opts.CommitMessage
	if commitMsg == "" {
		commitMsg = opts.CommitTitle
	}
	if commitMsg != "" {
		payload["commit_message"] = commitMsg
	}
	if opts.SHA != "" {
		payload["sha"] = opts.SHA
	}

	switch opts.Method {
	case MergeMethodSquash:
		payload["squash"] = true
	case MergeMethodMerge:
		payload["squash"] = false
	case MergeMethodDefault:
		// Governed by repository settings; omit squash parameter
	}

	path := fmt.Sprintf("/projects/%s/merge_requests/%d/merge", projectPath(ref.Repo), ref.Number)
	var raw gitlabMergeResponse
	if err := c.do(ctx, http.MethodPut, path, payload, &raw); err != nil {
		if IsConflict(err) {
			return MergeResult{}, fmt.Errorf("%w: merge request cannot be merged: %w", ErrConflict, err)
		}
		return MergeResult{}, err
	}

	sha := raw.MergeCommitSHA
	if sha == "" {
		sha = raw.SHA
	}

	return MergeResult{
		Merged:  true,
		SHA:     sha,
		Message: "merged",
	}, nil
}
