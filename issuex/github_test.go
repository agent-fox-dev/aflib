package issuex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/quick"
	"time"
)

// TestGitHub_Client_TS_02_1 verifies TS-02-1:
// GitHub client adapter implements Client interface, handles authentication state, and closes idle transport connections.
// Verifies: 02-REQ-1.1, 02-REQ-1.4
func TestGitHub_Client_TS_02_1(t *testing.T) {
	var _ Client = (*githubClient)(nil)

	c := newTestGitHubClient(Config{Token: "ghp_secret"})
	if !c.Authenticated() {
		t.Errorf("expected Authenticated() == true, got false")
	}
	if err := c.Close(); err != nil {
		t.Errorf("expected Close() == nil, got %v", err)
	}

	unauth := newTestGitHubClient(Config{})
	if unauth.Authenticated() {
		t.Errorf("expected Authenticated() == false, got true")
	}
}

// TestGitHub_Constructor_TS_02_2 verifies TS-02-2:
// New builds the GitHub adapter with the API URL, token and user agent of the
// Config, and their defaults where it names none.
// Verifies: 02-REQ-1.2
func TestGitHub_Constructor_TS_02_2(t *testing.T) {
	c1, err := New(Config{Forge: ForgeTypeGitHub, APIURL: "https://ghe.example.com/api/v3/", Token: "tok1", UserAgent: "custom-ua"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	gh1, ok := adapterOf(c1).(*githubClient)
	if !ok {
		t.Fatalf("expected *githubClient, got %T", c1)
	}
	if gh1.baseURL != "https://ghe.example.com/api/v3" {
		t.Errorf("expected baseURL https://ghe.example.com/api/v3, got %s", gh1.baseURL)
	}
	if gh1.token != "tok1" {
		t.Errorf("expected token tok1, got %s", gh1.token)
	}
	if gh1.userAgent != "custom-ua" {
		t.Errorf("expected userAgent custom-ua, got %s", gh1.userAgent)
	}

	c2, err := New(Config{Forge: ForgeTypeGitHub})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	gh2 := adapterOf(c2).(*githubClient)
	if gh2.baseURL != "https://api.github.com" {
		t.Errorf("expected baseURL https://api.github.com, got %s", gh2.baseURL)
	}
	if gh2.token != "" {
		t.Errorf("expected no token, got %s", gh2.token)
	}
	if gh2.userAgent != "agent-fox" {
		t.Errorf("expected userAgent agent-fox, got %s", gh2.userAgent)
	}
	if gh2.timeout != 30*time.Second {
		t.Errorf("expected a 30s request deadline, got %v", gh2.timeout)
	}
}

// TestGitHub_Factory_TS_02_3 verifies TS-02-3:
// New constructs and returns the GitHub client when the remote URL names GitHub.
// Verifies: 02-REQ-1.3
func TestGitHub_Factory_TS_02_3(t *testing.T) {
	client, err := New(Config{
		Repo:      Repo{Owner: "agentfox", Name: "agent-fox"},
		RemoteURL: "https://github.com/agentfox/agent-fox.git",
		Token:     "dummy-token",
	})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if client == nil {
		t.Fatal("expected non-nil client")
	}
	if !client.Authenticated() {
		t.Errorf("expected Authenticated() == true, got false")
	}
	ghClient, ok := adapterOf(client).(*githubClient)
	if !ok {
		t.Fatalf("expected *githubClient, got %T", client)
	}
	if ghClient.repo.Owner != "agentfox" {
		t.Errorf("expected repo owner agentfox, got %s", ghClient.repo.Owner)
	}
}

// TestGitHub_Headers_TS_02_4 verifies TS-02-4:
// Outgoing HTTP requests consistently format GitHub API headers and authentication tokens.
// Verifies: 02-REQ-1.5
func TestGitHub_Headers_TS_02_4(t *testing.T) {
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

		// Sanitize token to valid HTTP header characters
		var tokenBuilder strings.Builder
		for _, r := range rawToken {
			if r >= 33 && r <= 126 {
				tokenBuilder.WriteRune(r)
			}
		}
		token := tokenBuilder.String()

		c := newTestGitHubClient(Config{APIURL: srv.URL, Token: token})
		_ = c.do(context.Background(), method, path, body, nil)

		mu.Lock()
		defer mu.Unlock()
		if captured == nil {
			return false
		}

		ok := captured.Header.Get("Accept") == "application/vnd.github+json" &&
			captured.Header.Get("X-GitHub-Api-Version") == "2022-11-28" &&
			captured.Header.Get("User-Agent") != ""

		if token != "" {
			ok = ok && captured.Header.Get("Authorization") == "Bearer "+token
		} else {
			ok = ok && captured.Header.Get("Authorization") == ""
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

// TestGitHub_Transport_RateLimit_TS_02_22 verifies TS-02-22:
// Transport executes single rate-limit retry with injectable sleep and returns ErrRateLimited if limit exceeded.
// Verifies: 02-REQ-7.2, 02-REQ-7.3, 02-REQ-7.6
func TestGitHub_Transport_RateLimit_TS_02_22(t *testing.T) {
	var slept time.Duration
	waitFn := func(_ context.Context, d time.Duration) error { slept = d; return nil }

	// Case 1: 429 with 5-second backoff succeeds on retry
	attempts := 0
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"full_name": "o/r"}`))
	}))
	defer srv1.Close()

	c1 := newTestGitHubClient(Config{APIURL: srv1.URL, Token: "tok"})
	c1.wait = waitFn
	_, err1 := c1.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"})
	if err1 != nil {
		t.Errorf("expected err1 == nil, got %v", err1)
	}
	if attempts != 2 {
		t.Errorf("expected 2 attempts, got %d", attempts)
	}
	if slept != 5*time.Second && slept != 6*time.Second {
		t.Errorf("expected slept around 5s-6s, got %v", slept)
	}

	// Case 2: 403 quota exhaustion with a reset beyond the deadline aborts immediately
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(200*time.Second).Unix(), 10))
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv2.Close()

	c2 := newTestGitHubClient(Config{APIURL: srv2.URL, Token: "tok"})
	c2.wait = waitFn
	_, err2 := c2.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"})
	if !IsRateLimited(err2) {
		t.Errorf("expected IsRateLimited(err2) == true, got %v", err2)
	}
}

// TestGitHub_Transport_ErrorFormat_TS_02_23 verifies TS-02-23:
// GitHub REST error JSON payloads format into the error message with field-level details.
// Verifies: 02-REQ-7.4
func TestGitHub_Transport_ErrorFormat_TS_02_23(t *testing.T) {
	type fieldError struct {
		Field string `json:"field"`
		Code  string `json:"code"`
	}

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

	f := func(rawMsg, f1, c1, f2, c2 string) bool {
		msg := cleanWord(rawMsg, "Validation Failed")
		fieldErrs := []fieldError{
			{Field: cleanWord(f1, "name"), Code: cleanWord(c1, "already_exists")},
			{Field: cleanWord(f2, "email"), Code: cleanWord(c2, "invalid")},
		}

		payload, err := json.Marshal(map[string]any{
			"message": msg,
			"errors":  fieldErrs,
		})
		if err != nil {
			return false
		}

		resp := &http.Response{StatusCode: http.StatusUnprocessableEntity, Header: http.Header{}}
		httpErr := forgeHTTP{readAnswer: readGitHubAnswer, authenticated: true}.answerError("POST", "/repos/o/r/labels", resp, payload, time.Now())
		expectedPrefix := msg
		if !strings.Contains(httpErr.Error(), expectedPrefix) {
			return false
		}
		for _, fe := range fieldErrs {
			if !strings.Contains(httpErr.Error(), fe.Field) || !strings.Contains(httpErr.Error(), fe.Code) {
				return false
			}
		}
		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatalf("property failed: %v", err)
	}
}

// TestGitHub_Transport_SentinelErrors_TS_02_24 verifies TS-02-24:
// Transport maps HTTP 404 to ErrNotFound and 409 and 405 to ErrConflict.
// Verifies: 02-REQ-7.5
func TestGitHub_Transport_SentinelErrors_TS_02_24(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message": "Not Found"}`))
		case "/409":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"message": "Conflict"}`))
		case "/405":
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(`{"message": "Method Not Allowed"}`))
		}
	}))
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})

	err404 := c.do(context.Background(), "GET", "/404", nil, nil)
	if !IsNotFound(err404) {
		t.Errorf("expected IsNotFound(err404) == true, got %v", err404)
	}
	if !errors.Is(err404, ErrNotFound) {
		t.Errorf("expected errors.Is(err404, ErrNotFound), got %v", err404)
	}

	err409 := c.do(context.Background(), "POST", "/409", nil, nil)
	if !IsConflict(err409) {
		t.Errorf("expected IsConflict(err409) == true, got %v", err409)
	}
	if !errors.Is(err409, ErrConflict) {
		t.Errorf("expected errors.Is(err409, ErrConflict), got %v", err409)
	}

	err405 := c.do(context.Background(), "PUT", "/405", nil, nil)
	if !IsConflict(err405) {
		t.Errorf("expected IsConflict(err405) == true, got %v", err405)
	}
	if !errors.Is(err405, ErrConflict) {
		t.Errorf("expected errors.Is(err405, ErrConflict), got %v", err405)
	}
}

// TestGitHub_GetRepository_TS_02_5 verifies TS-02-5:
// GetRepository fetches repository metadata and records permissions and merge policy settings.
// Verifies: 02-REQ-2.1, 02-REQ-2.2
func TestGitHub_GetRepository_TS_02_5(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", r.Method)
		}
		if r.URL.Path != "/repos/owner/test-repo" {
			t.Errorf("expected /repos/owner/test-repo, got %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"full_name": "owner/test-repo",
			"default_branch": "main",
			"private": true,
			"archived": false,
			"permissions": {"push": true, "pull": true, "admin": false},
			"allow_merge_commit": true,
			"allow_squash_merge": false,
			"allow_rebase_merge": true
		}`))
	}))
	defer srv.Close()

	c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	repo, err := c.GetRepository(context.Background(), Repo{Owner: "owner", Name: "test-repo"})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if repo.FullName != "owner/test-repo" {
		t.Errorf("expected FullName owner/test-repo, got %s", repo.FullName)
	}
	if repo.DefaultBranch != "main" {
		t.Errorf("expected DefaultBranch main, got %s", repo.DefaultBranch)
	}
	if !repo.Private {
		t.Errorf("expected Private true, got false")
	}
	if repo.Archived {
		t.Errorf("expected Archived false, got true")
	}
	if !repo.Permissions.Push || !repo.Permissions.Pull || repo.Permissions.Admin {
		t.Errorf("expected Push=true, Pull=true, Admin=false, got %+v", repo.Permissions)
	}
	if !sameBool(repo.AllowMergeCommit, new(true)) || !sameBool(repo.AllowSquashMerge, new(false)) || !sameBool(repo.AllowRebaseMerge, new(true)) {
		t.Errorf("expected AllowMergeCommit=true, AllowSquashMerge=false, AllowRebaseMerge=true, got %s, %s, %s",
			showBool(repo.AllowMergeCommit), showBool(repo.AllowSquashMerge), showBool(repo.AllowRebaseMerge))
	}
}

