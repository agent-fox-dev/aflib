package issuex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// TestGitHub_PR_Create_Read_TS_02_16 tests TS-02-16:
// CreatePullRequest creates PR with draft flag and ReadPullRequest parses PR metadata.
// Verifies: 02-REQ-5.1, 02-REQ-5.2
func TestGitHub_PR_Create_Read_TS_02_16(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("failed to decode post body: %v", err)
			}
			if body["draft"] != true {
				t.Errorf("expected draft=true, got %v", body["draft"])
			}
			if body["head"] != "feature" {
				t.Errorf("expected head=feature, got %v", body["head"])
			}
			if body["base"] != "main" {
				t.Errorf("expected base=main, got %v", body["base"])
			}
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{
				"number": 88,
				"title": "PR 88",
				"draft": true,
				"merged": false,
				"head": {"ref": "feature", "sha": "abc123"},
				"base": {"ref": "main"}
			}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{
			"number": 88,
			"title": "PR 88",
			"draft": true,
			"merged": false,
			"head": {"ref": "feature", "sha": "abc123"},
			"base": {"ref": "main"}
		}`))
	}))
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	pr, err := c.CreatePullRequest(context.Background(), Repo{Owner: "o", Name: "r"}, CreatePullRequestRequest{
		Title: "PR 88",
		Head:  "feature",
		Base:  "main",
		Draft: true,
	})
	if err != nil {
		t.Fatalf("CreatePullRequest failed: %v", err)
	}
	if pr.Number != 88 {
		t.Errorf("expected pr.Number == 88, got %d", pr.Number)
	}
	if !pr.Draft {
		t.Errorf("expected pr.Draft == true, got false")
	}
	if pr.Merged {
		t.Errorf("expected pr.Merged == false, got true")
	}

	readPR, errRead := c.ReadPullRequest(context.Background(), IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 88})
	if errRead != nil {
		t.Fatalf("ReadPullRequest failed: %v", errRead)
	}
	if readPR.HeadBranch != "feature" {
		t.Errorf("expected HeadBranch == feature, got %s", readPR.HeadBranch)
	}
	if readPR.HeadSHA != "abc123" {
		t.Errorf("expected HeadSHA == abc123, got %s", readPR.HeadSHA)
	}
	if readPR.BaseBranch != "main" {
		t.Errorf("expected BaseBranch == main, got %s", readPR.BaseBranch)
	}
}

// TestGitHub_PR_Read_UnauthenticatedNotFound_TS_02_17 tests TS-02-17:
// ReadPullRequest wraps ErrNotFound on 404 with private repository guidance for unauthenticated callers.
// Verifies: 02-REQ-5.3
func TestGitHub_PR_Read_UnauthenticatedNotFound_TS_02_17(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"message": "Not Found"}`))
	}))
	defer srv.Close()

	unauth := newTestGitHubClient(Config{APIURL: srv.URL})
	_, err := unauth.ReadPullRequest(context.Background(), IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 99})
	if !IsNotFound(err) {
		t.Fatalf("expected IsNotFound(err) == true, got %v", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "private") {
		t.Errorf("expected error to contain 'private', got %q", err.Error())
	}
}

