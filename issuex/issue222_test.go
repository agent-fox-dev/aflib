package issuex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Issue #222 (1): a GitLab merge request is read, updated and commented on
// through the merge-request endpoints; issues and MRs have separate iid
// spaces, so the issue endpoint names another thread.
func TestAGitLabMergeRequestRefUsesTheMergeRequestEndpoints(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.EscapedPath())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/notes") {
			if r.Method == http.MethodPost {
				_, _ = w.Write([]byte(`{"id": 1}`))
				return
			}
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(`{"iid": 5, "title": "t", "description": "d", "state": "opened"}`))
	}))
	defer srv.Close()

	c := newTestGitLabClient(Options{BaseURL: srv.URL, Token: "tok"})
	ref := IssueRef{Repo: Repo{Host: "gitlab.com", Owner: "g", Name: "p"}, Number: 5, IsPullRequest: true}
	ctx := context.Background()
	if _, err := c.ReadIssue(ctx, ref); err != nil {
		t.Fatalf("ReadIssue: %v", err)
	}
	if _, err := c.UpdateIssue(ctx, ref, UpdateIssueRequest{Body: "b"}); err != nil {
		t.Fatalf("UpdateIssue: %v", err)
	}
	if _, err := c.AddComment(ctx, ref, "c"); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	for _, p := range paths {
		if strings.Contains(p, "/issues/") {
			t.Errorf("a merge-request ref reached the issue endpoint: %s", p)
		}
	}
	if len(paths) == 0 || !strings.Contains(strings.Join(paths, "\n"), "/merge_requests/5") {
		t.Errorf("paths = %v", paths)
	}
}

// Issue #222 (2): a credential goes only to the host its configuration names.
func TestTheTokenGoesOnlyToTheHostItIsConfiguredFor(t *testing.T) {
	for _, tc := range []struct {
		name      string
		env       map[string]string
		host      string
		wantType  ForgeType
		wantBase  string
		wantToken string
	}{
		{"self-hosted GitLab, no API URL", map[string]string{"GITLAB_TOKEN": "gl"},
			"gitlab.acme.com", ForgeTypeGitLab, "https://gitlab.acme.com/api/v4", ""},
		{"self-hosted GitHub, no API URL", map[string]string{"GITHUB_TOKEN": "gh"},
			"github.acme.com", ForgeTypeGitHub, "https://github.acme.com/api/v3", ""},
		{"github.com with a GHES API URL", map[string]string{"GITHUB_TOKEN": "gh", "GITHUB_API_URL": "https://ghe.acme.com/api/v3"},
			"github.com", ForgeTypeGitHub, "https://api.github.com", ""},
		{"github.com with its own API URL", map[string]string{"GITHUB_TOKEN": "gh", "GITHUB_API_URL": "https://api.github.com"},
			"github.com", ForgeTypeGitHub, "https://api.github.com", "gh"},
		{"github.com, no API URL", map[string]string{"GITHUB_TOKEN": "gh"},
			"github.com", ForgeTypeGitHub, "https://api.github.com", "gh"},
		{"GHES named by its API URL", map[string]string{"GITHUB_TOKEN": "gh", "GITHUB_API_URL": "https://ghe.acme.com/api/v3"},
			"ghe.acme.com", ForgeTypeGitHub, "https://ghe.acme.com/api/v3", "gh"},
		{"gitlab.com", map[string]string{"GITLAB_TOKEN": "gl"},
			"gitlab.com", ForgeTypeGitLab, "https://gitlab.com/api/v4", "gl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range []string{"GITHUB_TOKEN", "GH_TOKEN", "GITHUB_API_URL", "GITLAB_TOKEN", "GITLAB_API_URL"} {
				t.Setenv(k, tc.env[k])
			}
			ft, opts, err := detectForge(Options{Repo: Repo{Host: tc.host, Owner: "g", Name: "p"}})
			if err != nil {
				t.Fatalf("detectForge: %v", err)
			}
			if ft != tc.wantType || opts.BaseURL != tc.wantBase {
				t.Errorf("forge %q at %q, want %q at %q", ft, opts.BaseURL, tc.wantType, tc.wantBase)
			}
			c, err := NewWithOptions(Options{Repo: Repo{Host: tc.host, Owner: "g", Name: "p"}})
			if err != nil {
				t.Fatalf("NewWithOptions: %v", err)
			}
			if got := c.Authenticated(); got != (tc.wantToken != "") {
				t.Errorf("Authenticated() = %v, want a token only when it belongs to this host (%q)", got, tc.wantToken)
			}
		})
	}
}

