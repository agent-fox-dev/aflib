package issuex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agent-fox-dev/aflib/issuex"
)

// TestSmoke_NoOpClientSilentIssueCreation_TS_01_30 verifies TS-01-30:
// No-Op client initialization and silent issue creation execution path.
// Verifies: 01-PATH-1
// Given: a caller instantiating a client with NoOp enabled
// When: the caller initializes NoOpClient and executes an issue creation workflow
// Then:
// - NewNoOp returns an active NoOpClient
// - Authenticated() returns false
// - CreateIssue executes silently returning a zero Issue and nil error
func TestSmoke_NoOpClientSilentIssueCreation_TS_01_30(t *testing.T) {
	// Step 1: caller invokes NewNoOp, the one way to a no-op client
	// Step 2: NewNoOp returns a NoOpClient instance
	var client issuex.Client = issuex.NewNoOp()
	if client == nil {
		t.Fatal("expected non-nil Client from NewNoOp")
	}

	// Verify the concrete type is *NoOpClient
	if _, ok := client.(*issuex.NoOpClient); !ok {
		t.Errorf("expected client to be of type *NoOpClient, got %T", client)
	}

	// Step 3: caller invokes Authenticated() on the returned client
	// Step 4: no-op client returns false indicating unauthenticated mode
	if client.Authenticated() {
		t.Errorf("expected Authenticated() to return false, got true")
	}

	// Step 5: caller invokes CreateIssue with target repo and CreateIssueRequest data
	ctx := context.Background()
	targetRepo := issuex.Repo{Owner: "agent-fox-dev", Name: "agentfox"}
	req := issuex.CreateIssueRequest{
		Title:  "Integration test issue",
		Body:   "Verifying silent creation in NoOpClient",
		Labels: []string{"smoke", "test"},
	}
	issue, err := client.CreateIssue(ctx, targetRepo, req)

	// Step 6: no-op client completes silently and returns a zero-value Issue struct with nil error
	if err != nil {
		t.Fatalf("expected CreateIssue to return nil error, got: %v", err)
	}
	if !reflect.DeepEqual(issue, issuex.Issue{}) {
		t.Errorf("expected zero-value Issue, got: %+v", issue)
	}
}