// TestGitHub_PR_Files_State_Close_TS_02_18 tests TS-02-18:
// ListChangedFiles pages the changed files and normalizes their statuses, GetPRState inspects merge status, and ClosePullRequest closes PR.
// Verifies: 02-REQ-5.4, 02-REQ-5.5, 02-REQ-5.6
func TestGitHub_PR_Files_State_Close_TS_02_18(t *testing.T) {
	files := listHandler(ForgeTypeGitHub, []string{
		`{"filename": "a.go", "status": "added", "additions": 10, "deletions": 0}`,
		`{"filename": "b.go", "status": "modified", "additions": 2, "deletions": 1}`,
		`{"filename": "c.go", "status": "removed", "additions": 0, "deletions": 5}`,
		`{"filename": "d.go", "status": "renamed", "additions": 1, "deletions": 1}`,
		`{"filename": "e.go", "status": "modified", "additions": 4, "deletions": 0}`,
	}, 0, &recorder{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/files") {
			files(w, r)
			return
		}
		if r.Method == http.MethodPatch {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("failed to decode patch body: %v", err)
			}
			if body["state"] != "closed" {
				t.Errorf("expected state=closed, got %v", body["state"])
			}
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"state": "closed"}`))
			return
		}
		// GET /pulls/5
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"number": 5, "state": "closed", "merged": true, "head": {"sha": "sha1"}}`))
	}))
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 5}

	pages := readPages(t, 2, func(p Page) (List[ChangedFile], error) { return c.ListChangedFiles(context.Background(), ref, p) })
	if got := pageSizes(pages); !slices.Equal(got, []int{2, 2, 1}) {
		t.Fatalf("pages of %v files, want 2, 2, 1", got)
	}
	var got []string
	for _, f := range slices.Concat(pages...) {
		got = append(got, f.Filename+" "+f.Status)
	}
	// GitHub's removed is deleted and renamed is renamed.
	want := []string{"a.go added", "b.go modified", "c.go deleted", "d.go renamed", "e.go modified"}
	if !slices.Equal(got, want) {
		t.Errorf("files %q, want %q", got, want)
	}

	st, errSt := c.GetPRState(context.Background(), ref)
	if errSt != nil {
		t.Fatalf("GetPRState failed: %v", errSt)
	}
	if st.State != "merged" {
		t.Errorf("expected st.State == merged (merged=true overrides closed), got %s", st.State)
	}
	if !st.Merged {
		t.Errorf("expected st.Merged == true, got false")
	}

	errClose := c.ClosePullRequest(context.Background(), ref)
	if errClose != nil {
		t.Fatalf("ClosePullRequest failed: %v", errClose)
	}
}

