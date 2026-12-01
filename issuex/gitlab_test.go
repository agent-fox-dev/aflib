package issuex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/quick"
	"time"
)

// TestGitLab_Client_Lifecycle_TS_03_1 verifies TS-03-1:
// GitLab client adapter implements Client interface, handles authentication state, and closes idle transport connections.
// Verifies: 03-REQ-1.1, 03-REQ-1.5
func TestGitLab_Client_Lifecycle_TS_03_1(t *testing.T) {
	var _ Client = (*gitlabClient)(nil)

	c := newTestGitLabClient(Config{Token: "glpat_secret"})
	if c == nil {
		t.Fatalf("expected non-nil client")
	}
	if !c.Authenticated() {
		t.Errorf("expected Authenticated() == true for authenticated client")
	}
	if err := c.Close(); err != nil {
		t.Errorf("expected Close() == nil, got %v", err)
	}

	unauth := newTestGitLabClient(Config{})
	if unauth == nil {
		t.Fatalf("expected non-nil client")
	}
	if unauth.Authenticated() {
		t.Errorf("expected Authenticated() == false for unauthenticated client")
	}
}

// TestGitLab_Constructor_TS_03_2 verifies TS-03-2:
// New builds the GitLab adapter with the API URL, token and user agent of the
// Config, /api/v4 appended where the API URL lacks it, and their defaults
// where it names none.
// Verifies: 03-REQ-1.2
func TestGitLab_Constructor_TS_03_2(t *testing.T) {
	c1, err1 := New(Config{
		Forge:     ForgeTypeGitLab,
		APIURL:    "https://gitlab.example.com/subpath/",
		Token:     "tok1",
		UserAgent: "custom-ua",
	})
	if err1 != nil {
		t.Fatalf("unexpected error: %v", err1)
	}
	gc1, ok := adapterOf(c1).(*gitlabClient)
	if !ok {
		t.Fatalf("expected *gitlabClient, got %T", c1)
	}
	if gc1.baseURL != "https://gitlab.example.com/subpath/api/v4" {
		t.Errorf("baseURL = %q, want %q", gc1.baseURL, "https://gitlab.example.com/subpath/api/v4")
	}
	if gc1.token != "tok1" {
		t.Errorf("token = %q, want %q", gc1.token, "tok1")
	}
	if gc1.userAgent != "custom-ua" {
		t.Errorf("userAgent = %q, want %q", gc1.userAgent, "custom-ua")
	}

	c2, err2 := New(Config{Forge: ForgeTypeGitLab, APIURL: "https://gl.corp/api/v4/"})
	if err2 != nil {
		t.Fatalf("unexpected error: %v", err2)
	}
	gc2, ok := adapterOf(c2).(*gitlabClient)
	if !ok {
		t.Fatalf("expected *gitlabClient, got %T", c2)
	}
	if gc2.baseURL != "https://gl.corp/api/v4" {
		t.Errorf("baseURL = %q, want %q", gc2.baseURL, "https://gl.corp/api/v4")
	}
	if gc2.token != "" {
		t.Errorf("token = %q, want none", gc2.token)
	}
	if gc2.userAgent != "agent-fox" {
		t.Errorf("userAgent = %q, want agent-fox", gc2.userAgent)
	}
	if gc2.timeout != 30*time.Second {
		t.Errorf("expected a 30s request deadline, got %v", gc2.timeout)
	}
}

// TestGitLab_Factory_Wiring_TS_03_3 verifies TS-03-3:
// New constructs and returns the GitLab client when the remote URL names GitLab.
// Verifies: 03-REQ-1.3
func TestGitLab_Factory_Wiring_TS_03_3(t *testing.T) {
	client, err := New(Config{
		Repo:      Repo{Owner: "group/subgroup", Name: "project"},
		RemoteURL: "https://gitlab.com/group/subgroup/project.git",
		Token:     "glpat-token",
	})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if client == nil {
		t.Fatalf("expected non-nil client")
	}
	if !client.Authenticated() {
		t.Errorf("expected Authenticated() == true")
	}
	gc, ok := adapterOf(client).(*gitlabClient)
	if !ok {
		t.Fatalf("expected *gitlabClient, got %T", client)
	}
	if gc.repo.String() != "group/subgroup/project" {
		t.Errorf("repo = %q, want group/subgroup/project", gc.repo.String())
	}
}

