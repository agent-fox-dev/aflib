package issuex_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agent-fox-dev/aflib/issuex"
)

// TestNewWithOptions_NoOp_TS_01_14 verifies TS-01-14:
// NewWithOptions instantiates a NoOpClient when NoOp option is enabled.
// Verifies: 01-REQ-4.1
func TestNewWithOptions_NoOp_TS_01_14(t *testing.T) {
	client, err := issuex.NewWithOptions(issuex.Options{NoOp: true})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if client == nil {
		t.Fatal("expected non-nil client")
	}
	if client.Authenticated() {
		t.Errorf("expected Authenticated() to be false, got true")
	}
	if _, ok := client.(*issuex.NoOpClient); !ok {
		t.Errorf("expected client to be *issuex.NoOpClient, got %T", client)
	}
}

// TestNewWithOptions_EnvironmentVariables_TS_01_16 verifies TS-01-16:
// NewWithOptions detects forge type and endpoints from forge-specific environment variables.
// Verifies: 01-REQ-4.4, 01-REQ-4.5
func TestNewWithOptions_EnvironmentVariables_TS_01_16(t *testing.T) {
	// GitHub only
	issuex.ClearForgeEnv(t)
	t.Setenv("GITHUB_TOKEN", "gh-tok")
	c1, err1 := issuex.NewWithOptions(issuex.Options{})
	if err1 != nil {
		t.Errorf("expected nil error for GitHub env, got %v", err1)
	}
	if c1 == nil || !c1.Authenticated() {
		t.Errorf("expected authenticated client for GitHub env")
	}

	// GitHub with GH_TOKEN
	issuex.ClearForgeEnv(t)
	t.Setenv("GH_TOKEN", "gh-fallback-tok")
	cGH, errGH := issuex.NewWithOptions(issuex.Options{})
	if errGH != nil {
		t.Errorf("expected nil error for GH_TOKEN, got %v", errGH)
	}
	if cGH == nil || !cGH.Authenticated() {
		t.Errorf("expected authenticated client for GH_TOKEN")
	}

	// GitLab only
	issuex.ClearForgeEnv(t)
	t.Setenv("GITLAB_TOKEN", "gl-tok")
	c2, err2 := issuex.NewWithOptions(issuex.Options{})
	if err2 != nil {
		t.Errorf("expected nil error for GitLab env, got %v", err2)
	}
	if c2 == nil || !c2.Authenticated() {
		t.Errorf("expected authenticated client for GitLab env")
	}
}