// Issue #222 (3): forge detection reads the origin of --dir, not of the
// process's working directory, and a host named by an API URL is that forge.
func TestDetectionReadsTheOriginOfTheGivenDirectory(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	for _, argv := range [][]string{
		{"git", "init", "-q", "-b", "main"},
		{"git", "remote", "add", "origin", "https://gitlab.com/team/app.git"},
	} {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", argv, err, out)
		}
	}
	// Both forges configured: the origin decides. This test runs in a
	// checkout whose own origin is on GitHub.
	t.Setenv("GITHUB_TOKEN", "gh")
	t.Setenv("GITLAB_TOKEN", "gl")
	t.Setenv("GITHUB_API_URL", "")
	t.Setenv("GITLAB_API_URL", "")
	ft, _, err := detectForge(Options{Dir: dir})
	if err != nil || ft != ForgeTypeGitLab {
		t.Errorf("forge = %q (%v), want gitlab from %s's origin", ft, err, dir)
	}

	// A self-hosted host is matched against the configured API URLs before
	// anything else, whatever the checkout's origin.
	t.Setenv("GITLAB_API_URL", "https://git.example.com")
	ft, opts, err := detectForge(Options{Dir: dir, Repo: Repo{Host: "git.example.com", Owner: "team", Name: "app"}})
	if err != nil || ft != ForgeTypeGitLab || !strings.HasPrefix(opts.BaseURL, "https://git.example.com") {
		t.Errorf("forge = %q at %q (%v), want gitlab at git.example.com", ft, opts.BaseURL, err)
	}
}

