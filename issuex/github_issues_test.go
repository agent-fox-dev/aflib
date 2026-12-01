package issuex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestGitHub_Issue_Create_TS_02_7 verifies TS-02-7:
// CreateIssue posts issue metadata and returns created Issue struct.
// Verifies: 02-REQ-3.1
func TestGitHub_Issue_Create_TS_02_7(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.URL.Path != "/repos/owner/repo/issues" {
			t.Errorf("expected /repos/owner/repo/issues, got %s", r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("failed to decode request body: %v", err)
		}
		if body["title"] != "Bug title" {
			t.Errorf("expected title 'Bug title', got %v", body["title"])
		}
		if body["body"] != "Bug body" {
			t.Errorf("expected body 'Bug body', got %v", body["body"])
		}
		lbls, ok := body["labels"].([]any)
		if !ok || len(lbls) == 0 || lbls[0] != "bug" {
			t.Errorf("expected labels ['bug'], got %v", body["labels"])
		}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{
			"number": 12,
			"title": "Bug title",
			"body": "Bug body",
			"state": "open",
			"html_url": "https://github.com/owner/repo/issues/12",
			"user": {"login": "alice"},
			"labels": [{"name": "bug"}],
			"created_at": "2025-01-01T00:00:00Z",
			"updated_at": "2025-01-01T00:00:00Z"
		}`))
	}))
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	issue, err := c.CreateIssue(context.Background(), Repo{Owner: "owner", Name: "repo"}, CreateIssueRequest{
		Title: "Bug title", Body: "Bug body", Labels: []string{"bug"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if issue.Number != 12 {
		t.Errorf("expected number 12, got %d", issue.Number)
	}
	if issue.Title != "Bug title" {
		t.Errorf("expected title 'Bug title', got %s", issue.Title)
	}
	if issue.Author.Login != "alice" {
		t.Errorf("expected author alice, got %s", issue.Author.Login)
	}
	if len(issue.Labels) != 1 || issue.Labels[0] != "bug" {
		t.Errorf("expected labels ['bug'], got %v", issue.Labels)
	}
	if issue.IsPR {
		t.Errorf("expected IsPR false, got true")
	}
}

// TestGitHub_Issue_Unauthenticated_ErrNoToken_TS_02_8 verifies TS-02-8:
// Unauthenticated mutation operations immediately reject with ErrNoToken without network calls.
// Verifies: 02-REQ-3.2, 02-REQ-4.7, 02-REQ-5.7, 02-REQ-6.7
func TestGitHub_Issue_Unauthenticated_ErrNoToken_TS_02_8(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected HTTP request on unauthenticated mutation: %s %s", r.Method, r.URL.Path)
	}))
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: ""})
	ctx := context.Background()
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 1}
	repo := Repo{Owner: "o", Name: "r"}

	_, err1 := c.CreateIssue(ctx, repo, CreateIssueRequest{Title: "t"})
	if !IsNoToken(err1) {
		t.Errorf("CreateIssue: expected IsNoToken, got %v", err1)
	}

	_, err2 := c.UpdateIssue(ctx, ref, UpdateIssueRequest{Title: new("t")})
	if !IsNoToken(err2) {
		t.Errorf("UpdateIssue: expected IsNoToken, got %v", err2)
	}

	err3 := c.CloseIssue(ctx, ref, "closing")
	if !IsNoToken(err3) {
		t.Errorf("CloseIssue: expected IsNoToken, got %v", err3)
	}

	_, err4 := c.AddComment(ctx, ref, "cmt")
	if !IsNoToken(err4) {
		t.Errorf("AddComment: expected IsNoToken, got %v", err4)
	}

	err5 := c.AddLabels(ctx, ref, []string{"lbl"})
	if !IsNoToken(err5) {
		t.Errorf("AddLabels: expected IsNoToken, got %v", err5)
	}

	err6 := c.RemoveLabel(ctx, ref, "lbl")
	if !IsNoToken(err6) {
		t.Errorf("RemoveLabel: expected IsNoToken, got %v", err6)
	}

	_, _, err7 := c.EnsureLabel(ctx, repo, Label{Name: "lbl"})
	if !IsNoToken(err7) {
		t.Errorf("EnsureLabel: expected IsNoToken, got %v", err7)
	}

	_, err8 := c.CreatePullRequest(ctx, repo, CreatePullRequestRequest{Title: "t"})
	if !IsNoToken(err8) {
		t.Errorf("CreatePullRequest: expected IsNoToken, got %v", err8)
	}

	err9 := c.ClosePullRequest(ctx, ref)
	if !IsNoToken(err9) {
		t.Errorf("ClosePullRequest: expected IsNoToken, got %v", err9)
	}

	err10 := c.PostReviewComment(ctx, ref, "rev")
	if !IsNoToken(err10) {
		t.Errorf("PostReviewComment: expected IsNoToken, got %v", err10)
	}

	_, err11 := c.MergePullRequest(ctx, ref, MergeOptions{})
	if !IsNoToken(err11) {
		t.Errorf("MergePullRequest: expected IsNoToken, got %v", err11)
	}
}

// TestGitHub_Issue_Read_TS_02_9: ReadIssue returns the issue, a pull request
// when GitHub says so, with its first page of 100 comments and the position
// that continues them; a failed comment read still returns the issue, with
// CommentsErr.
func TestGitHub_Issue_Read_TS_02_9(t *testing.T) {
	ctx := context.Background()
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 7}
	forge := func(failComments int) string {
		comments := listHandler(ForgeTypeGitHub, datedComments(ForgeTypeGitHub, 150), failComments, &recorder{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/comments") {
				comments(w, r)
				return
			}
			_, _ = w.Write([]byte(`{"number": 7, "title": "PR issue", "pull_request": {"url": "https://api.github.com/repos/o/r/pulls/7"}}`))
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}

	c := newTestGitHubClient(Config{APIURL: forge(0), Token: "tok"})
	thread, err := c.ReadIssue(ctx, ref)
	if err != nil {
		t.Fatalf("unexpected error on ReadIssue: %v", err)
	}
	if !thread.Issue.IsPR || thread.Issue.Number != 7 {
		t.Errorf("issue %+v, want number 7, a pull request", thread.Issue)
	}
	if len(thread.Comments) != 100 || thread.CommentsNext == "" {
		t.Fatalf("got %d comments and next %q, want the first 100 and a position", len(thread.Comments), thread.CommentsNext)
	}
	rest, err := c.ListComments(ctx, ref, Page{Size: 100, Position: thread.CommentsNext})
	if err != nil || len(rest.Items) != 50 || rest.Next != "" {
		t.Fatalf("continuing gave %d comments, next %q, err %v; want the last 50", len(rest.Items), rest.Next, err)
	}
	inCreationOrder(t, append(thread.Comments, rest.Items...))

	threadFail, errFail := newTestGitHubClient(Config{APIURL: forge(1), Token: "tok"}).ReadIssue(ctx, ref)
	if errFail != nil {
		t.Fatalf("expected nil error on ReadIssue with comment failure, got: %v", errFail)
	}
	if threadFail.Issue.Number != 7 || threadFail.CommentsErr == nil {
		t.Errorf("issue %d, CommentsErr %v; want issue 7 and the comment read's failure", threadFail.Issue.Number, threadFail.CommentsErr)
	}
}

// TestGitHub_Issue_ReadUnauthenticatedNotFound_TS_02_10 verifies TS-02-10:
// ReadIssue wraps ErrNotFound on 404 with private issue guidance for unauthenticated callers.
// Verifies: 02-REQ-3.5
func TestGitHub_Issue_ReadUnauthenticatedNotFound_TS_02_10(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"message": "Not Found"}`))
	}))
	defer srv.Close()

	unauth := newTestGitHubClient(Config{APIURL: srv.URL})
	_, err := unauth.ReadIssue(context.Background(), IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 999})
	if !IsNotFound(err) {
		t.Errorf("expected IsNotFound(err) == true, got %v", err)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "private") {
		t.Errorf("expected error to contain 'private', got %s", err.Error())
	}
}