// TestSmoke_GitRemoteAndIssueURLParsing_TS_01_31 verifies TS-01-31:
// Git remote and web issue URL parsing to domain models execution path.
// Verifies: 01-PATH-2
// Given: valid git remote URLs and web issue URLs
// When: the caller parses git remotes and issue URLs and formats their identifiers
// Then:
// - ParseRemote returns a valid Repo model with host, owner, and project name
// - ParseIssueURL returns a valid IssueRef model indicating issue or PR status
// - IssueRef.String() and IssueRef.URL() produce canonical formatted references
func TestSmoke_GitRemoteAndIssueURLParsing_TS_01_31(t *testing.T) {
	// Subcase A: GitHub repository, issue, and pull request
	t.Run("GitHub", func(t *testing.T) {
		// Step 1: caller provides a git remote URL string and a web issue URL string
		remoteURL := "git@github.com:agent-fox-dev/agentfox.git"
		issueWebURL := "https://github.com/agent-fox-dev/agentfox/issues/42"
		prWebURL := "https://github.com/agent-fox-dev/agentfox/pull/101"

		// Step 2: remote parser parses the remote URL into a Repo struct containing host, owner, and name
		repo, ok := issuex.ParseRemote(remoteURL)
		if !ok {
			t.Fatalf("ParseRemote(%q) failed unexpectedly", remoteURL)
		}
		expectedRepo := issuex.Repo{
			Host:  "github.com",
			Owner: "agent-fox-dev",
			Name:  "agentfox",
		}
		if repo != expectedRepo {
			t.Errorf("ParseRemote returned %+v, want %+v", repo, expectedRepo)
		}
		if !repo.Valid() {
			t.Errorf("expected repo.Valid() to be true for %+v", repo)
		}

		// Step 3: issue URL parser parses the web issue URL into an IssueRef struct containing Repo, issue number, and pull request flag
		issueRef, ok := issuex.ParseIssueURL(issueWebURL)
		if !ok {
			t.Fatalf("ParseIssueURL(%q) failed unexpectedly", issueWebURL)
		}
		if issueRef.Repo != expectedRepo {
			t.Errorf("issueRef.Repo = %+v, want %+v", issueRef.Repo, expectedRepo)
		}
		if issueRef.Number != 42 {
			t.Errorf("issueRef.Number = %d, want 42", issueRef.Number)
		}
		if issueRef.IsPullRequest {
			t.Errorf("issueRef.IsPullRequest = true, want false")
		}

		// Step 4 & 5: caller invokes String() and URL() on the parsed IssueRef to format identifiers
		if got := issueRef.String(); got != "agent-fox-dev/agentfox#42" {
			t.Errorf("issueRef.String() = %q, want %q", got, "agent-fox-dev/agentfox#42")
		}
		if got := issueRef.URL(); got != "https://github.com/agent-fox-dev/agentfox/issues/42" {
			t.Errorf("issueRef.URL() = %q, want %q", got, "https://github.com/agent-fox-dev/agentfox/issues/42")
		}

		// Also verify pull request parsing and formatting
		prRef, ok := issuex.ParseIssueURL(prWebURL)
		if !ok {
			t.Fatalf("ParseIssueURL(%q) failed unexpectedly", prWebURL)
		}
		if !prRef.IsPullRequest {
			t.Errorf("prRef.IsPullRequest = false, want true")
		}
		if prRef.Number != 101 {
			t.Errorf("prRef.Number = %d, want 101", prRef.Number)
		}
		if got := prRef.String(); got != "agent-fox-dev/agentfox#101" {
			t.Errorf("prRef.String() = %q, want %q", got, "agent-fox-dev/agentfox#101")
		}
		if got := prRef.URL(); got != "https://github.com/agent-fox-dev/agentfox/pull/101" {
			t.Errorf("prRef.URL() = %q, want %q", got, "https://github.com/agent-fox-dev/agentfox/pull/101")
		}
	})

	// Subcase B: GitLab repository (with nested group path), issue, and merge request
	t.Run("GitLab", func(t *testing.T) {
		// Step 1: caller provides a git remote URL string and a web issue URL string
		remoteURL := "https://gitlab.com/group/subgroup/project.git"
		issueWebURL := "https://gitlab.com/group/subgroup/project/-/issues/7"
		mrWebURL := "https://gitlab.com/group/subgroup/project/-/merge_requests/88"

		// Step 2: remote parser parses the remote URL into a Repo struct containing host, owner, and name
		repo, ok := issuex.ParseRemote(remoteURL)
		if !ok {
			t.Fatalf("ParseRemote(%q) failed unexpectedly", remoteURL)
		}
		expectedRepo := issuex.Repo{
			Host:  "gitlab.com",
			Owner: "group/subgroup",
			Name:  "project",
		}
		if repo != expectedRepo {
			t.Errorf("ParseRemote returned %+v, want %+v", repo, expectedRepo)
		}
		if !repo.Valid() {
			t.Errorf("expected repo.Valid() to be true for %+v", repo)
		}

		// Step 3: issue URL parser parses the web issue URL into an IssueRef struct containing Repo, issue number, and pull request flag
		issueRef, ok := issuex.ParseIssueURL(issueWebURL)
		if !ok {
			t.Fatalf("ParseIssueURL(%q) failed unexpectedly", issueWebURL)
		}
		if issueRef.Repo != expectedRepo {
			t.Errorf("issueRef.Repo = %+v, want %+v", issueRef.Repo, expectedRepo)
		}
		if issueRef.Number != 7 {
			t.Errorf("issueRef.Number = %d, want 7", issueRef.Number)
		}
		if issueRef.IsPullRequest {
			t.Errorf("issueRef.IsPullRequest = true, want false")
		}

		// Step 4 & 5: caller invokes String() and URL() on the parsed IssueRef to format identifiers
		if got := issueRef.String(); got != "group/subgroup/project#7" {
			t.Errorf("issueRef.String() = %q, want %q", got, "group/subgroup/project#7")
		}
		if got := issueRef.URL(); got != "https://gitlab.com/group/subgroup/project/-/issues/7" {
			t.Errorf("issueRef.URL() = %q, want %q", got, "https://gitlab.com/group/subgroup/project/-/issues/7")
		}

		// Also verify merge request parsing and formatting
		mrRef, ok := issuex.ParseIssueURL(mrWebURL)
		if !ok {
			t.Fatalf("ParseIssueURL(%q) failed unexpectedly", mrWebURL)
		}
		if !mrRef.IsPullRequest {
			t.Errorf("mrRef.IsPullRequest = false, want true")
		}
		if mrRef.Number != 88 {
			t.Errorf("mrRef.Number = %d, want 88", mrRef.Number)
		}
		if got := mrRef.String(); got != "group/subgroup/project#88" {
			t.Errorf("mrRef.String() = %q, want %q", got, "group/subgroup/project#88")
		}
		if got := mrRef.URL(); got != "https://gitlab.com/group/subgroup/project/-/merge_requests/88" {
			t.Errorf("mrRef.URL() = %q, want %q", got, "https://gitlab.com/group/subgroup/project/-/merge_requests/88")
		}
	})
}