// TestGitLab_Headers_Property_TS_03_5 verifies TS-03-5:
// Outgoing HTTP requests consistently format GitLab API headers and authentication tokens.
// Verifies: 03-REQ-1.6
func TestGitLab_Headers_Property_TS_03_5(t *testing.T) {
	var mu sync.Mutex
	var captured *http.Request

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		captured = r.Clone(r.Context())
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()

	methods := []string{"GET", "POST", "PUT", "PATCH", "DELETE"}
	f := func(methodIdx uint8, pathSeed uint16, rawToken string, body []byte) bool {
		method := methods[int(methodIdx)%len(methods)]
		path := fmt.Sprintf("/path/%d", pathSeed)

		var tokenBuilder strings.Builder
		for _, r := range rawToken {
			if r >= 33 && r <= 126 {
				tokenBuilder.WriteRune(r)
			}
		}
		token := tokenBuilder.String()

		c := newTestGitLabClient(Config{APIURL: srv.URL, Token: token})
		_ = c.do(context.Background(), method, path, body, nil)

		mu.Lock()
		defer mu.Unlock()
		if captured == nil {
			return false
		}

		ok := captured.Header.Get("Accept") == "application/json" &&
			captured.Header.Get("User-Agent") != ""

		if token != "" {
			ok = ok && captured.Header.Get("PRIVATE-TOKEN") == token
		} else {
			ok = ok && captured.Header.Get("PRIVATE-TOKEN") == ""
		}

		if len(body) > 0 {
			ok = ok && captured.Header.Get("Content-Type") == "application/json"
		} else {
			ok = ok && captured.Header.Get("Content-Type") == ""
		}

		return ok
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatalf("property failed: %v", err)
	}
}

