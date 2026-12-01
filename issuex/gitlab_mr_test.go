package issuex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// TS-03-18 (unit): CreatePullRequest formats draft title prefix and rejects unauthenticated callers with ErrNoToken
// Verifies: 03-REQ-5.1, 03-REQ-5.7
func TestGitLab_MR_CreatePullRequest_TS_03_18(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("failed to decode request body: %v", err)
		}
		title, _ := req["title"].(string)
		if !strings.HasPrefix(title, "Draft: ") {
			t.Errorf("expected title to start with 'Draft: ', got %q", title)
		}
		if req["source_branch"] != "feature" {
			t.Errorf("expected source_branch 'feature', got %v", req["source_branch"])
		}
		if req["target_branch"] != "main" {
			t.Errorf("expected target_branch 'main', got %v", req["target_branch"])
		}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{
			"iid": 10,
			"title": "Draft: new feature",
			"description": "body",
			"state": "opened",
			"draft": true,
			"source_branch": "feature",
			"target_branch": "main",
			"sha": "abc1234",
			"author": {"username": "dev"},
			"web_url": "https://gitlab.com/org/repo/-/merge_requests/10"
		}`))
	}))
	defer srv.Close()

	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
	pr, err := c.CreatePullRequest(context.Background(), Repo{Owner: "org", Name: "repo"}, CreatePullRequestRequest{
		Title: "new feature",
		Body:  "body",
		Head:  "feature",
		Base:  "main",
		Draft: true,
	})
	if err != nil {
		t.Fatalf("CreatePullRequest failed: %v", err)
	}
	if pr.Number != 10 {
		t.Errorf("expected Number 10, got %d", pr.Number)
	}
	if !pr.Draft {
		t.Errorf("expected Draft true, got false")
	}
	if pr.Merged {
		t.Errorf("expected Merged false, got true")
	}

	cUnauth := newTestGitLabClient(Config{APIURL: srv.URL})
	ref := IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 10}
	_, errCreate := cUnauth.CreatePullRequest(context.Background(), ref.Repo, CreatePullRequestRequest{})
	if !IsNoToken(errCreate) {
		t.Errorf("expected IsNoToken for CreatePullRequest, got %v", errCreate)
	}

	errClose := cUnauth.ClosePullRequest(context.Background(), ref)
	if !IsNoToken(errClose) {
		t.Errorf("expected IsNoToken for ClosePullRequest, got %v", errClose)
	}
}

// TS-03-19 (unit): ReadPullRequest normalizes MR state, parses branch metadata, and annotates unauthenticated 404
// Verifies: 03-REQ-5.2, 03-REQ-5.3
func TestGitLab_MR_ReadPullRequest_TS_03_19(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/merge_requests/15") {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{
				"iid": 15,
				"title": "MR 15",
				"description": "desc",
				"state": "opened",
				"draft": false,
				"work_in_progress": true,
				"source_branch": "patch",
				"target_branch": "main",
				"sha": "def5678",
				"author": {"username": "alice"},
				"web_url": "https://gitlab.com/org/repo/-/merge_requests/15"
			}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"message": "404 Not Found"}`))
	}))
	defer srv.Close()

	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
	pr, err := c.ReadPullRequest(context.Background(), IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 15})
	if err != nil {
		t.Fatalf("ReadPullRequest failed: %v", err)
	}
	if pr.Number != 15 {
		t.Errorf("expected Number 15, got %d", pr.Number)
	}
	if pr.State != "open" {
		t.Errorf("expected State 'open', got %q", pr.State)
	}
	if !pr.Draft {
		t.Errorf("expected Draft true (from work_in_progress), got false")
	}
	if pr.HeadBranch != "patch" {
		t.Errorf("expected HeadBranch 'patch', got %q", pr.HeadBranch)
	}
	if pr.BaseBranch != "main" {
		t.Errorf("expected BaseBranch 'main', got %q", pr.BaseBranch)
	}
	if pr.HeadSHA != "def5678" {
		t.Errorf("expected HeadSHA 'def5678', got %q", pr.HeadSHA)
	}

	cUnauth := newTestGitLabClient(Config{APIURL: srv.URL})
	_, errNotFound := cUnauth.ReadPullRequest(context.Background(), IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 99})
	if !IsNotFound(errNotFound) {
		t.Errorf("expected IsNotFound true, got %v", errNotFound)
	}
	if !strings.Contains(errNotFound.Error(), "GITLAB_TOKEN") {
		t.Errorf("expected error to mention GITLAB_TOKEN, got %v", errNotFound)
	}
}