// TestGitHub_Issue_UpdateAndClose_TS_02_11 verifies TS-02-11:
// UpdateIssue patches issue fields and CloseIssue adds optional comment before closing.
// Verifies: 02-REQ-3.6, 02-REQ-3.7
func TestGitHub_Issue_UpdateAndClose_TS_02_11(t *testing.T) {
	var (
		mu    sync.Mutex
		calls []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/comments") {
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"html_url": "https://cmt/1"}`))
			return
		}
		if r.Method == "PATCH" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Write([]byte(fmt.Sprintf(`{"number": 5, "title": "%v", "state": "%v"}`, body["title"], body["state"])))
			return
		}
	}))
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	ctx := context.Background()
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 5}

	upd, errUpd := c.UpdateIssue(ctx, ref, UpdateIssueRequest{Title: new("New Title")})
	if errUpd != nil {
		t.Fatalf("unexpected error on UpdateIssue: %v", errUpd)
	}
	if upd.Title != "New Title" {
		t.Errorf("expected title 'New Title', got %s", upd.Title)
	}

	errClose := c.CloseIssue(ctx, ref, "Closing as completed")
	if errClose != nil {
		t.Fatalf("unexpected error on CloseIssue: %v", errClose)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) < 3 {
		t.Fatalf("expected at least 3 calls, got %v", calls)
	}
	if calls[1] != "POST /repos/o/r/issues/5/comments" {
		t.Errorf("expected call[1] to be comment POST, got %s", calls[1])
	}
	if calls[2] != "PATCH /repos/o/r/issues/5" {
		t.Errorf("expected call[2] to be issue PATCH, got %s", calls[2])
	}

	// An update sends the fields it sets, an empty value included, and no
	// other.
	for _, tc := range []struct {
		name string
		req  UpdateIssueRequest
		want map[string]any
	}{
		{"only the title", UpdateIssueRequest{Title: new("t")}, map[string]any{"title": "t"}},
		{"only the state", UpdateIssueRequest{State: new("closed")}, map[string]any{"state": "closed"}},
		{"title and labels", UpdateIssueRequest{Title: new("t"), Labels: new([]string{"bug"})}, map[string]any{"title": "t", "labels": []any{"bug"}}},
		{"an empty body", UpdateIssueRequest{Body: new("")}, map[string]any{"body": ""}},
		{"no labels", UpdateIssueRequest{Labels: new([]string{})}, map[string]any{"labels": []any{}}},
		{"a nil label list", UpdateIssueRequest{Labels: new([]string(nil))}, map[string]any{"labels": []any{}}},
		{"no assignees", UpdateIssueRequest{Assignees: new([]string{})}, map[string]any{"assignees": []any{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := recordingServer(t, func(request) (int, string) {
				return 200, `{"number": 5, "title": "from the forge", "state": "closed"}`
			})
			c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
			iss, err := c.UpdateIssue(ctx, ref, tc.req)
			if err != nil || iss.Number != 5 || iss.Title != "from the forge" || iss.State != "closed" {
				t.Fatalf("UpdateIssue = %+v, %v; want the issue the forge answered", iss, err)
			}
			reqs := rec.all()
			if len(reqs) != 1 || reqs[0].Method != http.MethodPatch || reqs[0].Path != "/repos/o/r/issues/5" {
				t.Fatalf("requests %+v, want one PATCH /repos/o/r/issues/5", reqs)
			}
			if !reflect.DeepEqual(reqs[0].Body, tc.want) {
				t.Errorf("PATCH body %v, want %v", reqs[0].Body, tc.want)
			}
		})
	}
}

// TestGitHub_UpdateIssue_RefusesWhatItCannotSend: an update that sets
// nothing, or a state GitHub does not have, is refused before anything is
// sent.
func TestGitHub_UpdateIssue_RefusesWhatItCannotSend(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  UpdateIssueRequest
		want string
	}{
		{"nothing set", UpdateIssueRequest{}, "sets nothing"},
		{"an unknown state", UpdateIssueRequest{State: new("done")}, `"done"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := recordingServer(t, func(request) (int, string) { return 200, `{"number": 5}` })
			c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
			iss, err := c.UpdateIssue(context.Background(), IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 5}, tc.req)
			if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(fmt.Sprint(err), tc.want) || !reflect.DeepEqual(iss, Issue{}) {
				t.Errorf("UpdateIssue = %+v, %v; want the zero Issue and ErrInvalidRequest naming %s", iss, err, tc.want)
			}
			if n := len(rec.all()); n != 0 {
				t.Errorf("%d requests sent, want none", n)
			}
		})
	}
}