// TestGitLab_Transport_RateLimit_TS_03_26 verifies TS-03-26:
// Rate-limit backoff waits through the configured wait and retries once, failing with ErrRateLimited if the wait exceeds the deadline or the retry fails.
// Verifies: 03-REQ-7.2, 03-REQ-7.3, 03-REQ-7.6
func TestGitLab_Transport_RateLimit_TS_03_26(t *testing.T) {
	var mu sync.Mutex
	var sleepDurations []time.Duration
	mockWait := func(_ context.Context, d time.Duration) error {
		mu.Lock()
		sleepDurations = append(sleepDurations, d)
		mu.Unlock()
		return nil
	}

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		c := calls
		mu.Unlock()

		p := strings.TrimPrefix(r.URL.Path, "/api/v4")
		if p == "/retry-ok" && c == 1 {
			w.Header().Set("Retry-After", "10")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message": "Rate limit exceeded"}`))
			return
		}
		if p == "/retry-fail" {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message": "Rate limit exceeded"}`))
			return
		}
		if p == "/retry-excessive" {
			w.Header().Set("Retry-After", "125")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message": "Rate limit exceeded"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status": "ok"}`))
	}))
	defer srv.Close()

	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
	c.wait = mockWait

	// Case 1: a Retry-After that fits the 30s deadline retries once and succeeds
	mu.Lock()
	calls = 0
	sleepDurations = nil
	mu.Unlock()

	err1 := c.do(context.Background(), "GET", "/retry-ok", nil, nil)
	if err1 != nil {
		t.Fatalf("expected err1 == nil, got %v", err1)
	}
	// Exactly the Retry-After plus the one second the stated wait adds
	// (docs/errata/03_retry_after_buffer.md).
	if len(sleepDurations) != 1 || sleepDurations[0] != 11*time.Second {
		t.Errorf("expected exactly one sleep of 11s (Retry-After 10 + 1), got %v", sleepDurations)
	}

	// Case 2: a Retry-After beyond the deadline aborts immediately with ErrRateLimited
	err2 := c.do(context.Background(), "GET", "/retry-excessive", nil, nil)
	if !IsRateLimited(err2) {
		t.Errorf("expected IsRateLimited(err2) == true, got %v", err2)
	}

	// Case 3: retried request fails, returns ErrRateLimited
	err3 := c.do(context.Background(), "GET", "/retry-fail", nil, nil)
	if !IsRateLimited(err3) {
		t.Errorf("expected IsRateLimited(err3) == true, got %v", err3)
	}
}

// TestGitLab_Transport_ErrorPayloads_TS_03_27 verifies TS-03-27:
// Error response payloads format the error message from string, validation object, or error description.
// Verifies: 03-REQ-7.4
func TestGitLab_Transport_ErrorPayloads_TS_03_27(t *testing.T) {
	cleanWord := func(s, def string) string {
		var sb strings.Builder
		for _, r := range s {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
				sb.WriteRune(r)
			}
		}
		if sb.Len() == 0 {
			return def
		}
		return sb.String()
	}

	f := func(msgChoice uint8, w1, w2, w3 string) bool {
		str1 := cleanWord(w1, "error_one")
		str2 := cleanWord(w2, "error_two")
		str3 := cleanWord(w3, "error_three")

		var payload []byte
		var expectedMessage string

		switch msgChoice % 3 {
		case 0:
			// Plain string message
			expectedMessage = str1 + " " + str2
			payload, _ = json.Marshal(map[string]string{
				"message": expectedMessage,
			})
		case 1:
			// Nested validation object
			expectedMessage = str1 + ": " + str2
			payload, _ = json.Marshal(map[string]any{
				"message": map[string][]string{
					str1: {str2},
				},
			})
		case 2:
			// error and error_description
			expectedMessage = str1 + ": " + str3
			payload, _ = json.Marshal(map[string]string{
				"error":             str1,
				"error_description": str3,
			})
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
		err := c.do(context.Background(), "GET", "/err", nil, nil)
		return err != nil && strings.Contains(err.Error(), expectedMessage)
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatalf("property failed: %v", err)
	}
}

// TestGitLab_Transport_SentinelErrors_TS_03_28 verifies TS-03-28:
// HTTP transport wraps sentinel errors ErrNotFound for 404 and ErrConflict for 405, 406, and 409.
// Verifies: 03-REQ-7.5
func TestGitLab_Transport_SentinelErrors_TS_03_28(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/api/v4")
		switch p {
		case "/404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message": "not found"}`))
		case "/405":
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(`{"message": "method not allowed"}`))
		case "/406":
			w.WriteHeader(http.StatusNotAcceptable)
			_, _ = w.Write([]byte(`{"message": "not acceptable"}`))
		case "/409":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"message": "conflict"}`))
		}
	}))
	defer srv.Close()

	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})

	err404 := c.do(context.Background(), "GET", "/404", nil, nil)
	if !IsNotFound(err404) {
		t.Errorf("expected IsNotFound(err404) == true, got %v", err404)
	}

	err405 := c.do(context.Background(), "GET", "/405", nil, nil)
	if !IsConflict(err405) {
		t.Errorf("expected IsConflict(err405) == true, got %v", err405)
	}

	err406 := c.do(context.Background(), "GET", "/406", nil, nil)
	if !IsConflict(err406) {
		t.Errorf("expected IsConflict(err406) == true, got %v", err406)
	}

	err409 := c.do(context.Background(), "GET", "/409", nil, nil)
	if !IsConflict(err409) {
		t.Errorf("expected IsConflict(err409) == true, got %v", err409)
	}
}

// TestGitLab_Path_Property_TS_03_6 verifies TS-03-6:
// Project-scoped REST endpoints format project path as url.PathEscape(repo.String()) with slashes replaced by %2F.
// Verifies: 03-REQ-2.1
func TestGitLab_Path_Property_TS_03_6(t *testing.T) {
	f := func(owner, name string) bool {
		r := Repo{Owner: owner, Name: name}
		expected := url.PathEscape(r.String())
		expected = strings.ReplaceAll(expected, "/", "%2F")
		return projectPath(r) == expected && !strings.Contains(projectPath(r), "/")
	}
	if err := quick.Check(f, nil); err != nil {
		t.Fatalf("projectPath property failed: %v", err)
	}

	// Specific test cases for nested paths and special characters
	cases := []struct {
		repo Repo
		want string
	}{
		{Repo{Owner: "group", Name: "project"}, "group%2Fproject"},
		{Repo{Owner: "group/subgroup", Name: "project"}, "group%2Fsubgroup%2Fproject"},
		{Repo{Owner: "a/b/c", Name: "d"}, "a%2Fb%2Fc%2Fd"},
	}
	for _, tc := range cases {
		if got := projectPath(tc.repo); got != tc.want {
			t.Errorf("projectPath(%+v) = %q, want %q", tc.repo, got, tc.want)
		}
	}
}

// TestGitLab_GetRepository_TS_03_7 verifies TS-03-7:
// GetRepository retrieves project metadata, calculates permissions from effective access level, and records merge policy settings.
// Verifies: 03-REQ-2.2, 03-REQ-2.3
func TestGitLab_GetRepository_TS_03_7(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if r.URL.EscapedPath() != "/api/v4/projects/group%2Fproject" {
			t.Errorf("escaped path = %s, want /api/v4/projects/group%%2Fproject", r.URL.EscapedPath())
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"path_with_namespace": "group/project",
			"default_branch": "main",
			"visibility": "private",
			"archived": false,
			"permissions": {
				"project_access": {"access_level": 30},
				"group_access": {"access_level": 20}
			},
			"merge_method": "merge",
			"squash_option": "default_on"
		}`))
	}))
	defer srv.Close()

	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "glpat-tok"})
	repo, err := c.GetRepository(context.Background(), Repo{Owner: "group", Name: "project"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.FullName != "group/project" {
		t.Errorf("FullName = %q, want %q", repo.FullName, "group/project")
	}
	if repo.DefaultBranch != "main" {
		t.Errorf("DefaultBranch = %q, want %q", repo.DefaultBranch, "main")
	}
	if !repo.Private {
		t.Errorf("Private = %v, want true", repo.Private)
	}
	if repo.Archived {
		t.Errorf("Archived = %v, want false", repo.Archived)
	}
	if !repo.Permissions.Push || !repo.Permissions.Pull || repo.Permissions.Admin {
		t.Errorf("Permissions = %+v, want Push=true, Pull=true, Admin=false", repo.Permissions)
	}
	if !sameBool(repo.AllowMergeCommit, new(true)) || !sameBool(repo.AllowSquashMerge, new(true)) || !sameBool(repo.AllowRebaseMerge, new(false)) {
		t.Errorf("merge settings = %s/%s/%s, want merge and squash allowed, rebase not",
			showBool(repo.AllowMergeCommit), showBool(repo.AllowSquashMerge), showBool(repo.AllowRebaseMerge))
	}

	// Test fallback to c.repo when called with empty Repo{}
	cWithRepo := newTestGitLabClient(Config{
		APIURL: srv.URL,
		Token:  "glpat-tok",
		Repo:   Repo{Owner: "group", Name: "project"},
	})
	repo2, err2 := cWithRepo.GetRepository(context.Background(), Repo{})
	if err2 != nil {
		t.Fatalf("unexpected error on fallback repo: %v", err2)
	}
	if repo2.FullName != "group/project" {
		t.Errorf("repo2.FullName = %q, want group/project", repo2.FullName)
	}

	// Test permissions calculation: public project with no explicit access level
	srvPublic := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"path_with_namespace": "open/repo",
			"default_branch": "master",
			"visibility": "public",
			"archived": true,
			"permissions": null,
			"merge_method": "rebase_merge",
			"squash_option": "never"
		}`))
	}))
	defer srvPublic.Close()

	cPub := newTestGitLabClient(Config{APIURL: srvPublic.URL})
	repoPub, errPub := cPub.GetRepository(context.Background(), Repo{Owner: "open", Name: "repo"})
	if errPub != nil {
		t.Fatalf("unexpected error: %v", errPub)
	}
	if repoPub.Private {
		t.Errorf("expected Private == false for public project")
	}
	if !repoPub.Archived {
		t.Errorf("expected Archived == true")
	}
	if !repoPub.Permissions.Pull {
		t.Errorf("expected Pull == true for public project")
	}
	if repoPub.Permissions.Push || repoPub.Permissions.Admin {
		t.Errorf("expected Push == false, Admin == false for unauthenticated public project, got %+v", repoPub.Permissions)
	}
	if !sameBool(repoPub.AllowMergeCommit, new(false)) || !sameBool(repoPub.AllowSquashMerge, new(false)) || !sameBool(repoPub.AllowRebaseMerge, new(true)) {
		t.Errorf("merge settings = %s/%s/%s, want only rebase allowed",
			showBool(repoPub.AllowMergeCommit), showBool(repoPub.AllowSquashMerge), showBool(repoPub.AllowRebaseMerge))
	}

	// Test admin permissions calculation (access_level >= 40)
	srvAdmin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"path_with_namespace": "corp/admin-proj",
			"default_branch": "main",
			"visibility": "internal",
			"permissions": {
				"group_access": {"access_level": 40}
			}
		}`))
	}))
	defer srvAdmin.Close()

	cAdmin := newTestGitLabClient(Config{APIURL: srvAdmin.URL, Token: "glpat-tok"})
	repoAdmin, errAdmin := cAdmin.GetRepository(context.Background(), Repo{Owner: "corp", Name: "admin-proj"})
	if errAdmin != nil {
		t.Fatalf("unexpected error: %v", errAdmin)
	}
	if !repoAdmin.Private {
		t.Errorf("expected Private == true for internal project")
	}
	if !repoAdmin.Permissions.Pull || !repoAdmin.Permissions.Push || !repoAdmin.Permissions.Admin {
		t.Errorf("expected Pull, Push, Admin all true for access_level 40, got %+v", repoAdmin.Permissions)
	}
}