// TestNewWithOptions_GitOriginFallback_TS_01_17 verifies TS-01-17:
// NewWithOptions falls back to local git origin remote when environment variables are inconclusive.
// Verifies: 01-REQ-4.6
func TestNewWithOptions_GitOriginFallback_TS_01_17(t *testing.T) {
	issuex.ClearForgeEnv(t)

	// GitLab remote fallback with no env vars
	glDir := setupTempGitRepoWithOrigin(t, "git@gitlab.com:team/project.git")
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get working dir: %v", err)
	}
	if err := os.Chdir(glDir); err != nil {
		t.Fatalf("failed to chdir to %s: %v", glDir, err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	cGL, errGL := issuex.NewWithOptions(issuex.Options{})
	if errGL != nil {
		t.Errorf("expected nil error for gitlab origin remote fallback, got %v", errGL)
	}
	if cGL == nil {
		t.Errorf("expected non-nil client for gitlab origin remote")
	}

	// GitHub remote fallback with both env vars present
	ghDir := setupTempGitRepoWithOrigin(t, "git@github.com:team/project.git")
	if err := os.Chdir(ghDir); err != nil {
		t.Fatalf("failed to chdir to %s: %v", ghDir, err)
	}
	t.Setenv("GITHUB_TOKEN", "gh-tok")
	t.Setenv("GITLAB_TOKEN", "gl-tok")

	cGH, errGH := issuex.NewWithOptions(issuex.Options{})
	if errGH != nil {
		t.Errorf("expected nil error for github origin remote with both env vars, got %v", errGH)
	}
	if cGH == nil || !cGH.Authenticated() {
		t.Errorf("expected authenticated client for github origin remote")
	}
}

// TestNewWithOptions_AmbiguousForge_TS_01_18 verifies TS-01-18:
// NewWithOptions returns an error wrapping ErrAmbiguousForge when forge cannot be determined.
// Verifies: 01-REQ-4.7
func TestNewWithOptions_AmbiguousForge_TS_01_18(t *testing.T) {
	issuex.ClearForgeEnv(t)

	nonGitDir := t.TempDir()
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get working dir: %v", err)
	}
	if err := os.Chdir(nonGitDir); err != nil {
		t.Fatalf("failed to chdir to %s: %v", nonGitDir, err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	client, err := issuex.NewWithOptions(issuex.Options{})
	if client != nil {
		t.Errorf("expected nil client, got %v", client)
	}
	if !errors.Is(err, issuex.ErrAmbiguousForge) {
		t.Errorf("expected error wrapping ErrAmbiguousForge, got %v", err)
	}
}

// TestNewWithOptions_UnclassifiedHostSendsNothing verifies 01-REQ-4.7 and the
// rule behind it: a host whose name says neither github nor gitlab is
// ErrAmbiguousForge, and no request, with or without a credential, leaves for
// it. The server answers like a GitLab would, so a probe would succeed.
func TestNewWithOptions_UnclassifiedHostSendsNothing(t *testing.T) {
	var requests atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		t.Errorf("unexpected request %s %s with PRIVATE-TOKEN %q", r.Method, r.URL.Path, r.Header.Get("PRIVATE-TOKEN"))
		_, _ = w.Write([]byte(`{"version": "16.8.0-ee"}`))
	})
	plain := httptest.NewServer(handler)
	defer plain.Close()
	secure := httptest.NewTLSServer(handler)
	defer secure.Close()
	secureHost := strings.TrimPrefix(secure.URL, "https://")

	nonGitDir := t.TempDir()
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get working dir: %v", err)
	}
	if err := os.Chdir(nonGitDir); err != nil {
		t.Fatalf("failed to chdir to %s: %v", nonGitDir, err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	cases := map[string]issuex.Options{
		"BaseURL":   {BaseURL: plain.URL},
		"RemoteURL": {RemoteURL: plain.URL + "/corp/app.git", Repo: issuex.Repo{Owner: "corp", Name: "app"}},
		"Repo.Host": {Repo: issuex.Repo{Owner: "corp", Name: "app", Host: secureHost}, HTTPClient: secure.Client()},
		"Token":     {BaseURL: plain.URL, Token: "glpat-explicit"},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			issuex.ClearForgeEnv(t)
			t.Setenv("GITLAB_TOKEN", "glpat-SECRET-from-env")
			t.Setenv("GITHUB_TOKEN", "ghp-SECRET-from-env")

			client, err := issuex.NewWithOptions(opts)
			if client != nil {
				t.Errorf("expected nil client, got %T", client)
			}
			if !errors.Is(err, issuex.ErrAmbiguousForge) {
				t.Errorf("expected ErrAmbiguousForge, got %v", err)
			}
		})
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d request(s) reached an unclassified host, want 0", n)
	}
}

var testRepo = issuex.Repo{Owner: "o", Name: "r"}

// credentialHeaders are the headers either forge carries a credential in.
var credentialHeaders = []string{"Authorization", "PRIVATE-TOKEN"}

func TestNew_SendsEveryRequestToTheAPIURLWithTheToken(t *testing.T) {
	for _, tc := range []struct {
		forge        issuex.ForgeType
		header, want string
	}{
		{issuex.ForgeTypeGitHub, "Authorization", "Bearer tok"},
		{issuex.ForgeTypeGitLab, "PRIVATE-TOKEN", "tok"},
	} {
		t.Run(string(tc.forge), func(t *testing.T) {
			srv := issuex.NewRecordingServer(t)
			c, err := issuex.New(issuex.Config{Forge: tc.forge, APIURL: srv.URL, Token: "tok"})
			if err != nil || c == nil {
				t.Fatalf("New() = %v, %v; want a client", c, err)
			}
			if !c.Authenticated() {
				t.Error("Authenticated() = false, want true")
			}
			if _, err := c.GetRepository(context.Background(), testRepo); err != nil {
				t.Fatalf("GetRepository: %v", err)
			}
			reqs := srv.Requests()
			if len(reqs) != 1 {
				t.Fatalf("the API URL received %d requests, want 1", len(reqs))
			}
			if got := reqs[0].Header.Get(tc.header); got != tc.want {
				t.Errorf("%s = %q, want %q", tc.header, got, tc.want)
			}
		})
	}
}