// TestGitHub_GetRepository_TS_02_6 verifies TS-02-6:
// GetRepository wraps ErrNotFound on 404 responses with private repo guidance for unauthenticated callers.
// Verifies: 02-REQ-2.3, 02-REQ-2.4
func TestGitHub_GetRepository_TS_02_6(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message": "Not Found"}`))
	}))
	defer srv.Close()

	unauth := newTestGitHubClient(Config{APIURL: srv.URL})
	_, errUnauth := unauth.GetRepository(context.Background(), Repo{Owner: "owner", Name: "priv-repo"})
	if !IsNotFound(errUnauth) {
		t.Errorf("expected IsNotFound(errUnauth) == true, got %v", errUnauth)
	}
	if !strings.Contains(strings.ToLower(errUnauth.Error()), "private") {
		t.Errorf("expected error message to contain 'private', got %s", errUnauth.Error())
	}

	auth := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
	_, errAuth := auth.GetRepository(context.Background(), Repo{Owner: "owner", Name: "priv-repo"})
	if !IsNotFound(errAuth) {
		t.Errorf("expected IsNotFound(errAuth) == true, got %v", errAuth)
	}
	if strings.Contains(strings.ToLower(errAuth.Error()), "private") {
		t.Errorf("expected auth error not to contain 'private', got %s", errAuth.Error())
	}
}