// TestGitHub_PR_CI_Reviews_Comment_TS_02_19 tests TS-02-19:
// ListCheckRuns pages the check runs of the head the first page read, ListReviews pages
// the reviews oldest first and normalizes them, and PostReviewComment submits review.
// Verifies: 02-REQ-6.1, 02-REQ-6.2, 02-REQ-6.3
func TestGitHub_PR_CI_Reviews_Comment_TS_02_19(t *testing.T) {
	rec := &recorder{}
	// The heads are full commit ids, as GitHub gives them: a position names
	// one, and one that is not is refused.
	aaa, bbb, noRuns := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	var head atomic.Value
	head.Store(aaa)
	runs := func(sha string, n int) http.Handler {
		return listHandler(ForgeTypeGitHub, jsonItems(1, n, `{"name": "`+sha[:3]+` %d", "status": "completed", "conclusion": "success", "output": {"summary": "Passed"}, "html_url": "https://ci/1"}`), 0, rec)
	}
	// Five reviews, submitted a day apart; GitHub lists them oldest first.
	reviews := jsonItems(1, 5, `{"user": {"login": "eve"}, "state": "CHANGES_REQUESTED", "body": "review %[1]d", "submitted_at": "2025-01-0%[1]dT00:00:00Z"}`)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/pulls/{n}", func(w http.ResponseWriter, r *http.Request) {
		rec.record(request{Method: r.Method, Path: r.URL.Path})
		sha := noRuns // pull request 8 has no check runs
		if r.PathValue("n") == "7" {
			sha = head.Load().(string)
		}
		fmt.Fprintf(w, `{"number": %s, "head": {"sha": %q}}`, r.PathValue("n"), sha)
	})
	mux.Handle("GET /repos/o/r/commits/"+aaa+"/check-runs", runs(aaa, 3))
	mux.Handle("GET /repos/o/r/commits/"+bbb+"/check-runs", runs(bbb, 3))
	mux.Handle("GET /repos/o/r/commits/"+noRuns+"/check-runs", runs(noRuns, 0))
	mux.Handle("GET /repos/o/r/pulls/7/reviews", listHandler(ForgeTypeGitHub, reviews, 0, rec))
	mux.HandleFunc("POST /repos/o/r/pulls/7/reviews", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("failed to decode post body: %v", err)
		}
		if body["event"] != "COMMENT" {
			t.Errorf("expected event=COMMENT, got %v", body["event"])
		}
		if body["body"] != "Looks promising" {
			t.Errorf("expected body='Looks promising', got %v", body["body"])
		}
		w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	ctx := context.Background()
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 7}

	// The first page reads the head, aaa, and its check runs.
	first, err := c.ListCheckRuns(ctx, ref, Page{Size: 2})
	if err != nil || len(first.Items) != 2 || first.Next == "" {
		t.Fatalf("ListCheckRuns = %+v, %v; want 2 check runs and a next position", first, err)
	}
	if ch := first.Items[0]; ch.Name != "aaa 1" || ch.Conclusion != "success" || ch.Summary != "Passed" || ch.URL != "https://ci/1" {
		t.Errorf("first check run %+v, want aaa 1, success, Passed", ch)
	}
	if n := len(rec.find(http.MethodGet, "/repos/o/r/commits/"+aaa+"/check-runs")); n != 1 {
		t.Errorf("the forge was asked %d times for the check runs of aaa, want 1", n)
	}

	// The head moves to bbb: the next page is still aaa's, and the head is
	// not read again.
	head.Store(bbb)
	before := len(rec.all())
	second, err := c.ListCheckRuns(ctx, ref, Page{Size: 2, Position: first.Next})
	if err != nil || len(second.Items) != 1 || second.Items[0].Name != "aaa 3" || second.Next != "" {
		t.Errorf("the next page = %+v, %v; want aaa 3 and no next position", second, err)
	}
	for _, q := range rec.all()[before:] {
		if q.Path != "/repos/o/r/commits/"+aaa+"/check-runs" {
			t.Errorf("the next page sent %s %s, want only the check runs of aaa", q.Method, q.Path)
		}
	}

	none, err := c.ListCheckRuns(ctx, IssueRef{Repo: ref.Repo, Number: 8}, Page{Size: 2})
	if err != nil || len(none.Items) != 0 || none.Next != "" {
		t.Errorf("a pull request without check runs = %+v, %v; want no items, no next position, no error", none, err)
	}

	pages := readPages(t, 2, func(p Page) (List[Review], error) { return c.ListReviews(ctx, ref, p) })
	if got := pageSizes(pages); !slices.Equal(got, []int{2, 2, 1}) {
		t.Fatalf("pages of %v reviews, want 2, 2, 1", got)
	}
	all := slices.Concat(pages...)
	if got := numbered(all, func(r Review) string { return r.Body }); !slices.Equal(got, upTo(5)) {
		t.Errorf("reviews %v, want 1 to 5", got)
	}
	for i := 1; i < len(all); i++ {
		if !all[i].SubmittedAt.After(all[i-1].SubmittedAt) {
			t.Errorf("review %d was submitted at %v, not after %v", i+1, all[i].SubmittedAt, all[i-1].SubmittedAt)
		}
	}
	if all[0].State != "changes_requested" || all[0].Author.Login != "eve" {
		t.Errorf("review %+v, want changes_requested (lower-cased) by eve", all[0])
	}

	errComment := c.PostReviewComment(ctx, ref, "Looks promising")
	if errComment != nil {
		t.Fatalf("PostReviewComment failed: %v", errComment)
	}
}