func TestNew_ReadsNoEnvironment(t *testing.T) {
	for _, forge := range []issuex.ForgeType{issuex.ForgeTypeGitHub, issuex.ForgeTypeGitLab} {
		t.Run(string(forge), func(t *testing.T) {
			srv := issuex.NewRecordingServer(t)
			elsewhere := issuex.NewRecordingServer(t)
			for _, v := range []string{"GITHUB_TOKEN", "GH_TOKEN", "GITLAB_TOKEN"} {
				t.Setenv(v, "env-tok")
			}
			t.Setenv("GITHUB_API_URL", elsewhere.URL)
			t.Setenv("GITLAB_API_URL", elsewhere.URL)
			t.Setenv("PATH", t.TempDir())

			c, err := issuex.New(issuex.Config{Forge: forge, APIURL: srv.URL})
			if err != nil || c == nil {
				t.Fatalf("New() = %v, %v; want a client", c, err)
			}
			if c.Authenticated() {
				t.Error("Authenticated() = true for a Config with no token")
			}
			if _, err := c.GetRepository(context.Background(), testRepo); err != nil {
				t.Fatalf("GetRepository: %v", err)
			}
			reqs := srv.Requests()
			if len(reqs) != 1 {
				t.Fatalf("the configured API URL received %d requests, want 1", len(reqs))
			}
			for _, h := range credentialHeaders {
				if got := reqs[0].Header.Get(h); got != "" {
					t.Errorf("the request carried %s %q, want none", h, got)
				}
			}
			if n := len(elsewhere.Requests()); n != 0 {
				t.Errorf("the API URL of the environment received %d requests, want 0", n)
			}
		})
	}
}

func TestNew_FillsEmptySettingsWithDefaults(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cfg    issuex.Config
		prefix string
	}{
		{"github.com", issuex.Config{Forge: issuex.ForgeTypeGitHub, Repo: issuex.Repo{Owner: "o", Name: "r", Host: "github.com"}}, "https://api.github.com/"},
		{"another GitHub host", issuex.Config{Forge: issuex.ForgeTypeGitHub, Repo: issuex.Repo{Owner: "o", Name: "r", Host: "github.example.com"}}, "https://github.example.com/api/v3/"},
		{"GitHub and no host", issuex.Config{Forge: issuex.ForgeTypeGitHub}, "https://api.github.com/"},
		{"gitlab.com", issuex.Config{Forge: issuex.ForgeTypeGitLab, Repo: issuex.Repo{Owner: "o", Name: "r", Host: "gitlab.com"}}, "https://gitlab.com/api/v4/"},
		{"another GitLab host of the remote", issuex.Config{Forge: issuex.ForgeTypeGitLab, RemoteURL: "git@gitlab.example.com:g/p.git"}, "https://gitlab.example.com/api/v4/"},
		{"GitLab and no host", issuex.Config{Forge: issuex.ForgeTypeGitLab}, "https://gitlab.com/api/v4/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &issuex.RecordingTransport{}
			tc.cfg.Transport = rec
			c, err := issuex.New(tc.cfg)
			if err != nil || c == nil {
				t.Fatalf("New() = %v, %v; want a client", c, err)
			}
			start := time.Now()
			if _, err := c.GetRepository(context.Background(), testRepo); err != nil {
				t.Fatalf("GetRepository: %v", err)
			}
			end := time.Now()
			req := rec.Last()
			if req == nil {
				t.Fatal("the transport received no request")
			}
			if got := req.URL.String(); !strings.HasPrefix(got, tc.prefix) {
				t.Errorf("request URL %q, want the prefix %q", got, tc.prefix)
			}
			if got := req.Header.Get("User-Agent"); got != "agent-fox" {
				t.Errorf("User-Agent = %q, want agent-fox", got)
			}
			deadline, ok := req.Context().Deadline()
			if !ok {
				t.Fatal("the request had no deadline")
			}
			if deadline.Before(start.Add(29*time.Second)) || deadline.After(end.Add(30*time.Second)) {
				t.Errorf("the request's deadline is %v after the call, want 30s", deadline.Sub(start))
			}
		})
	}
}