// GitHub gives the merge settings only to a credential that may administer
// the repository: each is reported as the forge gives it, and a member the
// answer leaves out is not reported.
func TestGitHubGetRepository_ReportsMergeSettingsAsTheForgeGivesThem(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		answer                string
		merge, squash, rebase *bool
	}{
		{"all allowed", `"allow_merge_commit": true, "allow_squash_merge": true, "allow_rebase_merge": true`, new(true), new(true), new(true)},
		{"none allowed", `"allow_merge_commit": false, "allow_squash_merge": false, "allow_rebase_merge": false`, new(false), new(false), new(false)},
		{"one left out", `"allow_merge_commit": true, "allow_squash_merge": false`, new(true), new(false), nil},
		{"none reported", `"private": false`, nil, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := recordingServer(t, func(request) (int, string) {
				return http.StatusOK, `{"full_name": "o/r", "default_branch": "main", ` + tc.answer + `}`
			})
			c := newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
			r, err := c.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"})
			if err != nil {
				t.Fatal(err)
			}
			if !sameBool(r.AllowMergeCommit, tc.merge) || !sameBool(r.AllowSquashMerge, tc.squash) || !sameBool(r.AllowRebaseMerge, tc.rebase) {
				t.Errorf("merge settings = %s/%s/%s, want %s/%s/%s",
					showBool(r.AllowMergeCommit), showBool(r.AllowSquashMerge), showBool(r.AllowRebaseMerge),
					showBool(tc.merge), showBool(tc.squash), showBool(tc.rebase))
			}
		})
	}
}

// An answer without permissions, as GitHub gives an anonymous read, was
// answered all the same: the repository is readable, and nothing more is
// known. An answer with permissions is reported as it is.
func TestGitHubGetRepository_ReportsPullAllowedWhenTheAnswerHasNoPermissions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer string
		want   RepoPermissions
	}{
		{"no permissions", ``, RepoPermissions{Pull: true}},
		{"push and pull", `, "permissions": {"pull": true, "push": true, "admin": false}`, RepoPermissions{Pull: true, Push: true}},
		{"nothing", `, "permissions": {"pull": false, "push": false, "admin": false}`, RepoPermissions{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := recordingServer(t, func(request) (int, string) {
				return http.StatusOK, `{"full_name": "o/r", "default_branch": "main"` + tc.answer + `}`
			})
			c := newTestGitHubClient(Config{APIURL: srv.URL})
			r, err := c.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"})
			if err != nil {
				t.Fatal(err)
			}
			if r.Permissions != tc.want {
				t.Errorf("permissions = %+v, want %+v", r.Permissions, tc.want)
			}
		})
	}
}