// TS-03-20 (unit): ListChangedFiles pages the merge request's diffs and computes additions and deletions from unified diff chunks
// Verifies: 03-REQ-5.4
func TestGitLab_MR_ReadChangedFiles_TS_03_20(t *testing.T) {
	rec := &recorder{}
	srv := httptest.NewServer(listHandler(ForgeTypeGitLab, []string{
		`{"old_path": "old.go", "new_path": "new.go", "new_file": true, "deleted_file": false, "diff": "@@ -0,0 +1,5 @@\n+line1\n+line2\n+line3"}`,
		`{"old_path": "deleted.go", "new_path": "deleted.go", "new_file": false, "deleted_file": true, "diff": "@@ -1,3 +0,0 @@\n-line1\n-line2"}`,
		`{"old_path": "mod.go", "new_path": "mod.go", "new_file": false, "deleted_file": false, "diff": "--- a/mod.go\n+++ b/mod.go\n@@ -1,2 +1,3 @@\n-old\n+new1\n+new2"}`,
		`{"old_path": "a.go", "new_path": "b.go", "renamed_file": true, "diff": ""}`,
		`{"old_path": "", "new_path": "c.go", "diff": "+x"}`,
	}, 0, rec))
	defer srv.Close()

	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
	ref := IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 1}
	pages := readPages(t, 2, func(p Page) (List[ChangedFile], error) { return c.ListChangedFiles(context.Background(), ref, p) })
	if got := pageSizes(pages); !slices.Equal(got, []int{2, 2, 1}) {
		t.Fatalf("pages of %v files, want 2, 2, 1", got)
	}
	var got []string
	for _, f := range slices.Concat(pages...) {
		got = append(got, fmt.Sprintf("%s %s +%d -%d", f.Filename, f.Status, f.Additions, f.Deletions))
	}
	want := []string{"new.go added +3 -0", "deleted.go deleted +0 -2", "mod.go modified +2 -1", "b.go renamed +0 -0", "c.go modified +1 -0"}
	if !slices.Equal(got, want) {
		t.Errorf("files %q, want %q", got, want)
	}
	for _, q := range rec.all() {
		if q.Path != "/api/v4/projects/org/repo/merge_requests/1/diffs" {
			t.Errorf("sent %s %s, want only the merge request's diffs", q.Method, q.Path)
		}
	}
}

// TS-03-21 (unit): GetPRState retrieves merge request state and ClosePullRequest closes the merge request
// Verifies: 03-REQ-5.5, 03-REQ-5.6
func TestGitLab_MR_GetPRState_ClosePullRequest_TS_03_21(t *testing.T) {
	var closedMR bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/merge_requests/20") {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"iid": 20, "state": "merged", "sha": "headsha123"}`))
			return
		}
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/merge_requests/20") {
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("failed to decode body: %v", err)
			}
			if req["state_event"] == "close" {
				closedMR = true
			}
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"iid": 20, "state": "closed"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
	ref := IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 20}
	state, errState := c.GetPRState(context.Background(), ref)
	if errState != nil {
		t.Fatalf("GetPRState failed: %v", errState)
	}
	if state.Number != 20 {
		t.Errorf("expected Number 20, got %d", state.Number)
	}
	if state.State != "merged" {
		t.Errorf("expected State 'merged', got %q", state.State)
	}
	if !state.Merged {
		t.Errorf("expected Merged true, got false")
	}
	if state.HeadSHA != "headsha123" {
		t.Errorf("expected HeadSHA 'headsha123', got %q", state.HeadSHA)
	}

	errClose := c.ClosePullRequest(context.Background(), ref)
	if errClose != nil {
		t.Fatalf("ClosePullRequest failed: %v", errClose)
	}
	if !closedMR {
		t.Errorf("expected ClosePullRequest to send state_event=close")
	}
}