// TestGitHub_Issue_List_TS_02_12: ListIssues asks GitHub for one page of the
// filter's issues, an empty filter's defaults filled in, and leaves out the
// pull requests the issue list holds.
func TestGitHub_Issue_List_TS_02_12(t *testing.T) {
	ctx := context.Background()
	repo := Repo{Owner: "o", Name: "r"}
	t.Run("pull requests left out", func(t *testing.T) {
		items := []string{fmt.Sprintf(ghIssueJSON, 1), fmt.Sprintf(ghPullJSON, 2), fmt.Sprintf(ghIssueJSON, 3)}
		srv, _ := listServer(t, ForgeTypeGitHub, items, 0)
		c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
		first, err := c.ListIssues(ctx, repo, IssueFilter{}, Page{Size: 2})
		if err != nil || len(first.Items) != 1 || first.Items[0].Number != 1 || first.Items[0].IsPR || first.Next == "" {
			t.Fatalf("first page %+v, err %v; want issue 1 and a next position", first, err)
		}
		second, err := c.ListIssues(ctx, repo, IssueFilter{}, Page{Size: 2, Position: first.Next})
		if err != nil || len(second.Items) != 1 || second.Items[0].Number != 3 || second.Next != "" {
			t.Errorf("second page %+v, err %v; want issue 3 and no next position", second, err)
		}
	})
	t.Run("a page of pull requests only", func(t *testing.T) {
		items := []string{fmt.Sprintf(ghPullJSON, 1), fmt.Sprintf(ghPullJSON, 2), fmt.Sprintf(ghIssueJSON, 3)}
		srv, _ := listServer(t, ForgeTypeGitHub, items, 0)
		c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
		first, err := c.ListIssues(ctx, repo, IssueFilter{}, Page{Size: 2})
		if err != nil || len(first.Items) != 0 || first.Next == "" {
			t.Fatalf("first page %+v, err %v; want no issues and a next position", first, err)
		}
		second, err := c.ListIssues(ctx, repo, IssueFilter{}, Page{Size: 2, Position: first.Next})
		if err != nil || len(second.Items) != 1 || second.Items[0].Number != 3 || second.Next != "" {
			t.Errorf("second page %+v, err %v; want issue 3 and no next position", second, err)
		}
	})
	cases := []struct {
		name   string
		filter IssueFilter
		want   url.Values
	}{
		{"an empty filter", IssueFilter{}, url.Values{"state": {"open"}, "sort": {"created"}, "direction": {"desc"}}},
		{"every field", IssueFilter{State: "all", Sort: "updated", Direction: "asc", Labels: []string{"bug", "p1"}, Assignee: "ada"},
			url.Values{"state": {"all"}, "sort": {"updated"}, "direction": {"asc"}, "labels": {"bug,p1"}, "assignee": {"ada"}}},
		{"closed", IssueFilter{State: "closed"}, url.Values{"state": {"closed"}, "sort": {"created"}, "direction": {"desc"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := listServer(t, ForgeTypeGitHub, nil, 0)
			_, err := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"}).ListIssues(ctx, repo, tc.filter, Page{Size: 10})
			tc.want.Set("per_page", "10")
			tc.want.Set("page", "1")
			reqs := rec.all()
			if err != nil || len(reqs) != 1 || !reflect.DeepEqual(reqs[0].Query, tc.want) {
				t.Errorf("the forge saw %+v (err %v), want one request with the query %v", reqs, err, tc.want)
			}
		})
	}
}

// TestGitHub_Comment_Operations_TS_02_13: AddComment posts a comment and
// returns its URL, and ListComments reads the comments a page at a time,
// oldest first.
func TestGitHub_Comment_Operations_TS_02_13(t *testing.T) {
	comments := listHandler(ForgeTypeGitHub, datedComments(ForgeTypeGitHub, 150), 0, &recorder{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["body"] != "test comment" {
				t.Errorf("expected body 'test comment', got %s", body["body"])
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"html_url": "https://github.com/o/r/issues/1#issuecomment-1"}`))
			return
		}
		comments(w, r)
	}))
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	ctx := context.Background()
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 1}

	url, err := c.AddComment(ctx, ref, "test comment")
	if err != nil {
		t.Fatalf("unexpected error on AddComment: %v", err)
	}
	if url != "https://github.com/o/r/issues/1#issuecomment-1" {
		t.Errorf("expected html_url 'https://github.com/o/r/issues/1#issuecomment-1', got %s", url)
	}

	first, err := c.ListComments(ctx, ref, Page{Size: 100})
	if err != nil || len(first.Items) != 100 || first.Next == "" {
		t.Fatalf("first page: %d comments, next %q, err %v; want 100 and a position", len(first.Items), first.Next, err)
	}
	rest, err := c.ListComments(ctx, ref, Page{Size: 100, Position: first.Next})
	if err != nil || len(rest.Items) != 50 || rest.Next != "" {
		t.Fatalf("second page: %d comments, next %q, err %v; want the last 50", len(rest.Items), rest.Next, err)
	}
	all := append(first.Items, rest.Items...)
	if !slices.Equal(commentNumbers(all), upTo(150)) {
		t.Errorf("comments %v, want 1 to 150", commentNumbers(all))
	}
	inCreationOrder(t, all)
}

// TestGitHub_Label_Add_TS_02_14 verifies TS-02-14:
// AddLabels appends labels on issues and skips network requests for empty label slices.
// Verifies: 02-REQ-4.3, 02-REQ-4.4
func TestGitHub_Label_Add_TS_02_14(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if r.Method != "POST" {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.URL.Path != "/repos/o/r/issues/10/labels" {
			t.Errorf("expected /repos/o/r/issues/10/labels, got %s", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		lbls, ok := body["labels"].([]any)
		if !ok || len(lbls) != 2 {
			t.Errorf("expected 2 labels, got %v", body["labels"])
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`[{"name": "bug"}, {"name": "ui"}]`))
	}))
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 10}

	// Empty labels: should not touch server
	if err := c.AddLabels(context.Background(), ref, []string{}); err != nil {
		t.Errorf("expected nil error on empty labels, got %v", err)
	}
	if called {
		t.Errorf("expected server not to be called on empty labels")
	}

	// Non-empty labels: calls server
	if err := c.AddLabels(context.Background(), ref, []string{"bug", "ui"}); err != nil {
		t.Errorf("expected nil error on non-empty labels, got %v", err)
	}
	if !called {
		t.Errorf("expected server to be called on non-empty labels")
	}
}

// TestGitHub_Label_Idempotent_TS_02_15: RemoveLabel treats a missing label
// as removed, every owner, name and label in a path stays one segment, and
// EnsureLabel creates a label or returns the one the repository holds,
// unchanged.
func TestGitHub_Label_Idempotent_TS_02_15(t *testing.T) {
	ctx := context.Background()
	repo := Repo{Owner: "o", Name: "r"}

	t.Run("a missing label is removed", func(t *testing.T) {
		srv, _ := recordingServer(t, func(r request) (int, string) {
			if r.Method == http.MethodGet {
				return http.StatusOK, `{"number": 10}`
			}
			return http.StatusNotFound, `{}`
		})
		c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
		if err := c.RemoveLabel(ctx, IssueRef{Repo: repo, Number: 10}, "special label"); err != nil {
			t.Errorf("RemoveLabel on 404: %v", err)
		}
	})

	checkGitHubPathValues(t, repo)

	// held is a repository where another caller creates the label bug,
	// coloured 00ff00, between this caller's read of it and its create,
	// which GitHub answers 422 already_exists.
	held := func() func(request) (int, string) {
		reads := 0
		return func(r request) (int, string) {
			if r.Method == http.MethodGet && r.Path == "/repos/o/r/labels/bug" {
				reads++
				if reads == 1 {
					return http.StatusNotFound, `{"message": "Not Found"}`
				}
			}
			switch {
			case r.Method == http.MethodPost && r.Body["name"] == "bug":
				return http.StatusUnprocessableEntity, `{"message": "Validation Failed", "errors": [{"resource": "Label", "code": "already_exists", "field": "name"}]}`
			case r.Method == http.MethodPost:
				return http.StatusCreated, fmt.Sprintf(`{"name": %q, "color": "aa0000", "description": null}`, r.Body["name"])
			case r.Method == http.MethodGet && r.Path == "/repos/o/r/labels/bug":
				return http.StatusOK, `{"name": "bug", "color": "00ff00", "description": "held"}`
			}
			return http.StatusNotFound, `{"message": "Not Found"}`
		}
	}
	for _, tc := range []struct {
		name    string
		label   Label
		want    Label
		existed bool
	}{
		{"a new label is created", Label{Name: "p0", Color: "#ff0000"}, Label{Name: "p0", Color: "aa0000"}, false},
		{"a held label is returned unchanged", Label{Name: "bug", Color: "ff0000", Description: "new"}, Label{Name: "bug", Color: "00ff00", Description: "held"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := recordingServer(t, held())
			c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
			l, existed, err := c.EnsureLabel(ctx, repo, tc.label)
			if err != nil || existed != tc.existed || l != tc.want {
				t.Errorf("EnsureLabel = %+v, %v, %v; want %+v, %v", l, existed, err, tc.want, tc.existed)
			}
			creates := rec.find(http.MethodPost, "/repos/o/r/labels")
			if len(creates) != 1 || creates[0].Body["color"] != "ff0000" {
				t.Errorf("creates %+v, want one with color ff0000", creates)
			}
			for _, q := range rec.all() {
				if q.Method == http.MethodPatch || q.Method == http.MethodPut {
					t.Errorf("a label was changed: %s %s", q.Method, q.Path)
				}
			}
		})
	}

	t.Run("a refused create is a failure", func(t *testing.T) {
		srv, rec := recordingServer(t, func(r request) (int, string) {
			if r.Method == http.MethodGet {
				return http.StatusNotFound, `{"message": "Not Found"}`
			}
			return http.StatusUnprocessableEntity, `{"message": "Validation Failed", "errors": [{"resource": "Label", "code": "invalid", "field": "color"}]}`
		})
		c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
		if _, _, err := c.EnsureLabel(ctx, repo, Label{Name: "bug", Color: "zz"}); err == nil || len(rec.all()) != 2 {
			t.Errorf("err %v after %d requests; want the 422 after the read, and no second read", err, len(rec.all()))
		}
	})

	t.Run("two callers create it once", func(t *testing.T) {
		var mu sync.Mutex
		created := false
		srv, _ := recordingServer(t, func(r request) (int, string) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case r.Method == http.MethodPost && !created:
				created = true
				return http.StatusCreated, `{"name": "p1", "color": "ff0000", "description": null}`
			case r.Method == http.MethodPost:
				return http.StatusUnprocessableEntity, `{"message": "Validation Failed", "errors": [{"resource": "Label", "code": "already_exists", "field": "name"}]}`
			case r.Method == http.MethodGet && created:
				return http.StatusOK, `{"name": "p1", "color": "ff0000", "description": null}`
			}
			return http.StatusNotFound, `{"message": "Not Found"}`
		})
		c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
		checkConcurrentEnsure(t, c, repo, Label{Name: "p1", Color: "ff0000"})
	})
}

// checkGitHubPathValues checks, as subtests of t, that every label, owner
// and repository name GitHub's paths carry stays one segment and reads back
// unchanged.
func checkGitHubPathValues(t *testing.T, repo Repo) {
	ctx := context.Background()
	for _, tc := range []struct{ label, escaped string }{
		{".", "%2E"},
		{"..", "%2E%2E"},
		{"type/bug", "type%2Fbug"},
		{"needs triage", "needs%20triage"},
		{"a?b", "a%3Fb"},
		{"a#b", "a%23b"},
		{"100%", "100%25"},
	} {
		t.Run("label "+tc.escaped, func(t *testing.T) {
			rt := &RecordingTransport{Respond: func(r *http.Request) *http.Response {
				if r.Method == http.MethodPost {
					return Answer(r, http.StatusUnprocessableEntity, `{"message": "Validation Failed", "errors": [{"resource": "Label", "code": "already_exists", "field": "name"}]}`)
				}
				return Answer(r, http.StatusOK, `{"name": "x"}`)
			}}
			c := newTestGitHubClient(Config{Token: "tok", Transport: rt})
			if err := c.RemoveLabel(ctx, IssueRef{Repo: repo, Number: 1}, tc.label); err != nil {
				t.Fatal(err)
			}
			checkPathValue(t, rt.Last(), "/repos/o/r/issues/1/labels/"+tc.escaped, 7, tc.label)
			if _, _, err := c.EnsureLabel(ctx, repo, Label{Name: tc.label}); err != nil {
				t.Fatal(err)
			}
			checkPathValue(t, rt.Last(), "/repos/o/r/labels/"+tc.escaped, 5, tc.label)
		})
	}

	for _, tc := range []struct {
		name string
		repo Repo
		want string
	}{
		{"owner %2E%2E", Repo{Owner: "..", Name: "r"}, "/repos/%2E%2E/r"},
		{"name %2E%2E", Repo{Owner: "o", Name: ".."}, "/repos/o/%2E%2E"},
		{"name a%2Fb", Repo{Owner: "o", Name: "a/b"}, "/repos/o/a%2Fb"},
	} {
		t.Run("repository "+tc.name, func(t *testing.T) {
			rt := &RecordingTransport{}
			c := newTestGitHubClient(Config{Token: "tok", Transport: rt})
			if _, err := c.GetRepository(ctx, tc.repo); err != nil {
				t.Fatal(err)
			}
			checkPathValue(t, rt.Last(), tc.want, 3, tc.repo.Name)
		})
	}
}

// checkPathValue checks that req went to the escaped request URI want, of
// segments segments, whose last segment reads back as value.
func checkPathValue(t *testing.T, req *http.Request, want string, segments int, value string) {
	t.Helper()
	if req == nil {
		t.Fatalf("no request sent, want %s", want)
	}
	uri := req.URL.RequestURI()
	if uri != want {
		t.Errorf("request URI %s, want %s", uri, want)
	}
	parts := strings.Split(strings.TrimPrefix(uri, "/"), "/")
	if len(parts) != segments {
		t.Errorf("request URI %s has %d segments, want %d", uri, len(parts), segments)
	}
	if got, err := url.PathUnescape(parts[len(parts)-1]); err != nil || got != value {
		t.Errorf("last segment reads %q (%v), want %q", got, err, value)
	}
}

// checkConcurrentEnsure has two callers ensure label at once, against a
// forge that creates it once: both get the same label, and exactly one of
// them created it.
func checkConcurrentEnsure(t *testing.T, c Client, repo Repo, label Label) {
	t.Helper()
	var wg sync.WaitGroup
	labels := make([]Label, 2)
	existed := make([]bool, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Go(func() { labels[i], existed[i], errs[i] = c.EnsureLabel(context.Background(), repo, label) })
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("errors %v", errs)
	}
	if labels[0] != labels[1] || labels[0].Name != label.Name || existed[0] == existed[1] {
		t.Errorf("labels %+v, existed %v; want the same label, created once", labels, existed)
	}
}

// An issue is open or closed: closed is closed, every other state open.
func TestGitHubReadIssue_ReportsOpenOrClosed(t *testing.T) {
	for _, tc := range []struct{ state, want string }{
		{"open", "open"},
		{"closed", "closed"},
		{"archived", "open"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			srv, _ := recordingServer(t, func(r request) (int, string) {
				if strings.HasSuffix(r.Path, "/comments") {
					return http.StatusOK, `[]`
				}
				return http.StatusOK, `{"number": 5, "title": "t", "state": "` + tc.state + `"}`
			})
			c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
			th, err := c.ReadIssue(context.Background(), IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 5})
			if err != nil {
				t.Fatal(err)
			}
			if th.Issue.State != tc.want {
				t.Errorf("state %q is reported %q, want %q", tc.state, th.Issue.State, tc.want)
			}
		})
	}
}

// answer is one status and JSON body a test forge answers.
type answer struct {
	status int
	body   string
}

// labelForge answers the reads of a label with reads, one after the other
// (404 once they run out), and its create with create, recording each
// request.
func labelForge(t *testing.T, reads []answer, create answer) (*httptest.Server, *recorder) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	return recordingServer(t, func(r request) (int, string) {
		if r.Method == http.MethodPost {
			return create.status, create.body
		}
		mu.Lock()
		defer mu.Unlock()
		if n >= len(reads) {
			return http.StatusNotFound, `{"message": "404 Not Found"}`
		}
		n++
		return reads[n-1].status, reads[n-1].body
	})
}

// methods is the methods of the requests a recorder saw, in order.
func methods(rec *recorder) []string {
	var out []string
	for _, q := range rec.all() {
		out = append(out, q.Method)
	}
	return out
}

// Removing a label GitHub answers 404 for reads the issue: one that exists
// does not carry the label, and the removal succeeds; one that does not
// is the forge's not-found failure; any other failure of the read is that
// failure.
func TestGitHubRemoveLabel_ReportsAnIssueThatDoesNotExist(t *testing.T) {
	notFound := answer{http.StatusNotFound, `{"message": "Not Found"}`}
	for _, tc := range []struct {
		name          string
		delete, issue answer
		status        int // of the *Error, 0 for none
		requests      int
	}{
		{"the label is removed", answer{http.StatusOK, `[]`}, answer{}, 0, 1},
		{"the issue does not carry it", notFound, answer{http.StatusOK, `{"number": 10}`}, 0, 2},
		{"the issue does not exist", notFound, notFound, http.StatusNotFound, 2},
		{"the issue cannot be read", notFound, answer{http.StatusInternalServerError, `{"message": "boom"}`}, http.StatusInternalServerError, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := recordingServer(t, func(r request) (int, string) {
				if r.Method == http.MethodDelete {
					return tc.delete.status, tc.delete.body
				}
				return tc.issue.status, tc.issue.body
			})
			c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
			err := c.RemoveLabel(context.Background(), IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 10}, "bug")
			var e *Error
			switch {
			case tc.status == 0 && err != nil:
				t.Errorf("err = %v, want none", err)
			case tc.status != 0 && (!errors.As(err, &e) || e.Kind != KindStatus || e.Status != tc.status || IsNotFound(err) != (tc.status == http.StatusNotFound)):
				t.Errorf("err = %v, want an *Error of status %d", err, tc.status)
			}
			if got := rec.all(); len(got) != tc.requests || len(got) == 2 && (got[1].Method != http.MethodGet || got[1].Path != "/repos/o/r/issues/10") {
				t.Errorf("requests %+v, want %d, the second the issue read", got, tc.requests)
			}
		})
	}
}

// Ensuring a label reads it first: one the repository holds is returned,
// with no create; one it does not is created; a create GitHub answers
// already_exists reads the label again, and the create's failure stands
// when that read finds none; every other failure is returned as it is.
func TestGitHubEnsureLabel_ReadsTheLabelBeforeItCreatesIt(t *testing.T) {
	held := answer{http.StatusOK, `{"name": "bug", "color": "00ff00", "description": "held"}`}
	notFound := answer{http.StatusNotFound, `{"message": "Not Found"}`}
	exists := answer{http.StatusUnprocessableEntity, `{"message": "Validation Failed", "errors": [{"resource": "Label", "code": "already_exists", "field": "name"}]}`}
	created := answer{http.StatusCreated, `{"name": "bug", "color": "ff0000", "description": null}`}
	for _, tc := range []struct {
		name     string
		reads    []answer
		create   answer
		want     Label
		existed  bool
		status   int // of the *Error, 0 for none
		requests []string
	}{
		{"held", []answer{held}, created, Label{Name: "bug", Color: "00ff00", Description: "held"}, true, 0, []string{"GET"}},
		{"created", []answer{notFound}, created, Label{Name: "bug", Color: "ff0000"}, false, 0, []string{"GET", "POST"}},
		{"created meanwhile", []answer{notFound, held}, exists, Label{Name: "bug", Color: "00ff00", Description: "held"}, true, 0, []string{"GET", "POST", "GET"}},
		{"said to exist, not found", []answer{notFound, notFound}, exists, Label{}, false, http.StatusUnprocessableEntity, []string{"GET", "POST", "GET"}},
		{"the read fails", []answer{{http.StatusInternalServerError, `{"message": "boom"}`}}, created, Label{}, false, http.StatusInternalServerError, []string{"GET"}},
		{"the create is refused", []answer{notFound}, answer{http.StatusForbidden, `{"message": "Must have admin rights"}`}, Label{}, false, http.StatusForbidden, []string{"GET", "POST"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := labelForge(t, tc.reads, tc.create)
			c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
			l, existed, err := c.EnsureLabel(context.Background(), Repo{Owner: "o", Name: "r"}, Label{Name: "bug", Color: "ff0000"})
			var e *Error
			if tc.status == 0 && err != nil || tc.status != 0 && (!errors.As(err, &e) || e.Status != tc.status) {
				t.Errorf("err = %v, want status %d", err, tc.status)
			}
			if l != tc.want || existed != tc.existed {
				t.Errorf("EnsureLabel = %+v, %v; want %+v, %v", l, existed, tc.want, tc.existed)
			}
			if got := methods(rec); !slices.Equal(got, tc.requests) {
				t.Errorf("requests %v, want %v", got, tc.requests)
			}
		})
	}
}

// A label GitHub holds is returned with its colour in lower case and an
// empty description when it has none.
func TestGitHubEnsureLabel_ReportsTheColourInLowerCase(t *testing.T) {
	srv, _ := labelForge(t, []answer{{http.StatusOK, `{"name": "bug", "color": "AA00BB"}`}}, answer{})
	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	l, existed, err := c.EnsureLabel(context.Background(), Repo{Owner: "o", Name: "r"}, Label{Name: "bug"})
	if err != nil || !existed || l != (Label{Name: "bug", Color: "aa00bb"}) {
		t.Errorf("EnsureLabel = %+v, %v, %v; want bug aa00bb, true", l, existed, err)
	}
}