// TestGitLab_GetRepository_NotFound_TS_03_8 verifies TS-03-8:
// GetRepository maps HTTP 404 to ErrNotFound, adding private project guidance when unauthenticated.
// Verifies: 03-REQ-2.4, 03-REQ-2.5
func TestGitLab_GetRepository_NotFound_TS_03_8(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message": "404 Project Not Found"}`))
	}))
	defer srv.Close()

	unauth := newTestGitLabClient(Config{APIURL: srv.URL})
	_, err1 := unauth.GetRepository(context.Background(), Repo{Owner: "org", Name: "secret"})
	if !IsNotFound(err1) {
		t.Errorf("expected IsNotFound(err1) == true, got %v", err1)
	}
	if !strings.Contains(err1.Error(), "GITLAB_TOKEN") {
		t.Errorf("expected guidance mentioning GITLAB_TOKEN, got %q", err1.Error())
	}

	auth := newTestGitLabClient(Config{APIURL: srv.URL, Token: "glpat-tok"})
	_, err2 := auth.GetRepository(context.Background(), Repo{Owner: "org", Name: "missing"})
	if !IsNotFound(err2) {
		t.Errorf("expected IsNotFound(err2) == true, got %v", err2)
	}
}

// merge_method says which of a merge commit and a rebase a project allows,
// and squash_option whether it allows squash; a member the answer leaves out
// is not reported.
func TestGitLabGetRepository_ReportsMergeSettingsFromMergeMethodAndSquashOption(t *testing.T) {
	methods := []struct {
		member        string
		merge, rebase *bool
	}{
		{`"merge_method": "merge", `, new(true), new(false)},
		{`"merge_method": "rebase_merge", `, new(false), new(true)},
		{`"merge_method": "ff", `, new(false), new(true)},
		{`"merge_method": "semi_linear", `, new(false), new(false)},
		{``, nil, nil},
	}
	squashes := []struct {
		member string
		squash *bool
	}{
		{`"squash_option": "never", `, new(false)},
		{`"squash_option": "always", `, new(true)},
		{`"squash_option": "default_on", `, new(true)},
		{`"squash_option": "default_off", `, new(true)},
		{``, nil},
	}
	for _, m := range methods {
		for _, s := range squashes {
			t.Run(m.member+s.member, func(t *testing.T) {
				srv, _ := recordingServer(t, func(request) (int, string) {
					return http.StatusOK, `{` + m.member + s.member + `"path_with_namespace": "g/p", "visibility": "public"}`
				})
				c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
				r, err := c.GetRepository(context.Background(), Repo{Owner: "g", Name: "p"})
				if err != nil {
					t.Fatal(err)
				}
				if !sameBool(r.AllowMergeCommit, m.merge) || !sameBool(r.AllowRebaseMerge, m.rebase) || !sameBool(r.AllowSquashMerge, s.squash) {
					t.Errorf("merge/squash/rebase = %s/%s/%s, want %s/%s/%s",
						showBool(r.AllowMergeCommit), showBool(r.AllowSquashMerge), showBool(r.AllowRebaseMerge),
						showBool(m.merge), showBool(s.squash), showBool(m.rebase))
				}
			})
		}
	}
}