// TestGitHub_PR_Merge_TS_02_20 tests TS-02-20:
// MergePullRequest executes explicit or repository default merge strategies and wraps conflict errors.
// Verifies: 02-REQ-6.4, 02-REQ-6.5, 02-REQ-6.6
func TestGitHub_PR_Merge_TS_02_20(t *testing.T) {
	var mergeMethodSent string
	var returnConflict bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/repos/o/r" {
			// repo settings: merge commit disabled, squash enabled
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"allow_merge_commit": false, "allow_squash_merge": true, "allow_rebase_merge": true}`))
			return
		}
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/merge") {
			if returnConflict {
				w.WriteHeader(http.StatusMethodNotAllowed) // 405
				w.Write([]byte(`{"message": "Pull Request is not mergeable"}`))
				return
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("failed to decode put body: %v", err)
			}
			if m, ok := body["merge_method"].(string); ok {
				mergeMethodSent = m
			}
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"merged": true, "sha": "merged_sha_99", "message": "Pull Request successfully merged"}`))
			return
		}
	}))
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 10}

	// Explicit squash
	res, err := c.MergePullRequest(context.Background(), ref, MergeOptions{Method: MergeMethodSquash})
	if err != nil {
		t.Fatalf("MergePullRequest (explicit squash) failed: %v", err)
	}
	if !res.Merged {
		t.Errorf("expected res.Merged == true, got false")
	}
	if mergeMethodSent != "squash" {
		t.Errorf("expected mergeMethodSent == squash, got %s", mergeMethodSent)
	}

	// Default method: queries repo, selects squash since merge_commit is false
	mergeMethodSent = ""
	resDef, errDef := c.MergePullRequest(context.Background(), ref, MergeOptions{Method: MergeMethodDefault})
	if errDef != nil {
		t.Fatalf("MergePullRequest (default method) failed: %v", errDef)
	}
	if !resDef.Merged {
		t.Errorf("expected resDef.Merged == true, got false")
	}
	if mergeMethodSent != "squash" {
		t.Errorf("expected mergeMethodSent == squash, got %s", mergeMethodSent)
	}

	// Conflict on 405/409
	returnConflict = true
	_, errConflict := c.MergePullRequest(context.Background(), ref, MergeOptions{})
	if !IsConflict(errConflict) {
		t.Fatalf("expected IsConflict(errConflict) == true, got %v", errConflict)
	}
}

// TestGitHub_PR_Unauthenticated verifies 02-REQ-5.7 and 02-REQ-6.7:
// Mutating PR operations reject unauthenticated calls immediately with ErrNoToken.
func TestGitHub_PR_Unauthenticated(t *testing.T) {
	unauth := newTestGitHubClient(Config{})
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 1}

	_, err := unauth.CreatePullRequest(context.Background(), Repo{Owner: "o", Name: "r"}, CreatePullRequestRequest{
		Title: "PR",
		Head:  "feat",
		Base:  "main",
	})
	if !IsNoToken(err) {
		t.Errorf("CreatePullRequest unauthenticated expected ErrNoToken, got %v", err)
	}

	err = unauth.ClosePullRequest(context.Background(), ref)
	if !IsNoToken(err) {
		t.Errorf("ClosePullRequest unauthenticated expected ErrNoToken, got %v", err)
	}

	err = unauth.PostReviewComment(context.Background(), ref, "LGTM")
	if !IsNoToken(err) {
		t.Errorf("PostReviewComment unauthenticated expected ErrNoToken, got %v", err)
	}

	_, err = unauth.MergePullRequest(context.Background(), ref, MergeOptions{})
	if !IsNoToken(err) {
		t.Errorf("MergePullRequest unauthenticated expected ErrNoToken, got %v", err)
	}
}