// TS-03-22 (unit): ListCheckRuns pages the jobs of the pipeline that was latest when the first page was read, maps them to CheckRun records, and returns an empty list when no pipelines exist
// Verifies: 03-REQ-6.1, 03-REQ-6.2
func TestGitLab_CI_GetCIChecks_TS_03_22(t *testing.T) {
	rec := &recorder{}
	var latest atomic.Int64
	latest.Store(101)
	jobs101 := listHandler(ForgeTypeGitLab, []string{
		`{"id": 1, "name": "lint", "stage": "test", "status": "success", "web_url": "https://gitlab.com/job/1"}`,
		`{"id": 2, "name": "test", "stage": "test", "status": "running", "web_url": "https://gitlab.com/job/2"}`,
		`{"id": 3, "name": "deploy", "stage": "deploy", "status": "failed", "failure_reason": "script_failure", "web_url": "https://gitlab.com/job/3"}`,
	}, 0, rec)
	jobs102 := listHandler(ForgeTypeGitLab, jsonItems(1, 3, glJobJSON), 0, rec)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/merge_requests/1/pipelines"):
			rec.record(request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query()})
			fmt.Fprintf(w, `[{"id": %d, "status": "running"}]`, latest.Load())
		case strings.HasSuffix(r.URL.Path, "/pipelines"):
			w.Write([]byte(`[]`))
		case strings.HasSuffix(r.URL.Path, "/pipelines/101/jobs"):
			jobs101(w, r)
		case strings.HasSuffix(r.URL.Path, "/pipelines/102/jobs"):
			jobs102(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
	ctx := context.Background()
	repo := Repo{Owner: "org", Name: "repo"}
	ref := IssueRef{Repo: repo, Number: 1}

	// The first page reads the latest pipeline, 101, and its jobs.
	first, err := c.ListCheckRuns(ctx, ref, Page{Size: 2})
	if err != nil || len(first.Items) != 2 || first.Next == "" {
		t.Fatalf("ListCheckRuns = %+v, %v; want 2 checks and a next position", first, err)
	}
	if ch := first.Items[0]; ch.Name != "lint" || ch.Status != "completed" || ch.Conclusion != "success" {
		t.Errorf("first check %+v, want lint, completed, success", ch)
	}
	if ch := first.Items[1]; ch.Name != "test" || ch.Status != "in_progress" {
		t.Errorf("second check %+v, want test, in_progress", ch)
	}
	if n := len(rec.find(http.MethodGet, "/api/v4/projects/org/repo/pipelines/101/jobs")); n != 1 {
		t.Errorf("the forge was asked %d times for the jobs of pipeline 101, want 1", n)
	}

	// A newer pipeline, 102, starts: the next page is still 101's, and the
	// merge request's pipelines are not read again.
	latest.Store(102)
	before := len(rec.all())
	second, err := c.ListCheckRuns(ctx, ref, Page{Size: 2, Position: first.Next})
	if err != nil || len(second.Items) != 1 || second.Next != "" {
		t.Fatalf("the next page = %+v, %v; want one check and no next position", second, err)
	}
	if ch := second.Items[0]; ch.Name != "deploy" || ch.Status != "completed" || ch.Conclusion != "failure" || ch.Summary != "" {
		t.Errorf("third check %+v, want deploy, completed, failure and no summary", ch)
	}
	for _, q := range rec.all()[before:] {
		if q.Path != "/api/v4/projects/org/repo/pipelines/101/jobs" {
			t.Errorf("the next page sent %s %s, want only the jobs of pipeline 101", q.Method, q.Path)
		}
	}

	none, err := c.ListCheckRuns(ctx, IssueRef{Repo: repo, Number: 2}, Page{Size: 2})
	if err != nil || len(none.Items) != 0 || none.Next != "" {
		t.Errorf("a merge request without a pipeline = %+v, %v; want no items, no next position, no error", none, err)
	}
}