// A project is private unless GitLab says it is public, an answer without a
// visibility included, and pull is allowed at access level 20 or on a
// project that is not private.
func TestGitLabGetRepository_IsPrivateUnlessPublic(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answer  string
		private bool
		want    RepoPermissions
	}{
		{"public", `"visibility": "public"`, false, RepoPermissions{Pull: true}},
		{"internal", `"visibility": "internal"`, true, RepoPermissions{}},
		{"private", `"visibility": "private"`, true, RepoPermissions{}},
		{"no visibility", `"archived": false`, true, RepoPermissions{}},
		{"private, reporter", `"visibility": "private", "permissions": {"project_access": {"access_level": 20}}`, true, RepoPermissions{Pull: true}},
		{"private, developer by group", `"visibility": "private", "permissions": {"group_access": {"access_level": 30}}`, true, RepoPermissions{Pull: true, Push: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := recordingServer(t, func(request) (int, string) {
				return http.StatusOK, `{"path_with_namespace": "g/p", ` + tc.answer + `}`
			})
			c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
			r, err := c.GetRepository(context.Background(), Repo{Owner: "g", Name: "p"})
			if err != nil {
				t.Fatal(err)
			}
			if r.Private != tc.private || r.Permissions != tc.want {
				t.Errorf("private %v permissions %+v, want %v %+v", r.Private, r.Permissions, tc.private, tc.want)
			}
		})
	}
}