// A pull request is merged when GitHub says so by its merged member or gives
// a merged_at time, else closed or open; ReadPullRequest and GetPRState
// report the same, and Merged is true exactly when the state is merged.
func TestGitHubPullRequest_ReportsOpenClosedOrMerged(t *testing.T) {
	for _, tc := range []struct{ name, answer, want string }{
		{"open", `"state": "open", "merged": false`, "open"},
		{"closed", `"state": "closed", "merged": false`, "closed"},
		{"merged", `"state": "closed", "merged": true`, "merged"},
		{"merged_at only", `"state": "closed", "merged_at": "2026-10-02T10:00:00Z"`, "merged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := recordingServer(t, func(request) (int, string) {
				return http.StatusOK, `{"number": 3, "head": {"sha": "s"}, ` + tc.answer + `}`
			})
			c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
			ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 3, IsPullRequest: true}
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
			if st.Number != 3 || st.HeadSHA != "s" {
				t.Errorf("GetPRState = %+v, want number 3 and head s", st)
			}
		})
	}
}

// A changed file's status is one of added, modified, deleted and renamed:
// GitHub's copy is an added file, removed a deleted one, and every status
// it adds is modified.
func TestGitHubListChangedFiles_ReportsOneOfFourStatuses(t *testing.T) {
	for _, tc := range []struct{ status, want string }{
		{"added", "added"},
		{"copied", "added"},
		{"removed", "deleted"},
		{"renamed", "renamed"},
		{"modified", "modified"},
		{"changed", "modified"},
		{"unchanged", "modified"},
		{"", "modified"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			srv, _ := recordingServer(t, func(request) (int, string) {
				return http.StatusOK, `[{"filename": "f.go", "status": "` + tc.status + `"}]`
			})
			c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
			l, err := c.ListChangedFiles(context.Background(), IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 3}, Page{Size: 100})
			if err != nil {
				t.Fatal(err)
			}
			if len(l.Items) != 1 || l.Items[0].Status != tc.want {
				t.Errorf("status %q is reported %+v, want %q", tc.status, l.Items, tc.want)
			}
		})
	}
}

// A check run's status is queued, in_progress or completed, and a completed
// run's conclusion one of success, failure, cancelled, skipped, neutral or
// "": GitHub's other words are mapped onto them, and a run that has not
// completed has no conclusion.
func TestGitHubListCheckRuns_ReportsOneVocabulary(t *testing.T) {
	cases := []struct{ status, conclusion, wantStatus, wantConclusion string }{
		{"queued", "null", "queued", ""},
		{"waiting", "null", "queued", ""},
		{"requested", "null", "queued", ""},
		{"pending", "null", "queued", ""},
		{"in_progress", "null", "in_progress", ""},
		{"in_progress", `"success"`, "in_progress", ""},
		{"completed", `"success"`, "completed", "success"},
		{"completed", `"failure"`, "completed", "failure"},
		{"completed", `"neutral"`, "completed", "neutral"},
		{"completed", `"cancelled"`, "completed", "cancelled"},
		{"completed", `"skipped"`, "completed", "skipped"},
		{"completed", `"timed_out"`, "completed", "failure"},
		{"completed", `"action_required"`, "completed", "failure"},
		{"completed", `"startup_failure"`, "completed", "failure"},
		{"completed", `"stale"`, "completed", "cancelled"},
		{"completed", `"other"`, "completed", ""},
		{"completed", "null", "completed", ""},
	}
	runs := make([]string, len(cases))
	for i, tc := range cases {
		runs[i] = fmt.Sprintf(`{"name": "run %d", "status": %q, "conclusion": %s}`, i, tc.status, tc.conclusion)
	}
	srv, _ := recordingServer(t, func(r request) (int, string) {
		if strings.HasSuffix(r.Path, "/check-runs") {
			return http.StatusOK, `{"check_runs": [` + strings.Join(runs, ",") + `]}`
		}
		return http.StatusOK, `{"number": 3, "head": {"sha": "` + strings.Repeat("a", 40) + `"}}`
	})
	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	l, err := c.ListCheckRuns(context.Background(), IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 3}, Page{Size: 100})
	if err != nil || len(l.Items) != len(cases) {
		t.Fatalf("ListCheckRuns = %+v, %v", l, err)
	}
	for i, tc := range cases {
		if got := l.Items[i]; got.Status != tc.wantStatus || got.Conclusion != tc.wantConclusion {
			t.Errorf("(%s, %s) is reported (%s, %q), want (%s, %q)", tc.status, tc.conclusion, got.Status, got.Conclusion, tc.wantStatus, tc.wantConclusion)
		}
	}
}

