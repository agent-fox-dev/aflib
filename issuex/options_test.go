package issuex_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/agent-fox-dev/aflib/issuex"
)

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
		{"a query carrying a secret", "https://github.example.com/api/v3?private_token=s3cr3t"},
		{"a fragment carrying a secret", "https://github.example.com/api/v3#s3cr3t"},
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
			if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "s3cr3t") {
				t.Errorf("the error %q carries a secret of the URL", err)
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

// setForgeEnv clears the five forge variables and sets those env names.
func setForgeEnv(t *testing.T, env map[string]string) {
	t.Helper()
	issuex.ClearForgeEnv(t)
	for k, v := range env {
		t.Setenv(k, v)
	}
}

func TestReadEnv_ConfiguresTheForgeTheEnvironmentNames(t *testing.T) {
	for _, tc := range []struct {
		name          string
		env           map[string]string
		host          string
		forge         issuex.ForgeType
		apiURL, token string
		// header carries the token; prefix starts the URL of the request.
		header, value, prefix string
	}{
		{"github.com and GITHUB_TOKEN", map[string]string{"GITHUB_TOKEN": "a"}, "github.com",
			issuex.ForgeTypeGitHub, "https://api.github.com", "a", "Authorization", "Bearer a", "https://api.github.com/repos/"},
		{"GH_TOKEN when GITHUB_TOKEN is empty", map[string]string{"GITHUB_TOKEN": "", "GH_TOKEN": "b"}, "github.com",
			issuex.ForgeTypeGitHub, "https://api.github.com", "b", "Authorization", "Bearer b", "https://api.github.com/repos/"},
		{"GITHUB_TOKEN before GH_TOKEN", map[string]string{"GITHUB_TOKEN": "a", "GH_TOKEN": "b"}, "github.com",
			issuex.ForgeTypeGitHub, "https://api.github.com", "a", "Authorization", "Bearer a", "https://api.github.com/repos/"},
		{"a host GITHUB_API_URL names", map[string]string{"GITHUB_API_URL": "https://ghe.example.com/api/v3", "GITHUB_TOKEN": "a"}, "ghe.example.com",
			issuex.ForgeTypeGitHub, "https://ghe.example.com/api/v3", "a", "Authorization", "Bearer a", "https://ghe.example.com/api/v3/repos/"},
		{"a host GITHUB_API_URL names with a trailing slash", map[string]string{"GITHUB_API_URL": "https://ghe.example.com/api/v3/", "GITHUB_TOKEN": "a"}, "ghe.example.com",
			issuex.ForgeTypeGitHub, "https://ghe.example.com/api/v3", "a", "Authorization", "Bearer a", "https://ghe.example.com/api/v3/repos/"},
		{"a host GITLAB_API_URL names", map[string]string{"GITLAB_API_URL": "https://git.example.com", "GITLAB_TOKEN": "c"}, "git.example.com",
			issuex.ForgeTypeGitLab, "https://git.example.com", "c", "PRIVATE-TOKEN", "c", "https://git.example.com/api/v4/projects/"},
		{"gitlab.com and GITLAB_TOKEN", map[string]string{"GITLAB_TOKEN": "c"}, "gitlab.com",
			issuex.ForgeTypeGitLab, "https://gitlab.com/api/v4", "c", "PRIVATE-TOKEN", "c", "https://gitlab.com/api/v4/projects/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setForgeEnv(t, tc.env)
			repo := issuex.Repo{Owner: "o", Name: "r", Host: tc.host}
			cfg, err := issuex.ReadEnv().Config(issuex.EnvRequest{Repo: repo, UserAgent: "issue/1"})
			if err != nil {
				t.Fatalf("ReadEnv().Config: %v", err)
			}
			if cfg.Forge != tc.forge || cfg.APIURL != tc.apiURL || cfg.Token != tc.token {
				t.Errorf("Config = forge %q, API URL %q, token %q; want %q, %q, %q",
					cfg.Forge, cfg.APIURL, cfg.Token, tc.forge, tc.apiURL, tc.token)
			}
			if cfg.UserAgent != "issue/1" || cfg.Repo != repo {
				t.Errorf("Config = user agent %q, repo %+v; want the request's", cfg.UserAgent, cfg.Repo)
			}

			rec := &issuex.RecordingTransport{}
			cfg.Transport = rec
			c, err := issuex.New(cfg)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if _, err := c.GetRepository(context.Background(), repo); err != nil {
				t.Fatalf("GetRepository: %v", err)
			}
			req := rec.Last()
			if req == nil {
				t.Fatal("the transport received no request")
			}
			if got := req.URL.String(); !strings.HasPrefix(got, tc.prefix) {
				t.Errorf("request URL %q, want the prefix %q", got, tc.prefix)
			}
			if got := req.Header.Get(tc.header); got != tc.value {
				t.Errorf("%s = %q, want %q", tc.header, got, tc.value)
			}
		})
	}
}