// TS-03-23 (unit): ListReviews pages the approvals and then the non-system notes, oldest first, and PostReviewComment records a review note
// Verifies: 03-REQ-6.3, 03-REQ-6.4
func TestGitLab_Review_GetPRReviews_PostReviewComment_TS_03_23(t *testing.T) {
	note := func(id int, body string, system bool) string {
		return fmt.Sprintf(`{"id": %d, "body": %q, "system": %t, "author": {"username": "reviewer2"}, "created_at": "2025-01-0%dT00:00:00Z"}`, id, body, system, id)
	}
	cases := []struct {
		name      string
		approvers []string
		notes     []string
		pages     []int
		want      []string
	}{
		{"approvals fill a page", []string{"reviewer1", "reviewer3"},
			[]string{note(1, "Looks good", false), note(2, "One nit", false), note(3, "audit event", true), note(4, "Done", false)},
			[]int{2, 2, 1},
			[]string{"approved reviewer1", "approved reviewer3", "commented Looks good", "commented One nit", "commented Done"}},
		{"more approvals than a page", []string{"a", "b", "c"},
			[]string{note(1, "Looks good", false)},
			[]int{2, 2},
			[]string{"approved a", "approved b", "approved c", "commented Looks good"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var postedReview string
			rec := &recorder{}
			notes := listHandler(ForgeTypeGitLab, tc.notes, 0, rec)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/approvals") {
					var by []string
					for _, a := range tc.approvers {
						by = append(by, fmt.Sprintf(`{"user": {"username": %q}}`, a))
					}
					fmt.Fprintf(w, `{"approved_by": [%s]}`, strings.Join(by, ","))
					return
				}
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/notes") {
					notes(w, r)
					return
				}
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/notes") {
					var req map[string]any
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Errorf("failed to decode body: %v", err)
					}
					postedReview, _ = req["body"].(string)
					w.WriteHeader(http.StatusCreated)
					w.Write([]byte(`{"id": 3}`))
					return
				}
				http.NotFound(w, r)
			}))
			defer srv.Close()

			c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
			ref := IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 1}
			pages := readPages(t, 2, func(p Page) (List[Review], error) { return c.ListReviews(context.Background(), ref, p) })
			if got := pageSizes(pages); !slices.Equal(got, tc.pages) {
				t.Fatalf("pages of %v reviews, want %v", got, tc.pages)
			}
			all := slices.Concat(pages...)
			var got []string
			for i, r := range all {
				what := r.Author.Login
				if r.State == "commented" {
					what = r.Body
				}
				got = append(got, r.State+" "+what)
				if i > 0 && r.SubmittedAt.Before(all[i-1].SubmittedAt) {
					t.Errorf("review %d was submitted at %v, before %v", i+1, r.SubmittedAt, all[i-1].SubmittedAt)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("reviews %q, want %q", got, tc.want)
			}
			for _, q := range rec.all() {
				if q.Query.Get("sort") != "asc" {
					t.Errorf("notes read with sort %q, want asc", q.Query.Get("sort"))
				}
			}

			if err := c.PostReviewComment(context.Background(), ref, "LGTM"); err != nil {
				t.Fatalf("PostReviewComment failed: %v", err)
			}
			if postedReview != "LGTM" {
				t.Errorf("expected posted review 'LGTM', got %q", postedReview)
			}
		})
	}
}

