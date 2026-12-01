package issuex

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TS-03-9: CreateIssue posts issue metadata and returns created Issue with normalized open state
func TestGitLab_CreateIssue_TS_03_9(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.URL.EscapedPath() != "/api/v4/projects/org%2Frepo/issues" {
			t.Errorf("expected path /api/v4/projects/org%%2Frepo/issues, got %s", r.URL.EscapedPath())
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("failed to decode body: %v", err)
		}
		if req["title"] != "Bug title" {
			t.Errorf("expected title 'Bug title', got %v", req["title"])
		}
		if req["description"] != "Bug description" {
			t.Errorf("expected description 'Bug description', got %v", req["description"])
		}
		if req["labels"] != "bug,triage" {
			t.Errorf("expected labels 'bug,triage', got %v", req["labels"])
		}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{
			"iid": 42,
			"title": "Bug title",
			"description": "Bug description",
			"state": "opened",
			"web_url": "https://gitlab.com/org/repo/-/issues/42",
			"author": {"username": "alice"},
			"labels": ["bug", "triage"],
			"created_at": "2025-01-01T00:00:00Z",
			"updated_at": "2025-01-01T00:00:00Z"
		}`))
	}))
	defer srv.Close()

	c, err := New(Config{Forge: ForgeTypeGitLab, APIURL: srv.URL, Token: "glpat-tok"})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	iss, err := c.CreateIssue(context.Background(), Repo{Owner: "org", Name: "repo"}, CreateIssueRequest{
		Title:  "Bug title",
		Body:   "Bug description",
		Labels: []string{"bug", "triage"},
	})
	if err != nil {
		t.Fatalf("CreateIssue failed: %v", err)
	}
	if iss.Number != 42 {
		t.Errorf("expected Number 42, got %d", iss.Number)
	}
	if iss.State != "open" {
		t.Errorf("expected State 'open', got %s", iss.State)
	}
	if iss.IsPR != false {
		t.Errorf("expected IsPR false, got %v", iss.IsPR)
	}
	if iss.Author.Login != "alice" {
		t.Errorf("expected Author.Login 'alice', got %s", iss.Author.Login)
	}
}

// TS-03-10: Issue lifecycle and label mutations without token are rejected with ErrNoToken
func TestGitLab_UnauthenticatedMutations_TS_03_10(t *testing.T) {
	c, err := New(Config{Forge: ForgeTypeGitLab, APIURL: "https://gitlab.example.com"})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	ref := IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 1}

	_, err1 := c.CreateIssue(context.Background(), ref.Repo, CreateIssueRequest{Title: "T"})
	if !IsNoToken(err1) {
		t.Errorf("CreateIssue: expected IsNoToken, got %v", err1)
	}

	_, err2 := c.UpdateIssue(context.Background(), ref, UpdateIssueRequest{})
	if !IsNoToken(err2) {
		t.Errorf("UpdateIssue: expected IsNoToken, got %v", err2)
	}

	err3 := c.CloseIssue(context.Background(), ref, "")
	if !IsNoToken(err3) {
		t.Errorf("CloseIssue: expected IsNoToken, got %v", err3)
	}

	_, err4 := c.AddComment(context.Background(), ref, "hello")
	if !IsNoToken(err4) {
		t.Errorf("AddComment: expected IsNoToken, got %v", err4)
	}

	err5 := c.AddLabels(context.Background(), ref, []string{"bug"})
	if !IsNoToken(err5) {
		t.Errorf("AddLabels: expected IsNoToken, got %v", err5)
	}

	err6 := c.RemoveLabel(context.Background(), ref, "bug")
	if !IsNoToken(err6) {
		t.Errorf("RemoveLabel: expected IsNoToken, got %v", err6)
	}

	_, _, err7 := c.EnsureLabel(context.Background(), ref.Repo, Label{Name: "bug"})
	if !IsNoToken(err7) {
		t.Errorf("EnsureLabel: expected IsNoToken, got %v", err7)
	}
}

// TestGitLab_ReadIssue_TS_03_11: ReadIssue returns the issue with its first
// page of 100 notes, system notes left out, and the position that continues
// them.
func TestGitLab_ReadIssue_TS_03_11(t *testing.T) {
	notes := listHandler(ForgeTypeGitLab, datedComments(ForgeTypeGitLab, 150, 10, 20, 30), 0, &recorder{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v4/projects/org%2Frepo/issues/5":
			_, _ = w.Write([]byte(`{
				"iid": 5, "title": "Title", "description": "Desc", "state": "opened",
				"author": {"username": "bob"}, "web_url": "https://gitlab.com/org/repo/-/issues/5"
			}`))
		case "/api/v4/projects/org%2Frepo/issues/5/notes":
			notes(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Forge: ForgeTypeGitLab, APIURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	ref := IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 5}
	thread, err := c.ReadIssue(context.Background(), ref)
	if err != nil {
		t.Fatalf("ReadIssue failed: %v", err)
	}
	if thread.Issue.Number != 5 || thread.Issue.State != "open" || thread.Issue.IsPR {
		t.Errorf("issue %+v, want number 5, open, not a merge request", thread.Issue)
	}
	if len(thread.Comments) != 97 || thread.CommentsNext == "" {
		t.Fatalf("got %d comments and next %q, want the 97 of the first page and a position", len(thread.Comments), thread.CommentsNext)
	}
	rest, err := c.ListComments(context.Background(), ref, Page{Size: 100, Position: thread.CommentsNext})
	if err != nil || len(rest.Items) != 50 || rest.Next != "" {
		t.Fatalf("continuing gave %d comments, next %q, err %v; want the last 50", len(rest.Items), rest.Next, err)
	}
	inCreationOrder(t, append(thread.Comments, rest.Items...))
}

// TS-03-12: ReadIssue handles comment fetch failure gracefully and annotates unauthenticated 404 errors
func TestGitLab_ReadIssue_CommentsErrAndUnauth404_TS_03_12(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == "/api/v4/projects/org%2Frepo/issues/7" {
			w.Write([]byte(`{"iid": 7, "title": "Issue 7", "state": "opened", "author": {"username": "u"}}`))
			return
		}
		if r.URL.EscapedPath() == "/api/v4/projects/org%2Frepo/issues/7/notes" {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"message": "notes service unavailable"}`))
			return
		}
		if r.URL.EscapedPath() == "/api/v4/projects/org%2Frepo/issues/99" {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"message": "404 Not Found"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cAuth, err := New(Config{Forge: ForgeTypeGitLab, APIURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	thread, err := cAuth.ReadIssue(context.Background(), IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 7})
	if err != nil {
		t.Fatalf("expected nil error from ReadIssue, got %v", err)
	}
	if thread.Issue.Number != 7 {
		t.Errorf("expected Issue.Number 7, got %d", thread.Issue.Number)
	}
	if thread.CommentsErr == nil || len(thread.Comments) != 0 || thread.CommentsNext != "" {
		t.Errorf("CommentsErr %v, %d comments, next %q; want the failure and no comments", thread.CommentsErr, len(thread.Comments), thread.CommentsNext)
	}

	cUnauth, err := New(Config{Forge: ForgeTypeGitLab, APIURL: srv.URL})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	_, errNotFound := cUnauth.ReadIssue(context.Background(), IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 99})
	if !IsNotFound(errNotFound) {
		t.Errorf("expected IsNotFound(err) == true, got %v", errNotFound)
	}
	if !strings.Contains(errNotFound.Error(), "GITLAB_TOKEN") {
		t.Errorf("expected error message to mention GITLAB_TOKEN, got %v", errNotFound)
	}
}