func TestNew_DefaultBodyLimitIs8MiB(t *testing.T) {
	for _, forge := range []issuex.ForgeType{issuex.ForgeTypeGitHub, issuex.ForgeTypeGitLab} {
		for _, tc := range []struct {
			name       string
			size       int
			unreadable bool
		}{
			{"exactly the limit", 8 << 20, false},
			{"one byte over the limit", 8<<20 + 1, true},
		} {
			t.Run(string(forge)+" "+tc.name, func(t *testing.T) {
				// A JSON object padded with whitespace to the size.
				body := `{"default_branch":"main"}`
				body += strings.Repeat(" ", tc.size-len(body))
				rec := &issuex.RecordingTransport{Respond: func(req *http.Request) *http.Response {
					return issuex.Answer(req, http.StatusOK, body)
				}}
				c, err := issuex.New(issuex.Config{Forge: forge, Transport: rec})
				if err != nil || c == nil {
					t.Fatalf("New() = %v, %v; want a client", c, err)
				}
				repo, err := c.GetRepository(context.Background(), testRepo)
				if !tc.unreadable {
					if err != nil || repo.DefaultBranch != "main" {
						t.Errorf("GetRepository() = %+v, %v; want the answer", repo, err)
					}
					return
				}
				var e *issuex.Error
				if !errors.As(err, &e) || e.Kind != issuex.KindUnreadable {
					t.Errorf("GetRepository() error = %v, want kind unreadable", err)
				}
				if repo != (issuex.Repository{}) {
					t.Errorf("GetRepository() = %+v, want no partial result", repo)
				}
			})
		}
	}
}

func TestNew_ValidatesTheAPIURL(t *testing.T) {
	for _, tc := range []struct{ name, url string }{
		{"no scheme", "api.github.com"},
		{"a path only", "/api/v3"},
		{"another scheme", "ftp://github.example.com"},
		{"no host", "https://"},
		{"userinfo", "https://user:hunter2@github.example.com/api/v3"},
		{"a query", "https://github.example.com/api/v3?x=1"},
		{"a fragment", "https://github.example.com/api/v3#f"},
	} {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			rec := &issuex.RecordingTransport{}
			c, err := issuex.New(issuex.Config{Forge: issuex.ForgeTypeGitHub, APIURL: tc.url, Transport: rec})
			if c != nil {
				t.Errorf("New() returned a client %T, want nil", c)
			}
			if !errors.Is(err, issuex.ErrInvalidConfig) {
				t.Fatalf("New() error = %v, want ErrInvalidConfig", err)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("the error %q carries the password", err)
			}
			if tc.name == "userinfo" && !strings.Contains(err.Error(), "https://github.example.com/api/v3") {
				t.Errorf("the error %q does not name the URL without its userinfo", err)
			}
			if n := rec.Count(); n != 0 {
				t.Errorf("the transport received %d requests, want 0", n)
			}
		})
	}

	for _, tc := range []struct{ name, url, want string }{
		{"accepts http with a port", "http://127.0.0.1:8080/api/v3", "http://127.0.0.1:8080/api/v3/repos/o/r"},
		{"accepts a trailing slash", "https://github.example.com/api/v3/", "https://github.example.com/api/v3/repos/o/r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &issuex.RecordingTransport{}
			c, err := issuex.New(issuex.Config{Forge: issuex.ForgeTypeGitHub, APIURL: tc.url, Transport: rec})
			if err != nil || c == nil {
				t.Fatalf("New() = %v, %v; want a client", c, err)
			}
			if _, err := c.GetRepository(context.Background(), testRepo); err != nil {
				t.Fatalf("GetRepository: %v", err)
			}
			if got := rec.Last().URL.String(); got != tc.want {
				t.Errorf("request URL %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNew_RefusesWhenNoForgeCanBeTold(t *testing.T) {
	for _, tc := range []struct {
		name, apiURL, remoteURL, host string
	}{
		{"an API URL naming neither forge", "https://code.example.com/api", "", "code.example.com"},
		{"an API URL naming both forges", "https://github-gitlab.example.com/api", "", "github-gitlab.example.com"},
		{"an API URL naming both forges and a remote naming one", "https://github-gitlab.example.com/api", "git@gitlab.com:g/p.git", "github-gitlab.example.com"},
		{"a remote naming neither forge", "", "https://code.example.com/o/r.git", "code.example.com"},
		{"a remote naming both forges", "", "git@github-gitlab.example.com:o/r.git", "github-gitlab.example.com"},
		{"neither an API URL nor a remote", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &issuex.RecordingTransport{}
			c, err := issuex.New(issuex.Config{APIURL: tc.apiURL, RemoteURL: tc.remoteURL, Transport: rec})
			if c != nil {
				t.Errorf("New() returned a client %T, want nil", c)
			}
			if !errors.Is(err, issuex.ErrAmbiguousForge) {
				t.Fatalf("New() error = %v, want ErrAmbiguousForge", err)
			}
			if tc.host != "" && !strings.Contains(err.Error(), tc.host) {
				t.Errorf("the error %q does not name the host %q", err, tc.host)
			}
			if n := rec.Count(); n != 0 {
				t.Errorf("the transport received %d requests, want 0", n)
			}
		})
	}
}