func TestReadEnv_DecidesTheForgeOfARepositoryWithoutAHost(t *testing.T) {
	both := map[string]string{"GITHUB_TOKEN": "gh", "GITLAB_TOKEN": "gl"}
	for _, tc := range []struct {
		name          string
		env           map[string]string
		origin        string
		forge         issuex.ForgeType
		want          issuex.ForgeType
		apiURL, token string
	}{
		{"only GITHUB_TOKEN", map[string]string{"GITHUB_TOKEN": "gh"}, "", "",
			issuex.ForgeTypeGitHub, "https://api.github.com", "gh"},
		{"only GH_TOKEN", map[string]string{"GH_TOKEN": "gh"}, "", "",
			issuex.ForgeTypeGitHub, "https://api.github.com", "gh"},
		{"only GITHUB_API_URL and its token", map[string]string{"GITHUB_API_URL": "https://ghe.example.com/api/v3/", "GITHUB_TOKEN": "gh"}, "", "",
			issuex.ForgeTypeGitHub, "https://ghe.example.com/api/v3", "gh"},
		{"only GITLAB_TOKEN", map[string]string{"GITLAB_TOKEN": "gl"}, "", "",
			issuex.ForgeTypeGitLab, "https://gitlab.com/api/v4", "gl"},
		{"only GITLAB_API_URL and its token", map[string]string{"GITLAB_API_URL": "https://gl.corp/api/v4/", "GITLAB_TOKEN": "gl"}, "", "",
			issuex.ForgeTypeGitLab, "https://gl.corp/api/v4", "gl"},
		{"both tokens and an origin on gitlab.com", both, "git@gitlab.com:g/p.git", "",
			issuex.ForgeTypeGitLab, "https://gitlab.com/api/v4", "gl"},
		{"both tokens and an origin on github.com", both, "git@github.com:team/project.git", "",
			issuex.ForgeTypeGitHub, "https://api.github.com", "gh"},
		{"no variable and an origin on github.com", nil, "https://github.com/o/r.git", "",
			issuex.ForgeTypeGitHub, "https://api.github.com", ""},
		{"no variable and an origin on gitlab.com", nil, "git@gitlab.com:team/project.git", "",
			issuex.ForgeTypeGitLab, "https://gitlab.com/api/v4", ""},
		{"both tokens and the forge gitlab named", both, "", issuex.ForgeTypeGitLab,
			issuex.ForgeTypeGitLab, "https://gitlab.com/api/v4", "gl"},
		{"both tokens and the forge github named", both, "", issuex.ForgeTypeGitHub,
			issuex.ForgeTypeGitHub, "https://api.github.com", "gh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.origin != "" {
				dir = issuex.GitRepo(t, tc.origin)
			}
			setForgeEnv(t, tc.env)
			cfg, err := issuex.ReadEnv().Config(issuex.EnvRequest{Repo: issuex.Repo{Owner: "o", Name: "r"}, Dir: dir, Forge: tc.forge})
			if err != nil {
				t.Fatalf("ReadEnv().Config: %v", err)
			}
			if cfg.Forge != tc.want || cfg.APIURL != tc.apiURL || cfg.Token != tc.token {
				t.Errorf("Config = forge %q, API URL %q, token %q; want %q, %q, %q",
					cfg.Forge, cfg.APIURL, cfg.Token, tc.want, tc.apiURL, tc.token)
			}
		})
	}
}

func TestReadEnv_RefusesWhenNothingDecidesTheForge(t *testing.T) {
	both := map[string]string{"GITHUB_TOKEN": "gh", "GITLAB_TOKEN": "gl"}
	for _, tc := range []struct {
		name      string
		env       map[string]string
		req       issuex.EnvRequest
		origin    string
		emptyPATH bool
		host      string
	}{
		{name: "a host whose name names no forge, no variable",
			req: issuex.EnvRequest{Repo: issuex.Repo{Owner: "o", Name: "r", Host: "code.example.com"}}, host: "code.example.com"},
		{name: "a host whose name names no forge, both tokens", env: both,
			req: issuex.EnvRequest{Repo: issuex.Repo{Owner: "o", Name: "r", Host: "code.example.com"}}, host: "code.example.com"},
		{name: "a remote URL on a host nothing names", env: both,
			req: issuex.EnvRequest{Repo: issuex.Repo{Owner: "corp", Name: "app"}, RemoteURL: "https://code.example.com/corp/app.git"}, host: "code.example.com"},
		{name: "no host, no variable and no git working tree",
			req: issuex.EnvRequest{Repo: issuex.Repo{Owner: "o", Name: "r"}}},
		{name: "no host, both tokens and an origin on a host nothing names", env: both,
			req: issuex.EnvRequest{Repo: issuex.Repo{Owner: "o", Name: "r"}}, origin: "https://code.example.com/o/r.git"},
		{name: "no host, both tokens and no git to run", env: both,
			req: issuex.EnvRequest{Repo: issuex.Repo{Owner: "o", Name: "r"}}, origin: "git@github.com:o/r.git", emptyPATH: true},
		{name: "a named forge the host is not on", env: both,
			req: issuex.EnvRequest{Repo: issuex.Repo{Owner: "o", Name: "r", Host: "github.com"}, Forge: issuex.ForgeTypeGitLab}, host: "github.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.Dir = t.TempDir()
			if tc.origin != "" {
				tc.req.Dir = issuex.GitRepo(t, tc.origin)
			}
			setForgeEnv(t, tc.env)
			if tc.emptyPATH {
				t.Setenv("PATH", t.TempDir())
			}
			cfg, err := issuex.ReadEnv().Config(tc.req)
			if !reflect.DeepEqual(cfg, issuex.Config{}) {
				t.Errorf("Config = %+v, want the zero Config", cfg)
			}
			if !errors.Is(err, issuex.ErrAmbiguousForge) {
				t.Fatalf("error = %v, want ErrAmbiguousForge", err)
			}
			if tc.host != "" && !strings.Contains(err.Error(), tc.host) {
				t.Errorf("the error %q does not name the host %q", err, tc.host)
			}
		})
	}
}