// A check run's summary is the forge's own: GitHub's output.summary, never
// its title.
func TestGitHubListCheckRuns_ReportsTheForgesOwnSummary(t *testing.T) {
	for _, tc := range []struct{ name, output, want string }{
		{"a summary", `{"title": "t", "summary": "s"}`, "s"},
		{"a title only", `{"title": "t", "summary": ""}`, ""},
		{"a null summary", `{"title": "t", "summary": null}`, ""},
		{"no output", `null`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := recordingServer(t, func(r request) (int, string) {
				if strings.HasSuffix(r.Path, "/check-runs") {
					return http.StatusOK, `{"check_runs": [{"name": "ci", "status": "completed", "conclusion": "success", "output": ` + tc.output + `}]}`
				}
				return http.StatusOK, `{"number": 3, "head": {"sha": "` + strings.Repeat("a", 40) + `"}}`
			})
			c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
			l, err := c.ListCheckRuns(context.Background(), IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 3}, Page{Size: 100})
			if err != nil || len(l.Items) != 1 || l.Items[0].Summary != tc.want {
				t.Errorf("ListCheckRuns = %+v, %v; want summary %q", l, err, tc.want)
			}
		})
	}
}

// A pull request whose head commit GitHub does not give has no check runs,
// and nothing is asked after the pull request read.
func TestGitHubListCheckRuns_WithoutAHeadCommitSendsNothingMore(t *testing.T) {
	srv, rec := recordingServer(t, func(request) (int, string) {
		return http.StatusOK, `{"number": 3, "head": {"ref": "x"}}`
	})
	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	l, err := c.ListCheckRuns(context.Background(), IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 3}, Page{Size: 10})
	if err != nil || len(l.Items) != 0 || l.Next != "" {
		t.Errorf("ListCheckRuns = %+v, %v; want no runs, no next position", l, err)
	}
	if got := rec.all(); len(got) != 1 || got[0].Method != http.MethodGet || got[0].Path != "/repos/o/r/pulls/3" {
		t.Errorf("the forge received %+v, want only the pull request read", got)
	}
}

// A review's state is approved, changes_requested, commented or dismissed:
// a review its author has not submitted, or one in a state outside the
// four, is left out once the page is read, and the next position is still
// named as the forge names it.
func TestGitHubListReviews_ReportsFourStatesWithoutUnsubmittedReviews(t *testing.T) {
	review := func(state string) string {
		return `{"user": {"login": "eve"}, "state": "` + state + `", "body": "b", "submitted_at": "2026-10-01T10:00:00Z"}`
	}
	for _, tc := range []struct {
		name    string
		reviews []string
		want    []string
	}{
		{"every state", []string{review("APPROVED"), review("CHANGES_REQUESTED"), review("COMMENTED"), review("DISMISSED"), review("PENDING"), review("SOMETHING_NEW")},
			[]string{"approved", "changes_requested", "commented", "dismissed"}},
		{"only a pending review", []string{review("PENDING")}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Link", `<`+r.URL.Path+`?page=2>; rel="next"`)
				fmt.Fprintf(w, "[%s]", strings.Join(tc.reviews, ","))
			}))
			t.Cleanup(srv.Close)
			c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
			l, err := c.ListReviews(context.Background(), IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 3}, Page{Size: 6})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range l.Items {
				got = append(got, r.State)
			}
			if !slices.Equal(got, tc.want) || l.Next == "" {
				t.Errorf("states %q next %q, want %q and a next position", got, l.Next, tc.want)
			}
		})
	}
}
