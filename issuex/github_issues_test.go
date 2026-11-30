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

	err7 := c.CreateLabel(ctx, repo, Label{Name: "lbl"})
	if !IsNoToken(err7) {
		t.Errorf("CreateLabel: expected IsNoToken, got %v", err7)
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

// TestGitHub_Label_Idempotent_TS_02_15 verifies TS-02-15:
// RemoveLabel and CreateLabel perform idempotent label mutations on GitHub.
// Verifies: 02-REQ-4.5, 02-REQ-4.6
func TestGitHub_Label_Idempotent_TS_02_15(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			if r.URL.EscapedPath() != "/repos/o/r/issues/10/labels/special%20label" {
				t.Errorf("expected /repos/o/r/issues/10/labels/special%%20label, got %s", r.URL.EscapedPath())
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == "POST" {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["color"] != "ff0000" {
				t.Errorf("expected color 'ff0000', got %s", body["color"])
			}
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"message": "Validation Failed", "errors": [{"resource": "Label", "code": "already_exists", "field": "name"}]}`))
			return
		}
	}))
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 10}

	errRem := c.RemoveLabel(context.Background(), ref, "special label")
	if errRem != nil {
		t.Errorf("expected nil error on RemoveLabel 404, got %v", errRem)
	}

	errCreate := c.CreateLabel(context.Background(), Repo{Owner: "o", Name: "r"}, Label{
		Name: "special label", Color: "#ff0000", Description: "desc",
	})
	if errCreate != nil {
		t.Errorf("expected nil error on CreateLabel 422 already_exists, got %v", errCreate)
	}
}