// TS-03-24 (unit): MergePullRequest executes merge with method strategy, wraps conflicts in ErrConflict, and rejects unauthenticated callers
// Verifies: 03-REQ-6.5, 03-REQ-6.6, 03-REQ-6.7
func TestGitLab_Merge_MergePullRequest_TS_03_24(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("failed to decode body: %v", err)
		}
		if req["commit_message"] == "conflict" {
			w.WriteHeader(http.StatusConflict)
			w.Write([]byte(`{"message": "Branch cannot be merged"}`))
			return
		}
		if req["commit_message"] == "not_acceptable" {
			w.WriteHeader(http.StatusNotAcceptable)
			w.Write([]byte(`{"message": "406 Not Acceptable"}`))
			return
		}
		if req["commit_message"] == "method_not_allowed" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			w.Write([]byte(`{"message": "405 Method Not Allowed"}`))
			return
		}
		if req["commit_message"] == "merge_default" {
			if _, hasSquash := req["squash"]; hasSquash {
				t.Errorf("expected squash omitted for MergeMethodDefault, got %v", req["squash"])
			}
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"sha": "mergeshaDefault", "merge_commit_sha": "mergeshaDefault"}`))
			return
		}
		if req["commit_message"] == "merge_explicit" {
			if req["squash"] != false {
				t.Errorf("expected squash false for MergeMethodMerge, got %v", req["squash"])
			}
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"sha": "mergeshaExplicit", "merge_commit_sha": "mergeshaExplicit"}`))
			return
		}
		if req["squash"] != true {
			t.Errorf("expected squash true, got %v", req["squash"])
		}
		if req["sha"] != "head123" {
			t.Errorf("expected sha 'head123', got %v", req["sha"])
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"sha": "mergesha999", "merge_commit_sha": "mergesha999"}`))
	}))
	defer srv.Close()

	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
	ref := IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 1}

	res, err := c.MergePullRequest(context.Background(), ref, MergeOptions{
		Method:        MergeMethodSquash,
		CommitMessage: "merge commit",
		SHA:           "head123",
	})
	if err != nil {
		t.Fatalf("MergePullRequest failed: %v", err)
	}
	if !res.Merged {
		t.Errorf("expected res.Merged true, got false")
	}
	if res.SHA != "mergesha999" {
		t.Errorf("expected res.SHA 'mergesha999', got %q", res.SHA)
	}

	resDef, errDef := c.MergePullRequest(context.Background(), ref, MergeOptions{
		Method:        MergeMethodDefault,
		CommitMessage: "merge_default",
	})
	if errDef != nil {
		t.Fatalf("MergePullRequest default failed: %v", errDef)
	}
	if !resDef.Merged {
		t.Errorf("expected resDef.Merged true")
	}

	resMerge, errMerge := c.MergePullRequest(context.Background(), ref, MergeOptions{
		Method:        MergeMethodMerge,
		CommitMessage: "merge_explicit",
	})
	if errMerge != nil {
		t.Fatalf("MergePullRequest merge failed: %v", errMerge)
	}
	if !resMerge.Merged {
		t.Errorf("expected resMerge.Merged true")
	}

	_, errConflict := c.MergePullRequest(context.Background(), ref, MergeOptions{CommitMessage: "conflict"})
	if !IsConflict(errConflict) {
		t.Errorf("expected IsConflict true for 409 conflict, got %v", errConflict)
	}

	_, err405 := c.MergePullRequest(context.Background(), ref, MergeOptions{CommitMessage: "method_not_allowed"})
	if !IsConflict(err405) {
		t.Errorf("expected IsConflict true for 405 method not allowed, got %v", err405)
	}

	_, err406 := c.MergePullRequest(context.Background(), ref, MergeOptions{CommitMessage: "not_acceptable"})
	if !IsConflict(err406) {
		t.Errorf("expected IsConflict true for 406 not acceptable, got %v", err406)
	}

	cUnauth := newTestGitLabClient(Config{})
	_, errUnauth := cUnauth.MergePullRequest(context.Background(), ref, MergeOptions{})
	if !IsNoToken(errUnauth) {
		t.Errorf("expected IsNoToken for unauth MergePullRequest, got %v", errUnauth)
	}
	errPostUnauth := cUnauth.PostReviewComment(context.Background(), ref, "body")
	if !IsNoToken(errPostUnauth) {
		t.Errorf("expected IsNoToken for unauth PostReviewComment, got %v", errPostUnauth)
	}
}

// A merge request is merged when GitLab says so by its state or gives a
// merged_at time, closed when it says closed, and otherwise open, locked
// included; ReadPullRequest and GetPRState report the same, and Merged is
// true exactly when the state is merged.
func TestGitLabPullRequest_ReportsOpenClosedOrMerged(t *testing.T) {
	for _, tc := range []struct{ name, answer, want string }{
		{"opened", `"state": "opened"`, "open"},
		{"closed", `"state": "closed"`, "closed"},
		{"merged", `"state": "merged"`, "merged"},
		{"locked", `"state": "locked"`, "open"},
		{"closed with merged_at", `"state": "closed", "merged_at": "2026-10-02T10:00:00Z"`, "merged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := recordingServer(t, func(request) (int, string) {
				return http.StatusOK, `{"iid": 5, "sha": "s", ` + tc.answer + `}`
			})
			c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
			ref := IssueRef{Repo: Repo{Owner: "g", Name: "p"}, Number: 5, IsPullRequest: true}
			pr, err := c.ReadPullRequest(context.Background(), ref)
			if err != nil {
				t.Fatal(err)
			}
			st, err := c.GetPRState(context.Background(), ref)
			if err != nil {
				t.Fatal(err)
			}
			if pr.State != tc.want || st.State != tc.want || pr.Merged != (tc.want == "merged") || st.Merged != pr.Merged {
				t.Errorf("read %q merged %v, state %q merged %v; want %q", pr.State, pr.Merged, st.State, st.Merged, tc.want)
			}
		})
	}
}

// A GitLab diff's flags give the file's status, new_file before
// deleted_file before renamed_file; a file is named by its new path, a
// deleted one by its old path.
func TestGitLabListChangedFiles_ReportsOneOfFourStatuses(t *testing.T) {
	for _, tc := range []struct{ name, flags, want string }{
		{"new", `"new_file": true`, "added b.go"},
		{"deleted", `"deleted_file": true`, "deleted a.go"},
		{"renamed", `"renamed_file": true`, "renamed b.go"},
		{"new and renamed", `"new_file": true, "renamed_file": true`, "added b.go"},
		{"none", `"diff": ""`, "modified b.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := recordingServer(t, func(request) (int, string) {
				return http.StatusOK, `[{"old_path": "a.go", "new_path": "b.go", ` + tc.flags + `}]`
			})
			c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
			l, err := c.ListChangedFiles(context.Background(), IssueRef{Repo: Repo{Owner: "g", Name: "p"}, Number: 5}, Page{Size: 100})
			if err != nil {
				t.Fatal(err)
			}
			if len(l.Items) != 1 || l.Items[0].Status+" "+l.Items[0].Filename != tc.want {
				t.Errorf("files %+v, want %q", l.Items, tc.want)
			}
		})
	}
}

// GitLab's diff text holds no file headers, so every line that starts with
// + or - counts, except a +++ or --- header before the first hunk.
func TestGitLabChangedFile_CountsEveryLineButTheFileHeaders(t *testing.T) {
	for _, tc := range []struct {
		name, diff string
		add, del   int
	}{
		{"an added line starting with ++", "@@ -1 +1,2 @@\n+++x\n+y\n-z", 2, 1},
		{"headers before the first hunk", "--- a/f\n+++ b/f\n@@ -1 +1 @@\n-a\n+b", 1, 1},
		{"a removed line starting with -- and no header", "+a\n---b", 1, 1},
		{"empty", "", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := gitlabDiff{NewPath: "f", Diff: tc.diff}.toChangedFile()
			if f.Additions != tc.add || f.Deletions != tc.del {
				t.Errorf("+%d -%d, want +%d -%d", f.Additions, f.Deletions, tc.add, tc.del)
			}
		})
	}
}

// A job of the latest pipeline is a check run in the vocabulary every forge
// shares: running is in progress, a finished job completed with its
// conclusion (a failed job allowed to fail neutral), and every job that has
// not started queued.
func TestGitLabListCheckRuns_ReportsOneVocabulary(t *testing.T) {
	cases := []struct {
		status                     string
		allowFailure               bool
		wantStatus, wantConclusion string
	}{
		{"running", false, "in_progress", ""},
		{"success", false, "completed", "success"},
		{"failed", false, "completed", "failure"},
		{"failed", true, "completed", "neutral"},
		{"canceled", false, "completed", "cancelled"},
		{"skipped", false, "completed", "skipped"},
		{"created", false, "queued", ""},
		{"pending", false, "queued", ""},
		{"preparing", false, "queued", ""},
		{"waiting_for_resource", false, "queued", ""},
		{"manual", false, "queued", ""},
		{"scheduled", false, "queued", ""},
		{"new_status", false, "queued", ""},
	}
	jobs := make([]string, len(cases))
	for i, tc := range cases {
		jobs[i] = fmt.Sprintf(`{"id": %d, "name": "job %d", "stage": "test", "status": %q, "allow_failure": %v, "failure_reason": "script_failure"}`, i+1, i, tc.status, tc.allowFailure)
	}
	srv, _ := recordingServer(t, func(r request) (int, string) {
		if strings.HasSuffix(r.Path, "/jobs") {
			return http.StatusOK, `[` + strings.Join(jobs, ",") + `]`
		}
		return http.StatusOK, `[{"id": 9}]`
	})
	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
	l, err := c.ListCheckRuns(context.Background(), IssueRef{Repo: Repo{Owner: "g", Name: "p"}, Number: 5, IsPullRequest: true}, Page{Size: 100})
	if err != nil || len(l.Items) != len(cases) {
		t.Fatalf("ListCheckRuns = %+v, %v", l, err)
	}
	for i, tc := range cases {
		got := l.Items[i]
		if got.Status != tc.wantStatus || got.Conclusion != tc.wantConclusion {
			t.Errorf("(%s, allow_failure %v) is reported (%s, %q), want (%s, %q)", tc.status, tc.allowFailure, got.Status, got.Conclusion, tc.wantStatus, tc.wantConclusion)
		}
		if got.Summary != "" {
			t.Errorf("job %s has summary %q; GitLab gives a job none", got.Name, got.Summary)
		}
	}
}

// GitLab's reviews come approvals first, S to a page, and the page where the
// approvals end is filled with notes: from note pages of the places left
// (L), or of S when the approvals fill their page exactly, in which case a
// next page is named only when the merge request has a note. No page holds
// more than S reviews, and none is named that would hold nothing but what
// the forge's notes leave out.
func TestGitLabListReviews_FillsThePageWithApprovalsThenNotes(t *testing.T) {
	type noteRead struct{ perPage, page int }
	for _, tc := range []struct {
		name      string
		approvals int
		notes     []string // "sys" is a system note
		size      int
		want      [][]string
		reads     []noteRead // the note pages read, not the check for any note
		probe     bool       // whether the check for any note is made
	}{
		{"one approval, three notes", 1, []string{"n1", "n2", "n3"}, 2,
			[][]string{{"a1", "n1"}, {"n2"}, {"n3"}}, []noteRead{{1, 1}, {1, 2}, {1, 3}}, false},
		{"no approval", 0, []string{"n1", "n2", "n3"}, 2,
			[][]string{{"n1", "n2"}, {"n3"}}, []noteRead{{2, 1}, {2, 2}}, false},
		{"approvals fill the page, no note", 2, nil, 2,
			[][]string{{"a1", "a2"}}, nil, true},
		{"approvals fill the page, one note", 2, []string{"n1"}, 2,
			[][]string{{"a1", "a2"}, {"n1"}}, []noteRead{{2, 1}}, true},
		{"three approvals, three notes", 3, []string{"n1", "n2", "n3"}, 2,
			[][]string{{"a1", "a2"}, {"a3", "n1"}, {"n2"}, {"n3"}}, []noteRead{{1, 1}, {1, 2}, {1, 3}}, false},
		{"a system note between two", 1, []string{"n1", "sys", "n2"}, 2,
			[][]string{{"a1", "n1"}, {}, {"n2"}}, []noteRead{{1, 1}, {1, 2}, {1, 3}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var reads []noteRead
			probes := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(r.URL.Path, "/approvals") {
					var by []string
					for i := 1; i <= tc.approvals; i++ {
						by = append(by, fmt.Sprintf(`{"user": {"username": "a%d"}}`, i))
					}
					fmt.Fprintf(w, `{"approved_by": [%s]}`, strings.Join(by, ","))
					return
				}
				q := r.URL.Query()
				perPage, _ := strconv.Atoi(q.Get("per_page"))
				page, _ := strconv.Atoi(q.Get("page"))
				mu.Lock()
				if perPage == 1 && page == 1 && tc.probe {
					probes++
				} else {
					reads = append(reads, noteRead{perPage, page})
				}
				mu.Unlock()
				start := min((page-1)*perPage, len(tc.notes))
				end := min(start+perPage, len(tc.notes))
				var out []string
				for i, n := range tc.notes[start:end] {
					out = append(out, fmt.Sprintf(`{"id": %d, "body": %q, "system": %t, "author": {"username": "r"}, "created_at": "2026-10-0%dT10:00:00Z"}`,
						start+i+1, n, n == "sys", start+i+1))
				}
				if end < len(tc.notes) {
					w.Header().Set("X-Next-Page", strconv.Itoa(page+1))
				}
				fmt.Fprintf(w, "[%s]", strings.Join(out, ","))
			}))
			t.Cleanup(srv.Close)
			c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
			ref := IssueRef{Repo: Repo{Owner: "g", Name: "p"}, Number: 5, IsPullRequest: true}

			var pages [][]string
			p := Page{Size: tc.size}
			for range 10 {
				l, err := c.ListReviews(context.Background(), ref, p)
				if err != nil {
					t.Fatal(err)
				}
				if len(l.Items) > tc.size {
					t.Errorf("a page of %d reviews, more than %d", len(l.Items), tc.size)
				}
				page := []string{}
				for _, r := range l.Items {
					switch {
					case r.State == "approved" && r.SubmittedAt.IsZero():
						page = append(page, r.Author.Login)
					case r.State == "commented" && !r.SubmittedAt.IsZero():
						page = append(page, r.Body)
					default:
						t.Errorf("review %+v is neither an approval without a time nor a note at its time", r)
					}
				}
				pages = append(pages, page)
				if l.Next == "" {
					break
				}
				p.Position = l.Next
			}
			if !reflect.DeepEqual(pages, tc.want) {
				t.Errorf("pages %q, want %q", pages, tc.want)
			}
			if !slices.Equal(reads, tc.reads) {
				t.Errorf("note pages read (per_page, page) %v, want %v", reads, tc.reads)
			}
			if tc.probe != (probes == 1) {
				t.Errorf("%d checks for any note, want %v", probes, tc.probe)
			}
		})
	}
}