// Issue #222 (smaller): a redirect is followed only on the origin it
// answers, at most 10 times for one request; any other is refused before its
// target is requested, so no credential reaches another host. Go strips only
// its own auth headers across hosts, not GitLab's PRIVATE-TOKEN.
func TestRedirect_ElsewhereIsRefusedUnrequested(t *testing.T) {
	var targetCount atomic.Int32
	count := func(w http.ResponseWriter, r *http.Request) {
		targetCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"full_name": "o/r", "path_with_namespace": "o/r"}`))
	}
	other := httptest.NewServer(http.HandlerFunc(count))
	defer other.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(count))
	defer secure.Close()

	for _, forge := range []ForgeType{ForgeTypeGitHub, ForgeTypeGitLab} {
		for _, tc := range []struct {
			name     string
			location func(forge *httptest.Server, r *http.Request, n int32) string
			requests int32
		}{
			{"to another port", func(_ *httptest.Server, r *http.Request, _ int32) string {
				return other.URL + r.URL.Path
			}, 1},
			{"from http to https on the same host name", func(_ *httptest.Server, r *http.Request, _ int32) string {
				return secure.URL + r.URL.Path
			}, 1},
			{"an 11th redirect on the same origin", func(_ *httptest.Server, _ *http.Request, n int32) string {
				return fmt.Sprintf("/hop/%d", n)
			}, 11},
		} {
			t.Run(string(forge)+": "+tc.name, func(t *testing.T) {
				targetCount.Store(0)
				var forgeCount atomic.Int32
				var srv *httptest.Server
				srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					n := forgeCount.Add(1)
					http.Redirect(w, r, tc.location(srv, r, n), http.StatusFound)
				}))
				defer srv.Close()
				c, err := New(Config{Forge: forge, APIURL: srv.URL, Token: "secret"})
				if err != nil {
					t.Fatal(err)
				}
				_, err = c.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"})
				var e *Error
				if !errors.As(err, &e) || e.Kind != KindRedirect {
					t.Fatalf("err = %v, want an *Error of kind redirect", err)
				}
				if errors.Unwrap(e) == nil {
					t.Errorf("a refused redirect carries no cause: %v", e)
				}
				if got := targetCount.Load(); got != 0 {
					t.Errorf("the redirect's target received %d requests, want none", got)
				}
				if got := forgeCount.Load(); got != tc.requests {
					t.Errorf("the forge received %d requests, want %d", got, tc.requests)
				}
			})
		}
	}
}

// Issue #222 (smaller): a 429, a 403 that reports no requests remaining, and
// GitHub's secondary rate limit (a 403 while requests remain, saying so in its
// message) are rate limits; any other 403 is a refusal. With no wait stated,
// each fails after its one request.
func TestRateLimitAnswersAreToldFromOtherRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		forge  ForgeType
		status int
		header http.Header
		body   string
		want   Kind
	}{
		{"429", ForgeTypeGitHub, 429, nil, `{"message":"slow down"}`, KindRateLimited},
		{"403 with no requests remaining", ForgeTypeGitHub, 403,
			http.Header{"X-Ratelimit-Remaining": {"0"}}, `{"message":"API rate limit exceeded"}`, KindRateLimited},
		{"gitlab 403 with no requests remaining", ForgeTypeGitLab, 403,
			http.Header{"Ratelimit-Remaining": {"0"}}, `{"message":"403 Forbidden"}`, KindRateLimited},
		{"403 naming a secondary rate limit", ForgeTypeGitHub, 403,
			http.Header{"X-Ratelimit-Remaining": {"12"}}, `{"message":"You have exceeded a secondary rate limit"}`, KindRateLimited},
		{"403 refusing the request", ForgeTypeGitHub, 403,
			http.Header{"X-Ratelimit-Remaining": {"12"}}, `{"message":"Resource not accessible by integration"}`, KindStatus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				for k, v := range tc.header {
					w.Header()[k] = v
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c, err := New(Config{Forge: tc.forge, APIURL: srv.URL, Token: "tok"})
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"})
			var e *Error
			if !errors.As(err, &e) || e.Kind != tc.want {
				t.Fatalf("err = %v, want an *Error of kind %s", err, tc.want)
			}
			if e.Status != tc.status {
				t.Errorf("Status = %d, want %d", e.Status, tc.status)
			}
			if got := count.Load(); got != 1 {
				t.Errorf("the forge received %d requests, want 1", got)
			}
		})
	}
}

// Issue #222 (smaller): changed files, check runs, reviews and MR notes are
// read past their first page.
func TestPullRequestListsArePaginated(t *testing.T) {
	page := func(r *http.Request) int {
		var n int
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &n)
		if n == 0 {
			n = 1
		}
		return n
	}
	many := func(n int, item func(i int) any) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = item(i)
		}
		return out
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		n := 100
		if page(r) > 1 {
			n = 7
		}
		if page(r) > 2 {
			n = 0
		}
		var body any
		switch {
		case strings.HasSuffix(r.URL.Path, "/files"):
			body = many(n, func(i int) any { return map[string]any{"filename": fmt.Sprintf("f%d", i), "status": "modified"} })
		case strings.HasSuffix(r.URL.Path, "/reviews"):
			body = many(n, func(i int) any { return map[string]any{"state": "COMMENTED", "body": "x"} })
		case strings.HasSuffix(r.URL.Path, "/check-runs"):
			body = map[string]any{"check_runs": many(n, func(i int) any { return map[string]any{"name": fmt.Sprint(i)} })}
		case strings.HasSuffix(r.URL.Path, "/pulls/1"):
			body = map[string]any{"number": 1, "head": map[string]any{"sha": "abc"}}
		default:
			body = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer srv.Close()
	c := newTestGitHubClient(Options{BaseURL: srv.URL, Token: "tok"})
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 1, IsPullRequest: true}
	ctx := context.Background()
	if files, err := c.ReadChangedFiles(ctx, ref); err != nil || len(files) != 107 {
		t.Errorf("ReadChangedFiles = %d (%v), want 107", len(files), err)
	}
	if reviews, err := c.GetPRReviews(ctx, ref); err != nil || len(reviews) != 107 {
		t.Errorf("GetPRReviews = %d (%v), want 107", len(reviews), err)
	}
	if checks, err := c.GetCIChecks(ctx, ref); err != nil || len(checks) != 107 {
		t.Errorf("GetCIChecks = %d (%v), want 107", len(checks), err)
	}

	gl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/approvals"):
			_, _ = w.Write([]byte(`{"approved_by": []}`))
		case strings.HasSuffix(r.URL.Path, "/notes"):
			n := 100
			if page(r) > 1 {
				n = 3
			}
			if page(r) > 2 {
				n = 0
			}
			_ = json.NewEncoder(w).Encode(many(n, func(i int) any {
				return map[string]any{"id": i, "body": "note", "system": false, "author": map[string]any{"username": "u"}}
			}))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer gl.Close()
	g := newTestGitLabClient(Options{BaseURL: gl.URL, Token: "tok"})
	reviews, err := g.GetPRReviews(ctx, IssueRef{Repo: Repo{Owner: "g", Name: "p"}, Number: 2, IsPullRequest: true})
	if err != nil || len(reviews) != 103 {
		t.Errorf("GitLab GetPRReviews = %d (%v), want 103 notes", len(reviews), err)
	}
}

// Issue #222 (smaller): the rate-limit wait ends when the caller's context
// is cancelled, and the cancellation is the answer: nothing more is sent.
func TestTheRateLimitWaitEndsWithTheCallersContext(t *testing.T) {
	for _, forge := range []ForgeType{ForgeTypeGitHub, ForgeTypeGitLab} {
		t.Run(string(forge), func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				w.Header().Set("Retry-After", "20")
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer srv.Close()
			c, err := New(Config{Forge: forge, APIURL: srv.URL, Token: "tok"})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			start := time.Now()
			time.AfterFunc(50*time.Millisecond, cancel)
			_, err = c.GetRepository(ctx, Repo{Owner: "o", Name: "r"})
			elapsed := time.Since(start)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want the context's cancellation", err)
			}
			var e *Error
			if errors.As(err, &e) {
				t.Errorf("err = %v is an *Error; the caller's cancellation is not a failed request", err)
			}
			if elapsed >= 2*time.Second {
				t.Errorf("the call returned %s after it started, want soon after the cancellation at 50ms", elapsed)
			}
			if got := count.Load(); got != 1 {
				t.Errorf("the forge received %d requests, want 1", got)
			}
		})
	}
}

// Issue #222 (smaller): issue and PR URLs with a sub-page, and GitLab's
// legacy form without /-/, are read as the thread they name.
func TestParseIssueURLAcceptsSubPagesAndLegacyGitLabPaths(t *testing.T) {
	for raw, want := range map[string]IssueRef{
		"https://github.com/o/r/pull/42/files":            {Repo: Repo{Host: "github.com", Owner: "o", Name: "r"}, Number: 42, IsPullRequest: true},
		"https://github.com/o/r/pull/42/commits":          {Repo: Repo{Host: "github.com", Owner: "o", Name: "r"}, Number: 42, IsPullRequest: true},
		"https://gitlab.com/g/p/-/merge_requests/5/diffs": {Repo: Repo{Host: "gitlab.com", Owner: "g", Name: "p"}, Number: 5, IsPullRequest: true},
		"https://gitlab.com/g/sub/proj/issues/5":          {Repo: Repo{Host: "gitlab.com", Owner: "g/sub", Name: "proj"}, Number: 5},
		"https://gitlab.com/g/p/merge_requests/9":         {Repo: Repo{Host: "gitlab.com", Owner: "g", Name: "p"}, Number: 9, IsPullRequest: true},
		"https://gitlab.com/g/sub/proj/-/issues/7":        {Repo: Repo{Host: "gitlab.com", Owner: "g/sub", Name: "proj"}, Number: 7},
		"https://github.com/o/r/issues/3":                 {Repo: Repo{Host: "github.com", Owner: "o", Name: "r"}, Number: 3},
	} {
		got, ok := ParseIssueURL(raw)
		if !ok || got != want {
			t.Errorf("ParseIssueURL(%s) = %+v, %v; want %+v", raw, got, ok, want)
		}
	}
	for _, raw := range []string{
		"https://github.com/o/r/pull/42/unknown",
		"https://github.com/o/r/issues/x",
		"https://github.com/o/r",
	} {
		if _, ok := ParseIssueURL(raw); ok {
			t.Errorf("ParseIssueURL(%s) accepted", raw)
		}
	}
}