// A server holding its own credentials builds a client with none and reads
// a repository: the five forge variables of its process, set and pointing
// at another server, play no part.
func TestSmoke_AServerReadsARepositoryWithNoCredential(t *testing.T) {
	var envRequests atomic.Int32
	envSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		envRequests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer envSrv.Close()
	t.Setenv("GITHUB_TOKEN", "env-tok")
	t.Setenv("GH_TOKEN", "env-tok")
	t.Setenv("GITLAB_TOKEN", "env-tok")
	t.Setenv("GITHUB_API_URL", envSrv.URL)
	t.Setenv("GITLAB_API_URL", envSrv.URL+"/api/v4")

	var mu sync.Mutex
	var seen []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Clone(context.Background()))
		mu.Unlock()
		if r.Method != http.MethodGet || r.URL.Path != "/repos/o/r" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"full_name":"o/r","default_branch":"main"}`))
	}))
	defer srv.Close()

	c, err := issuex.New(issuex.Config{Forge: issuex.ForgeTypeGitHub, APIURL: srv.URL, UserAgent: "parleyd/test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = c.Close() }()

	repo, err := c.GetRepository(context.Background(), issuex.Repo{Owner: "o", Name: "r"})
	if err != nil {
		t.Fatalf("GetRepository: %v", err)
	}
	if repo.FullName != "o/r" || repo.DefaultBranch != "main" {
		t.Errorf("repository = %+v, want the one the forge answered", repo)
	}
	// The forge's answer to an anonymous read has no permissions: the
	// repository is readable, and nothing more is known.
	if want := (issuex.RepoPermissions{Pull: true}); repo.Permissions != want {
		t.Errorf("permissions = %+v, want %+v", repo.Permissions, want)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 {
		t.Fatalf("the configured forge received %d requests, want 1", len(seen))
	}
	if ua := seen[0].Header.Get("User-Agent"); ua != "parleyd/test" {
		t.Errorf("User-Agent = %q, want parleyd/test", ua)
	}
	if auth, ok := seen[0].Header["Authorization"]; ok {
		t.Errorf("a client with no credential sent Authorization %q", auth)
	}
	if n := envRequests.Load(); n != 0 {
		t.Errorf("the server the environment names received %d requests, want none", n)
	}
}

// A server reads a repository with a credential that may not administer it:
// GitHub leaves the merge settings out of its answer and GitLab gives no
// merge method and no squash option, so neither forge reports them, and the
// permissions are the ones the forge gave.
func TestSmoke_AServerReadsMergeSettingsTheForgeDoesNotReport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r":
			_, _ = w.Write([]byte(`{"full_name": "o/r", "default_branch": "main", "permissions": {"pull": true, "push": true, "admin": false}}`))
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/v4/projects/g%2Fp":
			_, _ = w.Write([]byte(`{"path_with_namespace": "g/p", "default_branch": "main", "visibility": "private", "permissions": {"project_access": {"access_level": 30}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	gh, err := issuex.New(issuex.Config{Forge: issuex.ForgeTypeGitHub, APIURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = gh.Close() }()
	r, err := gh.GetRepository(ctx, issuex.Repo{Owner: "o", Name: "r"})
	if err != nil {
		t.Fatalf("GitHub GetRepository: %v", err)
	}
	if r.AllowMergeCommit != nil || r.AllowSquashMerge != nil || r.AllowRebaseMerge != nil {
		t.Errorf("GitHub merge settings %v/%v/%v, want none reported", r.AllowMergeCommit, r.AllowSquashMerge, r.AllowRebaseMerge)
	}
	if want := (issuex.RepoPermissions{Pull: true, Push: true}); r.Permissions != want {
		t.Errorf("GitHub permissions %+v, want %+v", r.Permissions, want)
	}

	gl, err := issuex.New(issuex.Config{Forge: issuex.ForgeTypeGitLab, APIURL: srv.URL + "/api/v4", Token: "tok"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = gl.Close() }()
	r, err = gl.GetRepository(ctx, issuex.Repo{Owner: "g", Name: "p"})
	if err != nil {
		t.Fatalf("GitLab GetRepository: %v", err)
	}
	if r.AllowMergeCommit != nil || r.AllowSquashMerge != nil || r.AllowRebaseMerge != nil {
		t.Errorf("GitLab merge settings %v/%v/%v, want none reported", r.AllowMergeCommit, r.AllowSquashMerge, r.AllowRebaseMerge)
	}
}

// A server ensures a label the repository holds, with a credential that may
// read labels but not create them: on both forges the label is returned as
// held, its colour six lower-case hex digits, and no create is sent.
func TestSmoke_AServerEnsuresALabelItMayNotCreate(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost:
			posts.Add(1)
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message": "403 Forbidden"}`))
		case r.URL.Path == "/repos/o/r/labels/bug":
			_, _ = w.Write([]byte(`{"name": "bug", "color": "FF0000", "description": "held"}`))
		case r.URL.EscapedPath() == "/api/v4/projects/g%2Fp/labels/bug":
			_, _ = w.Write([]byte(`{"id": 7, "name": "bug", "color": "#FF0000", "description": "held"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	for _, tc := range []struct {
		cfg  issuex.Config
		repo issuex.Repo
	}{
		{issuex.Config{Forge: issuex.ForgeTypeGitHub, APIURL: srv.URL, Token: "tok"}, issuex.Repo{Owner: "o", Name: "r"}},
		{issuex.Config{Forge: issuex.ForgeTypeGitLab, APIURL: srv.URL + "/api/v4", Token: "tok"}, issuex.Repo{Owner: "g", Name: "p"}},
	} {
		c, err := issuex.New(tc.cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		l, existed, err := c.EnsureLabel(context.Background(), tc.repo, issuex.Label{Name: "bug", Color: "ff0000"})
		if err != nil || !existed || l != (issuex.Label{Name: "bug", Color: "ff0000", Description: "held"}) {
			t.Errorf("%s: EnsureLabel = %+v, %v, %v; want the held label, ff0000, true", tc.cfg.Forge, l, existed, err)
		}
		_ = c.Close()
	}
	if n := posts.Load(); n != 0 {
		t.Errorf("the forge received %d creates, want none", n)
	}
}

// TestSmoke_GitHubIssueLifecycle_TS_02_25 verifies TS-02-25:
// GitHub issue creation, reading with comments, and closing with comment end-to-end flow.
// Verifies: 02-PATH-1
// Given: an authenticated GitHub client connected to a mock GitHub REST server
// When: creating an issue, reading the issue thread with comments, and closing the issue with a comment
// Then: the issue is created with expected number, read back with comment thread, and closed with the closing comment persisted
func TestSmoke_GitHubIssueLifecycle_TS_02_25(t *testing.T) {
	type issueRecord struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		Body    string `json:"body"`
		State   string `json:"state"`
		HTMLURL string `json:"html_url"`
		User    struct {
			Login string `json:"login"`
		} `json:"user"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
		CreatedAt time.Time `json:"created_at"`
		UpdatedAt time.Time `json:"updated_at"`
	}

	type commentRecord struct {
		ID   int    `json:"id"`
		Body string `json:"body"`
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		CreatedAt time.Time `json:"created_at"`
		HTMLURL   string    `json:"html_url"`
	}

	var mu sync.Mutex
	issues := make(map[int]*issueRecord)
	comments := make(map[int][]*commentRecord)
	nextCommentID := 1

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		w.Header().Set("Content-Type", "application/json")

		// Create issue: POST /repos/agentfox/agent-fox/issues
		if r.Method == http.MethodPost && r.URL.Path == "/repos/agentfox/agent-fox/issues" {
			var req struct {
				Title  string   `json:"title"`
				Body   string   `json:"body"`
				Labels []string `json:"labels"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			var lbls []struct {
				Name string `json:"name"`
			}
			for _, l := range req.Labels {
				lbls = append(lbls, struct {
					Name string `json:"name"`
				}{Name: l})
			}
			rec := &issueRecord{
				Number:  42,
				Title:   req.Title,
				Body:    req.Body,
				State:   "open",
				HTMLURL: "https://github.com/agentfox/agent-fox/issues/42",
				User: struct {
					Login string `json:"login"`
				}{Login: "smoke-author"},
				Labels:    lbls,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			}
			issues[42] = rec
			comments[42] = []*commentRecord{
				{
					ID:   1,
					Body: "Initial diagnostic comment",
					User: struct {
						Login string `json:"login"`
					}{Login: "smoke-author"},
					CreatedAt: time.Now(),
					HTMLURL:   "https://github.com/agentfox/agent-fox/issues/42#issuecomment-1",
				},
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(rec)
			return
		}

		// Read issue: GET /repos/agentfox/agent-fox/issues/42
		if r.Method == http.MethodGet && r.URL.Path == "/repos/agentfox/agent-fox/issues/42" {
			rec, ok := issues[42]
			if !ok {
				http.Error(w, `{"message": "Not Found"}`, http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(rec)
			return
		}

		// Patch issue (Close): PATCH /repos/agentfox/agent-fox/issues/42
		if r.Method == http.MethodPatch && r.URL.Path == "/repos/agentfox/agent-fox/issues/42" {
			rec, ok := issues[42]
			if !ok {
				http.Error(w, `{"message": "Not Found"}`, http.StatusNotFound)
				return
			}
			var req struct {
				State string `json:"state"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req.State != "" {
				rec.State = req.State
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(rec)
			return
		}

		// List comments: GET /repos/agentfox/agent-fox/issues/42/comments
		if r.Method == http.MethodGet && r.URL.Path == "/repos/agentfox/agent-fox/issues/42/comments" {
			cmts := comments[42]
			if cmts == nil {
				cmts = []*commentRecord{}
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(cmts)
			return
		}

		// Add comment: POST /repos/agentfox/agent-fox/issues/42/comments
		if r.Method == http.MethodPost && r.URL.Path == "/repos/agentfox/agent-fox/issues/42/comments" {
			var req struct {
				Body string `json:"body"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			nextCommentID++
			c := &commentRecord{
				ID:   nextCommentID,
				Body: req.Body,
				User: struct {
					Login string `json:"login"`
				}{Login: "smoke-author"},
				CreatedAt: time.Now(),
				HTMLURL:   fmt.Sprintf("https://github.com/agentfox/agent-fox/issues/42#issuecomment-%d", nextCommentID),
			}
			comments[42] = append(comments[42], c)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(c)
			return
		}

		http.NotFound(w, r)
	}))
	defer srv.Close()

	ctx := context.Background()

	// 1. Construct authenticated client targeting mock server
	c, err := issuex.New(issuex.Config{
		Forge:  issuex.ForgeTypeGitHub,
		APIURL: srv.URL,
		Token:  "ghp_mocktoken",
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	if !c.Authenticated() {
		t.Fatal("expected authenticated client")
	}

	repo := issuex.Repo{Owner: "agentfox", Name: "agent-fox"}

	// 2. Create issue
	issue, err := c.CreateIssue(ctx, repo, issuex.CreateIssueRequest{
		Title:  "Smoke issue",
		Body:   "Issue body",
		Labels: []string{"smoke"},
	})
	if err != nil {
		t.Fatalf("CreateIssue failed: %v", err)
	}
	if issue.Number != 42 {
		t.Errorf("issue.Number = %d, want 42", issue.Number)
	}
	if issue.Title != "Smoke issue" {
		t.Errorf("issue.Title = %q, want 'Smoke issue'", issue.Title)
	}
	if issue.Body != "Issue body" {
		t.Errorf("issue.Body = %q, want 'Issue body'", issue.Body)
	}
	if issue.State != "open" {
		t.Errorf("issue.State = %q, want 'open'", issue.State)
	}
	if issue.IsPR {
		t.Errorf("expected issue.IsPR to be false")
	}

	ref := issuex.IssueRef{Repo: repo, Number: issue.Number}

	// 3. Read issue with comments
	thread, err := c.ReadIssue(ctx, ref)
	if err != nil {
		t.Fatalf("ReadIssue failed: %v", err)
	}
	if thread.Issue.Number != issue.Number {
		t.Errorf("thread.Issue.Number = %d, want %d", thread.Issue.Number, issue.Number)
	}
	if thread.CommentsErr != nil {
		t.Errorf("unexpected CommentsErr: %v", thread.CommentsErr)
	}
	if len(thread.Comments) != 1 {
		t.Errorf("len(thread.Comments) = %d, want 1", len(thread.Comments))
	}

	// 4. Close issue with comment
	err = c.CloseIssue(ctx, ref, "Completed smoke test")
	if err != nil {
		t.Fatalf("CloseIssue failed: %v", err)
	}

	// Verify the closing comment was added and the state updated to closed
	threadClosed, err := c.ReadIssue(ctx, ref)
	if err != nil {
		t.Fatalf("ReadIssue after close failed: %v", err)
	}
	if threadClosed.Issue.State != "closed" {
		t.Errorf("threadClosed.Issue.State = %q, want 'closed'", threadClosed.Issue.State)
	}
	if len(threadClosed.Comments) != 2 {
		t.Fatalf("len(threadClosed.Comments) = %d, want 2", len(threadClosed.Comments))
	}
	if threadClosed.Comments[1].Body != "Completed smoke test" {
		t.Errorf("unexpected closing comment: %q", threadClosed.Comments[1].Body)
	}
}

// A server reads a repository's issues page by page: a client built from a
// Config with no token lists a page of two, then continues with the position
// it was given and gets the rest and no position. The token in the process's
// environment is never sent.
func TestSmoke_AServerReadsIssuesPageByPage(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "env-tok")
	issues := []map[string]any{
		{"number": 3, "title": "three", "state": "open"},
		{"number": 2, "title": "two", "state": "open"},
		{"number": 1, "title": "one", "state": "open"},
	}
	var mu sync.Mutex
	var lists []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/repos/o/r/issues" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		mu.Lock()
		lists = append(lists, r.Clone(context.Background()))
		mu.Unlock()
		var page, size int
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		_, _ = fmt.Sscan(r.URL.Query().Get("per_page"), &size)
		start := min(max(page-1, 0)*size, len(issues))
		end := min(start+size, len(issues))
		if end < len(issues) {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?page=%d>; rel="next"`, r.Host, r.URL.Path, page+1))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(issues[start:end])
	}))
	defer srv.Close()

	c, err := issuex.New(issuex.Config{Forge: issuex.ForgeTypeGitHub, APIURL: srv.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = c.Close() }()
	ctx := context.Background()
	repo := issuex.Repo{Owner: "o", Name: "r"}

	a, err := c.ListIssues(ctx, repo, issuex.IssueFilter{}, issuex.Page{Size: 2})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	b, err := c.ListIssues(ctx, repo, issuex.IssueFilter{}, issuex.Page{Size: 2, Position: a.Next})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}

	var numbers []int
	for _, iss := range append(a.Items, b.Items...) {
		numbers = append(numbers, iss.Number)
	}
	if len(a.Items) != 2 || len(b.Items) != 1 || !reflect.DeepEqual(numbers, []int{3, 2, 1}) {
		t.Errorf("pages of %d and %d issues, %v; want 2 and 1, [3 2 1]", len(a.Items), len(b.Items), numbers)
	}
	if a.Next == "" || b.Next != "" {
		t.Errorf("positions %q and %q; want a position, then none", a.Next, b.Next)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(lists) != 2 {
		t.Fatalf("the forge received %d list requests, want 2", len(lists))
	}
	for _, r := range lists {
		if auth, ok := r.Header["Authorization"]; ok {
			t.Errorf("a client built with no token sent Authorization %q", auth)
		}
	}
}

// TestSmoke_PullRequestWorkflowAndDefaultMerge_TS_02_26 verifies TS-02-26:
// Pull request check runs inspection, review commenting, and repository-policy merge end-to-end flow.
// Verifies: 02-PATH-2
// Given: an authenticated GitHub client configured via New targeting a repository with merge commit policy
// When: reading a pull request, inspecting CI check runs, submitting a review comment, and executing repository default merge
// Then:
// - PR metadata and head SHA are resolved
// - CI check runs are returned
// - review comment is submitted
// - PR is merged successfully using repository allowed strategy
func TestSmoke_PullRequestWorkflowAndDefaultMerge_TS_02_26(t *testing.T) {
	var mu sync.Mutex
	var reviewCommentReceived string
	var mergeMethodReceived string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		w.Header().Set("Content-Type", "application/json")

		// 1. Read PR: GET /repos/agentfox/agent-fox/pulls/10
		if r.Method == http.MethodGet && r.URL.Path == "/repos/agentfox/agent-fox/pulls/10" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"number": 10,
				"title": "Smoke pull request",
				"body": "PR description",
				"state": "open",
				"html_url": "https://github.com/agentfox/agent-fox/pull/10",
				"draft": false,
				"merged": false,
				"user": {"login": "smoke-developer"},
				"head": {"ref": "feat/smoke-test", "sha": "c0ffee1234567890abcdef1234567890abcdef12"},
				"base": {"ref": "main", "sha": "1234567890abcdef1234567890abcdef12345678"},
				"created_at": "2026-09-10T20:00:00Z",
				"updated_at": "2026-09-10T20:00:00Z"
			}`))
			return
		}

		// 2. Get CI checks: GET /repos/agentfox/agent-fox/commits/{head_sha}/check-runs
		if r.Method == http.MethodGet && r.URL.Path == "/repos/agentfox/agent-fox/commits/c0ffee1234567890abcdef1234567890abcdef12/check-runs" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"total_count": 1,
				"check_runs": [
					{
						"name": "continuous-integration",
						"status": "completed",
						"conclusion": "success",
						"html_url": "https://github.com/agentfox/agent-fox/runs/99",
						"output": {
							"title": "Build & Lint Passed",
							"summary": "All tests passed cleanly"
						}
					}
				]
			}`))
			return
		}

		// 3. Post review comment: POST /repos/agentfox/agent-fox/pulls/10/reviews
		if r.Method == http.MethodPost && r.URL.Path == "/repos/agentfox/agent-fox/pulls/10/reviews" {
			var req struct {
				Body  string `json:"body"`
				Event string `json:"event"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			reviewCommentReceived = req.Body
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"id": 888,
				"user": {"login": "smoke-reviewer"},
				"state": "COMMENTED",
				"body": "` + req.Body + `",
				"submitted_at": "2026-09-10T20:10:00Z"
			}`))
			return
		}

		// 4. Repository metadata (for MergeMethodDefault): GET /repos/agentfox/agent-fox
		if r.Method == http.MethodGet && r.URL.Path == "/repos/agentfox/agent-fox" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"full_name": "agentfox/agent-fox",
				"default_branch": "main",
				"private": false,
				"archived": false,
				"permissions": {"push": true, "pull": true, "admin": true},
				"allow_merge_commit": true,
				"allow_squash_merge": true,
				"allow_rebase_merge": true
			}`))
			return
		}

		// 5. Merge PR: PUT /repos/agentfox/agent-fox/pulls/10/merge
		if r.Method == http.MethodPut && r.URL.Path == "/repos/agentfox/agent-fox/pulls/10/merge" {
			var req struct {
				MergeMethod string `json:"merge_method"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mergeMethodReceived = req.MergeMethod
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"sha": "merge_commit_sha_c0ffee",
				"merged": true,
				"message": "Pull Request successfully merged"
			}`))
			return
		}

		http.NotFound(w, r)
	}))
	defer srv.Close()

	ctx := context.Background()

	// 1. Invoke New targeting GitHub repository
	c, err := issuex.New(issuex.Config{
		Repo:      issuex.Repo{Owner: "agentfox", Name: "agent-fox"},
		RemoteURL: "https://github.com/agentfox/agent-fox.git",
		Token:     "ghp_mocktoken",
		APIURL:    srv.URL,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	if c == nil {
		t.Fatal("expected non-nil Client from New")
	}

	ref := issuex.IssueRef{Repo: issuex.Repo{Owner: "agentfox", Name: "agent-fox"}, Number: 10}

	// 2. Read PR and assert HeadSHA is resolved
	pr, err := c.ReadPullRequest(ctx, ref)
	if err != nil {
		t.Fatalf("ReadPullRequest failed: %v", err)
	}
	if pr.HeadSHA == "" {
		t.Fatalf("expected non-empty pr.HeadSHA")
	}
	if pr.HeadSHA != "c0ffee1234567890abcdef1234567890abcdef12" {
		t.Errorf("pr.HeadSHA = %q, want 'c0ffee1234567890abcdef1234567890abcdef12'", pr.HeadSHA)
	}

	// 3. Get CI check runs
	checks, _, err := issuex.ReadAllCheckRuns(ctx, c, ref, 100)
	if err != nil {
		t.Fatalf("ReadAllCheckRuns failed: %v", err)
	}
	if len(checks) == 0 {
		t.Fatalf("expected at least 1 check run, got 0")
	}
	if checks[0].Name != "continuous-integration" {
		t.Errorf("checks[0].Name = %q, want 'continuous-integration'", checks[0].Name)
	}
	if checks[0].Conclusion != "success" {
		t.Errorf("checks[0].Conclusion = %q, want 'success'", checks[0].Conclusion)
	}

	// 4. Post review comment
	err = c.PostReviewComment(ctx, ref, "Smoke review approved")
	if err != nil {
		t.Fatalf("PostReviewComment failed: %v", err)
	}
	if reviewCommentReceived != "Smoke review approved" {
		t.Errorf("reviewCommentReceived = %q, want 'Smoke review approved'", reviewCommentReceived)
	}

	// 5. Merge PR with repository default merge policy
	res, err := c.MergePullRequest(ctx, ref, issuex.MergeOptions{Method: issuex.MergeMethodDefault})
	if err != nil {
		t.Fatalf("MergePullRequest failed: %v", err)
	}
	if !res.Merged {
		t.Errorf("expected res.Merged == true")
	}
	if res.SHA != "merge_commit_sha_c0ffee" {
		t.Errorf("res.SHA = %q, want 'merge_commit_sha_c0ffee'", res.SHA)
	}
	if mergeMethodReceived != "merge" {
		t.Errorf("mergeMethodReceived = %q, want 'merge'", mergeMethodReceived)
	}
}

// TestSmoke_RateLimitBackoffAndRetry_TS_02_27 verifies TS-02-27:
// Rate-limit backoff and retry recovery on GitHub REST request end-to-end flow.
// Verifies: 02-PATH-3
// Given: an authenticated GitHub client with an injected zero-delay sleep function and mock server simulating 403 quota exhaustion on first attempt
// When: calling GetRepository on the client encountering an initial rate limit response with 2 second backoff
// Then: injected sleep function is invoked with 2 seconds, the request is retried once, and the repository metadata is successfully returned
func TestSmoke_RateLimitBackoffAndRetry_TS_02_27(t *testing.T) {
	var slept time.Duration
	var sleepCalls int

	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		att := atomic.AddInt32(&attempts, 1)
		if att == 1 {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message": "API rate limit exceeded"}`))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"full_name": "agentfox/agent-fox",
			"default_branch": "main",
			"private": false,
			"archived": false,
			"permissions": {"push": true, "pull": true, "admin": true}
		}`))
	}))
	defer srv.Close()

	c, err := issuex.New(issuex.Config{
		Forge:  issuex.ForgeTypeGitHub,
		APIURL: srv.URL,
		Token:  "ghp_mocktoken",
		Wait: func(_ context.Context, d time.Duration) error {
			slept = d
			sleepCalls++
			return nil
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	ctx := context.Background()
	repo, err := c.GetRepository(ctx, issuex.Repo{Owner: "agentfox", Name: "agent-fox"})
	if err != nil {
		t.Fatalf("GetRepository failed: %v", err)
	}
	if repo.FullName != "agentfox/agent-fox" {
		t.Errorf("repo.FullName = %q, want 'agentfox/agent-fox'", repo.FullName)
	}
	if sleepCalls != 1 {
		t.Errorf("expected 1 sleep call, got %d", sleepCalls)
	}
	if slept != 2*time.Second {
		t.Errorf("slept = %v, want %v", slept, 2*time.Second)
	}
	if atomic.LoadInt32(&attempts) != 2 {
		t.Errorf("expected 2 server attempts, got %d", atomic.LoadInt32(&attempts))
	}
}