// TS-03-13: UpdateIssue modifies issue attributes and CloseIssue posts closing comment before closing issue
func TestGitLab_UpdateAndCloseIssue_TS_03_13(t *testing.T) {
	var updatedBody string
	var stateEvent string
	var postedComment string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/notes") {
			var req map[string]any
			json.NewDecoder(r.Body).Decode(&req)
			if b, ok := req["body"].(string); ok {
				postedComment = b
			}
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"id": 10, "web_url": "https://gitlab.com/n/10"}`))
			return
		}
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/issues/12") {
			var req map[string]any
			json.NewDecoder(r.Body).Decode(&req)
			if desc, ok := req["description"].(string); ok {
				updatedBody = desc
			}
			if se, ok := req["state_event"].(string); ok {
				stateEvent = se
			}
			w.Write([]byte(`{"iid": 12, "title": "T", "description": "new body", "state": "closed", "author": {"username": "u"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c, err := New(Config{Forge: ForgeTypeGitLab, APIURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	ref := IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 12}
	newBody := "new body"
	iss, err := c.UpdateIssue(context.Background(), ref, UpdateIssueRequest{Body: &newBody})
	if err != nil {
		t.Fatalf("UpdateIssue failed: %v", err)
	}
	if iss.Body != "new body" {
		t.Errorf("expected Body 'new body', got %s", iss.Body)
	}
	if updatedBody != "new body" {
		t.Errorf("expected server received updated body 'new body', got %s", updatedBody)
	}

	errClose := c.CloseIssue(context.Background(), ref, "resolved in v2")
	if errClose != nil {
		t.Fatalf("CloseIssue failed: %v", errClose)
	}
	if postedComment != "resolved in v2" {
		t.Errorf("expected posted comment 'resolved in v2', got %s", postedComment)
	}
	if stateEvent != "close" {
		t.Errorf("expected state_event 'close', got %s", stateEvent)
	}

	// An update sends the fields it sets in GitLab's terms, an empty value
	// included, and no other; GitLab does not take assignees by name, so
	// they are left out.
	for _, tc := range []struct {
		name string
		req  UpdateIssueRequest
		want map[string]any
	}{
		{"only the title", UpdateIssueRequest{Title: new("t")}, map[string]any{"title": "t"}},
		{"only the state", UpdateIssueRequest{State: new("closed")}, map[string]any{"state_event": "close"}},
		{"reopened", UpdateIssueRequest{State: new("open")}, map[string]any{"state_event": "reopen"}},
		{"title and labels", UpdateIssueRequest{Title: new("t"), Labels: new([]string{"bug", "p1"})}, map[string]any{"title": "t", "labels": "bug,p1"}},
		{"an empty body", UpdateIssueRequest{Body: new("")}, map[string]any{"description": ""}},
		{"no labels", UpdateIssueRequest{Labels: new([]string{})}, map[string]any{"labels": ""}},
		{"title and assignees", UpdateIssueRequest{Title: new("t"), Assignees: new([]string{"ada"})}, map[string]any{"title": "t"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := recordingServer(t, func(request) (int, string) {
				return 200, `{"iid": 12, "title": "from the forge", "state": "closed"}`
			})
			c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
			iss, err := c.UpdateIssue(context.Background(), ref, tc.req)
			if err != nil || iss.Number != 12 || iss.Title != "from the forge" || iss.State != "closed" {
				t.Fatalf("UpdateIssue = %+v, %v; want the issue the forge answered", iss, err)
			}
			reqs := rec.all()
			if len(reqs) != 1 || reqs[0].Method != http.MethodPut || reqs[0].Path != "/api/v4/projects/org/repo/issues/12" {
				t.Fatalf("requests %+v, want one PUT of issue 12", reqs)
			}
			if !reflect.DeepEqual(reqs[0].Body, tc.want) {
				t.Errorf("PUT body %v, want %v", reqs[0].Body, tc.want)
			}
		})
	}
}

// TestGitLab_UpdateIssue_RefusesWhatItCannotSend: an update that sets
// nothing, only assignees (which GitLab's registration says it does not take
// by name) or a state GitLab does not have is refused, by the client New
// returns, before anything is sent.
func TestGitLab_UpdateIssue_RefusesWhatItCannotSend(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  UpdateIssueRequest
		is   error
		want []string
	}{
		{"nothing set", UpdateIssueRequest{}, ErrInvalidRequest, []string{"sets nothing"}},
		{"only assignees", UpdateIssueRequest{Assignees: new([]string{"ada"})}, ErrUnsupportedForge, []string{"gitlab", "assignees"}},
		{"only no assignees", UpdateIssueRequest{Assignees: new([]string{})}, ErrUnsupportedForge, []string{"gitlab", "assignees"}},
		{"an unknown state", UpdateIssueRequest{State: new("done")}, ErrInvalidRequest, []string{`"done"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := recordingServer(t, func(request) (int, string) { return 200, `{"iid": 12}` })
			c, err := New(Config{Forge: ForgeTypeGitLab, APIURL: srv.URL, Token: "tok"})
			if err != nil {
				t.Fatal(err)
			}
			iss, err := c.UpdateIssue(context.Background(), IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 12}, tc.req)
			if !errors.Is(err, tc.is) || !reflect.DeepEqual(iss, Issue{}) {
				t.Fatalf("UpdateIssue = %+v, %v; want the zero Issue and %v", iss, err, tc.is)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not name %s", err, w)
				}
			}
			if n := len(rec.all()); n != 0 {
				t.Errorf("%d requests sent, want none", n)
			}
		})
	}
}

// TestGitLab_ListIssues_TS_03_14: ListIssues asks GitLab for one page of the
// filter's issues in GitLab's terms, an empty filter's defaults filled in.
func TestGitLab_ListIssues_TS_03_14(t *testing.T) {
	cases := []struct {
		name   string
		filter IssueFilter
		want   url.Values
	}{
		{"an empty filter", IssueFilter{}, url.Values{"state": {"opened"}, "order_by": {"created_at"}, "sort": {"desc"}}},
		{"every field", IssueFilter{State: "all", Sort: "updated", Direction: "asc", Labels: []string{"bug", "p1"}, Assignee: "ada"},
			url.Values{"state": {"all"}, "order_by": {"updated_at"}, "sort": {"asc"}, "labels": {"bug,p1"}, "assignee_username": {"ada"}}},
		{"closed", IssueFilter{State: "closed"}, url.Values{"state": {"closed"}, "order_by": {"created_at"}, "sort": {"desc"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := listServer(t, ForgeTypeGitLab, jsonItems(1, 3, glIssueJSON), 0)
			list, err := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"}).ListIssues(context.Background(), Repo{Owner: "org", Name: "repo"}, tc.filter, Page{Size: 10})
			tc.want.Set("per_page", "10")
			tc.want.Set("page", "1")
			reqs := rec.all()
			if err != nil || len(reqs) != 1 || !reflect.DeepEqual(reqs[0].Query, tc.want) {
				t.Errorf("the forge saw %+v (err %v), want one request with the query %v", reqs, err, tc.want)
			}
			if len(list.Items) != 3 || list.Next != "" {
				t.Errorf("list %+v, want the 3 issues and no next position", list)
			}
		})
	}
}

// TestGitLab_Comments_TS_03_15: AddComment posts a note, and ListComments
// reads the notes a page at a time, oldest first, system notes left out.
func TestGitLab_Comments_TS_03_15(t *testing.T) {
	rec := &recorder{}
	notes := listHandler(ForgeTypeGitLab, datedComments(ForgeTypeGitLab, 150, 10, 20, 30), 0, rec)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/notes"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id": 42, "body": "a note", "web_url": "https://gitlab.com/note/42"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/notes"):
			notes(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Forge: ForgeTypeGitLab, APIURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	ctx := context.Background()
	ref := IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 1}
	link, err := c.AddComment(ctx, ref, "a note")
	if err != nil {
		t.Fatalf("AddComment failed: %v", err)
	}
	if link != "https://gitlab.com/note/42" {
		t.Errorf("expected url https://gitlab.com/note/42, got %s", link)
	}

	first, err := c.ListComments(ctx, ref, Page{Size: 100})
	if err != nil || len(first.Items) != 97 || first.Next == "" {
		t.Fatalf("first page: %d comments, next %q, err %v; want the 97 that are no system notes and a position", len(first.Items), first.Next, err)
	}
	rest, err := c.ListComments(ctx, ref, Page{Size: 100, Position: first.Next})
	if err != nil || len(rest.Items) != 50 || rest.Next != "" {
		t.Fatalf("second page: %d comments, next %q, err %v; want the last 50", len(rest.Items), rest.Next, err)
	}
	all := append(first.Items, rest.Items...)
	for _, cm := range all {
		if n := commentNumbers([]Comment{cm})[0]; n == 11 || n == 21 || n == 31 {
			t.Errorf("system note %d is among the comments", n)
		}
	}
	inCreationOrder(t, all)
	for _, q := range rec.all() {
		if q.Query.Get("sort") != "asc" || q.Query.Get("order_by") != "created_at" {
			t.Errorf("notes asked for with %v, want sort=asc and order_by=created_at", q.Query)
		}
	}
}

// TestGitLab_NoteURLFallback verifies 03-REQ-4.1 for the payload a real GitLab
// sends: a note carries no web_url, so the URL is built as
// {issue web URL}#note_{id} on the web host, not the /api/v4 host.
func TestGitLab_NoteURLFallback(t *testing.T) {
	cases := []struct {
		name   string
		prefix string // path the instance is served under, before /api/v4
		repo   Repo
		path   string // expected project path in the web URL
	}{
		{"root", "", Repo{Owner: "org", Name: "repo"}, "org/repo"},
		{"subgroup", "", Repo{Owner: "group/sub", Name: "proj"}, "group/sub/proj"},
		{"relative URL root", "/gitlab", Repo{Owner: "org", Name: "repo"}, "org/repo"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/notes"):
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(`{"id": 77, "body": "a note", "author": {"username": "u"}}`))
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/notes"):
					_, _ = w.Write([]byte(`[{"id": 77, "body": "a note", "system": false, "author": {"username": "u"}}]`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			c, err := New(Config{Forge: ForgeTypeGitLab, APIURL: srv.URL + tc.prefix + "/api/v4", Token: "tok"})
			if err != nil {
				t.Fatalf("New failed: %v", err)
			}
			ref := IssueRef{Repo: tc.repo, Number: 1}
			want := srv.URL + tc.prefix + "/" + tc.path + "/-/issues/1#note_77"

			got, err := c.AddComment(context.Background(), ref, "a note")
			if err != nil {
				t.Fatalf("AddComment failed: %v", err)
			}
			if got != want {
				t.Errorf("AddComment URL = %q, want %q", got, want)
			}

			list, err := c.ListComments(context.Background(), ref, Page{Size: 100})
			if err != nil {
				t.Fatalf("ListComments failed: %v", err)
			}
			if len(list.Items) != 1 {
				t.Fatalf("expected 1 comment, got %d", len(list.Items))
			}
			if list.Items[0].HTMLURL != want {
				t.Errorf("ListComments HTMLURL = %q, want %q", list.Items[0].HTMLURL, want)
			}
		})
	}
}

// TS-03-16: AddLabels and RemoveLabel manage issue labels with no-op on empty labels and idempotent removal
func TestGitLab_AddAndRemoveLabels_TS_03_16(t *testing.T) {
	var addedLabels string
	var removedLabels string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		if al, ok := req["add_labels"].(string); ok {
			addedLabels = al
		}
		if rl, ok := req["remove_labels"].(string); ok {
			removedLabels = rl
		}
		w.Write([]byte(`{"iid": 1, "labels": ["bug"]}`))
	}))
	defer srv.Close()

	c, err := New(Config{Forge: ForgeTypeGitLab, APIURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	ref := IssueRef{Repo: Repo{Owner: "org", Name: "repo"}, Number: 1}

	if err := c.AddLabels(context.Background(), ref, nil); err != nil {
		t.Fatalf("AddLabels with nil failed: %v", err)
	}
	if addedLabels != "" {
		t.Errorf("expected no network call for nil labels, got addedLabels=%s", addedLabels)
	}

	if err := c.AddLabels(context.Background(), ref, []string{"bug", "ui"}); err != nil {
		t.Fatalf("AddLabels failed: %v", err)
	}
	if addedLabels != "bug,ui" {
		t.Errorf("expected addedLabels 'bug,ui', got %s", addedLabels)
	}

	if err := c.RemoveLabel(context.Background(), ref, "bug"); err != nil {
		t.Fatalf("RemoveLabel failed: %v", err)
	}
	if removedLabels != "bug" {
		t.Errorf("expected removedLabels 'bug', got %s", removedLabels)
	}
}

// TestGitLab_CreateLabel_TS_03_17: EnsureLabel sends the colour with a
// leading hash, creates a label the project does not hold, and returns one it
// holds unchanged, whether GitLab answers its create 409 or 400.
func TestGitLab_CreateLabel_TS_03_17(t *testing.T) {
	ctx := context.Background()
	repo := Repo{Owner: "org", Name: "repo"}
	for _, tc := range []struct {
		name    string
		exists  int
		label   Label
		want    Label
		existed bool
	}{
		{"a new label is created", http.StatusConflict, Label{Name: "p0", Color: "ff0000"}, Label{Name: "p0", Color: "aa0000"}, false},
		{"a held label is returned unchanged on 409", http.StatusConflict, Label{Name: "bug", Color: "ff0000", Description: "new"}, Label{Name: "bug", Color: "00ff00", Description: "held"}, true},
		{"a held label is returned unchanged on 400", http.StatusBadRequest, Label{Name: "bug", Color: "#ff0000"}, Label{Name: "bug", Color: "00ff00", Description: "held"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Another caller creates the label bug between this caller's read
			// of it, which finds none, and its create.
			var reqs []string
			reads := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reqs = append(reqs, r.Method+" "+r.URL.EscapedPath())
				if r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v4/projects/org%2Frepo/labels/bug" {
					if reads++; reads == 1 {
						w.WriteHeader(http.StatusNotFound)
						return
					}
				}
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch {
				case r.Method == http.MethodPost && body["color"] != "#ff0000":
					t.Errorf("color %v, want #ff0000", body["color"])
				case r.Method == http.MethodPost && body["name"] == "bug":
					w.WriteHeader(tc.exists)
					w.Write([]byte(`{"message": "Label already exists"}`))
				case r.Method == http.MethodPost:
					w.WriteHeader(http.StatusCreated)
					w.Write([]byte(`{"id": 100, "name": "p0", "color": "#AA0000", "description": null}`))
				case r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v4/projects/org%2Frepo/labels/bug":
					w.Write([]byte(`{"id": 7, "name": "bug", "color": "#00ff00", "description": "held"}`))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
			l, existed, err := c.EnsureLabel(ctx, repo, tc.label)
			if err != nil || existed != tc.existed || l != tc.want {
				t.Errorf("EnsureLabel = %+v, %v, %v; want %+v, %v", l, existed, err, tc.want, tc.existed)
			}
			creates := 0
			for _, q := range reqs {
				if q == "POST /api/v4/projects/org%2Frepo/labels" {
					creates++
				}
				if strings.HasPrefix(q, "PUT ") || strings.HasPrefix(q, "PATCH ") {
					t.Errorf("a label was changed: %s", q)
				}
			}
			if creates != 1 {
				t.Errorf("%d create requests in %v, want one", creates, reqs)
			}
		})
	}

	t.Run("two callers create it once", func(t *testing.T) {
		var mu sync.Mutex
		created := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case r.Method == http.MethodPost && !created:
				created = true
				w.WriteHeader(http.StatusCreated)
			case r.Method == http.MethodPost:
				w.WriteHeader(http.StatusConflict)
				w.Write([]byte(`{"message": "Label already exists"}`))
				return
			case r.Method != http.MethodGet || !created:
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Write([]byte(`{"name": "p1", "color": "#ff0000", "description": null}`))
		}))
		defer srv.Close()
		c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
		checkConcurrentEnsure(t, c, repo, Label{Name: "p1", Color: "ff0000"})
	})

	// Only a conflict, or a 400 that says so, means the project holds the
	// label: the same words in another refusal are that refusal.
	t.Run("a create refused for another reason is a failure", func(t *testing.T) {
		srv, rec := recordingServer(t, func(r request) (int, string) {
			if r.Method == http.MethodPost {
				return http.StatusForbidden, `{"message": "Label already exists"}`
			}
			return http.StatusNotFound, `{"message": "404 Label Not Found"}`
		})
		c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
		l, existed, err := c.EnsureLabel(ctx, repo, Label{Name: "bug", Color: "ff0000"})
		var e *Error
		if !errors.As(err, &e) || e.Kind != KindStatus || e.Status != http.StatusForbidden || existed || l != (Label{}) {
			t.Errorf("EnsureLabel = %+v, %v, %v; want the 403", l, existed, err)
		}
		if n := len(rec.all()); n != 2 {
			t.Errorf("%d requests sent, want the label read and the create, and no second read", n)
		}
	})
}

// A GitLab project path is one segment, its group separators %2F, and a
// group, project or label that is a dot segment cannot step out of its place.
func TestGitLab_PathValuesStayOneSegment(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		call  func(Client) error
		want  string
		value string
	}{
		{"group %2E%2E", func(c Client) error { _, err := c.GetRepository(ctx, Repo{Owner: "g/..", Name: "p"}); return err },
			"/api/v4/projects/g%2F%2E%2E%2Fp", "g/../p"},
		{"project %2E", func(c Client) error { _, err := c.GetRepository(ctx, Repo{Owner: "g/s", Name: "."}); return err },
			"/api/v4/projects/g%2Fs%2F%2E", "g/s/."},
		{"label %2E%2E", func(c Client) error {
			_, _, err := c.EnsureLabel(ctx, Repo{Owner: "g", Name: "p"}, Label{Name: ".."})
			return err
		},
			"/api/v4/projects/g%2Fp/labels/%2E%2E", ".."},
		{"label type%2Fbug", func(c Client) error {
			_, _, err := c.EnsureLabel(ctx, Repo{Owner: "g", Name: "p"}, Label{Name: "type/bug"})
			return err
		}, "/api/v4/projects/g%2Fp/labels/type%2Fbug", "type/bug"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &RecordingTransport{Respond: func(r *http.Request) *http.Response {
				if r.Method == http.MethodPost {
					return Answer(r, http.StatusConflict, `{"message": "Label already exists"}`)
				}
				return Answer(r, http.StatusOK, `{"name": "x"}`)
			}}
			c := newTestGitLabClient(Config{Token: "tok", Transport: rt})
			if err := tc.call(c); err != nil {
				t.Fatal(err)
			}
			checkPathValue(t, rt.Last(), tc.want, strings.Count(tc.want, "/"), tc.value)
		})
	}
}

// An issue is open or closed whatever word GitLab uses: closed and a merge
// request's merged are closed, every other state open.
func TestGitLabReadIssue_ReportsOpenOrClosed(t *testing.T) {
	for _, tc := range []struct {
		state string
		pr    bool
		want  string
	}{
		{"opened", false, "open"},
		{"closed", false, "closed"},
		{"locked", false, "open"},
		{"merged", true, "closed"},
		{"reopened", false, "open"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			srv, _ := recordingServer(t, func(r request) (int, string) {
				if strings.HasSuffix(r.Path, "/notes") {
					return http.StatusOK, `[]`
				}
				return http.StatusOK, `{"iid": 5, "title": "t", "state": "` + tc.state + `"}`
			})
			c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
			th, err := c.ReadIssue(context.Background(), IssueRef{Repo: Repo{Owner: "g", Name: "p"}, Number: 5, IsPullRequest: tc.pr})
			if err != nil {
				t.Fatal(err)
			}
			if th.Issue.State != tc.want {
				t.Errorf("state %q is reported %q, want %q", tc.state, th.Issue.State, tc.want)
			}
		})
	}
}

// A GitLab comment carries its note's id and last update time, the zero time
// for a note without one, read alone or with its issue; system notes stay
// out.
func TestGitLabListComments_CarriesTheNoteIDAndUpdateTime(t *testing.T) {
	updated := time.Date(2026, 10, 3, 10, 0, 0, 0, time.UTC)
	srv, _ := recordingServer(t, func(r request) (int, string) {
		if strings.HasSuffix(r.Path, "/notes") {
			return http.StatusOK, `[
				{"id": 11, "body": "a", "created_at": "2026-10-01T10:00:00Z", "updated_at": "2026-10-03T10:00:00Z", "author": {"username": "carol"}},
				{"id": 10, "body": "moved", "system": true, "created_at": "2026-10-01T11:00:00Z"},
				{"id": 12, "body": "b", "created_at": "2026-10-02T10:00:00Z", "author": {"username": "dave"}}
			]`
		}
		return http.StatusOK, `{"iid": 5, "state": "opened"}`
	})
	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
	ref := IssueRef{Repo: Repo{Owner: "g", Name: "p"}, Number: 5}
	l, err := c.ListComments(context.Background(), ref, Page{Size: 100})
	if err != nil {
		t.Fatal(err)
	}
	th, err := c.ReadIssue(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string][]Comment{"ListComments": l.Items, "ReadIssue": th.Comments} {
		if len(got) != 2 || got[0].ID != 11 || !got[0].UpdatedAt.Equal(updated) || got[1].ID != 12 || !got[1].UpdatedAt.IsZero() {
			t.Errorf("%s: comments %+v, want ids 11 and 12, updated %v and the zero time", name, got, updated)
		}
	}
}

// Ensuring a label reads it first: one the project holds is returned, with
// no create; one it does not is created; a create GitLab answers 409, or 400
// saying it already exists, reads the label again, and the create's failure
// stands when that read finds none; every other failure is returned as it
// is.
func TestGitLabEnsureLabel_ReadsTheLabelBeforeItCreatesIt(t *testing.T) {
	held := answer{http.StatusOK, `{"id": 7, "name": "bug", "color": "#00ff00", "description": "held"}`}
	notFound := answer{http.StatusNotFound, `{"message": "404 Label Not Found"}`}
	created := answer{http.StatusCreated, `{"id": 8, "name": "bug", "color": "#ff0000", "description": null}`}
	for _, tc := range []struct {
		name     string
		reads    []answer
		create   answer
		want     Label
		existed  bool
		status   int
		requests []string
	}{
		{"held", []answer{held}, created, Label{Name: "bug", Color: "00ff00", Description: "held"}, true, 0, []string{"GET"}},
		{"created", []answer{notFound}, created, Label{Name: "bug", Color: "ff0000"}, false, 0, []string{"GET", "POST"}},
		{"created meanwhile, 409", []answer{notFound, held}, answer{http.StatusConflict, `{"message": "Label already exists"}`},
			Label{Name: "bug", Color: "00ff00", Description: "held"}, true, 0, []string{"GET", "POST", "GET"}},
		{"created meanwhile, 400", []answer{notFound, held}, answer{http.StatusBadRequest, `{"message": "Label already exists"}`},
			Label{Name: "bug", Color: "00ff00", Description: "held"}, true, 0, []string{"GET", "POST", "GET"}},
		{"said to exist, not found", []answer{notFound, notFound}, answer{http.StatusConflict, `{"message": "Label already exists"}`},
			Label{}, false, http.StatusConflict, []string{"GET", "POST", "GET"}},
		{"the read fails", []answer{{http.StatusInternalServerError, `{"message": "boom"}`}}, created, Label{}, false, http.StatusInternalServerError, []string{"GET"}},
		{"the create is refused", []answer{notFound}, answer{http.StatusForbidden, `{"message": "403 Forbidden"}`}, Label{}, false, http.StatusForbidden, []string{"GET", "POST"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := labelForge(t, tc.reads, tc.create)
			c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
			l, existed, err := c.EnsureLabel(context.Background(), Repo{Owner: "g", Name: "p"}, Label{Name: "bug", Color: "ff0000"})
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

// A label GitLab holds is returned with its colour as six lower-case hex
// digits, without GitLab's #, and an empty description when it has none.
func TestGitLabEnsureLabel_ReportsTheColourWithoutHash(t *testing.T) {
	for _, tc := range []struct{ color, want string }{
		{"#FF0000", "ff0000"},
		{"#00ff00", "00ff00"},
		{"ab12CD", "ab12cd"},
	} {
		t.Run(tc.color, func(t *testing.T) {
			srv, _ := labelForge(t, []answer{{http.StatusOK, `{"name": "bug", "color": "` + tc.color + `", "description": null}`}}, answer{})
			c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
			l, _, err := c.EnsureLabel(context.Background(), Repo{Owner: "g", Name: "p"}, Label{Name: "bug"})
			if err != nil || l != (Label{Name: "bug", Color: tc.want}) {
				t.Errorf("EnsureLabel = %+v, %v; want bug %s", l, err, tc.want)
			}
		})
	}
}
