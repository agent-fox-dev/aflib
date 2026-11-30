package issuex

import (
	"cmp"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
)

// Env is the forge configuration of the process environment: the five
// variables a command line configures its forges with, read once by
// ReadEnv. It is the one part of issuex that reads the environment or runs
// git; a Config it returns is explicit, and New reads nothing else.
type Env struct {
	githubAPIURL string
	githubToken  string
	ghToken      string
	gitlabAPIURL string
	gitlabToken  string
}

// EnvRequest is what Env.Config configures a client for.
type EnvRequest struct {
	// Repo is the repository the client works on. Its host, when it has
	// one, decides the forge.
	Repo Repo
	// Forge names the forge, a registered forge's name. It decides for a
	// repository without a host; with a host it must be the host's forge.
	Forge ForgeType
	// RemoteURL is the repository's git remote; its host decides the forge
	// before Repo's.
	RemoteURL string
	// Dir is the working tree whose origin remote decides the forge when
	// nothing else does. Empty means the process's working directory.
	Dir string
	// UserAgent is the User-Agent of the client's requests.
	UserAgent string
}

// ReadEnv reads GITHUB_API_URL, GITHUB_TOKEN, GH_TOKEN, GITLAB_API_URL and
// GITLAB_TOKEN, once.
func ReadEnv() Env {
	return Env{
		githubAPIURL: os.Getenv("GITHUB_API_URL"),
		githubToken:  os.Getenv("GITHUB_TOKEN"),
		ghToken:      os.Getenv("GH_TOKEN"),
		gitlabAPIURL: os.Getenv("GITLAB_API_URL"),
		gitlabToken:  os.Getenv("GITLAB_TOKEN"),
	}
}

// Config is the Config of the client req describes. The forge is, in order:
//
//   - the host of req.RemoteURL, else of req.Repo, when GITHUB_API_URL or
//     GITLAB_API_URL names it, else the one registered forge that recognises
//     it (GitHub and GitLab by github or gitlab in its name); a forge req
//     names must be that host's;
//   - for a repository without a host, the forge req names, else the
//     environment's when it configures one forge only (GITHUB_API_URL,
//     GITHUB_TOKEN or GH_TOKEN for GitHub; GITLAB_API_URL or GITLAB_TOKEN for
//     GitLab), else the host of the origin remote of req.Dir, read with
//     git -C <dir> remote get-url origin.
//
// The API URL is the forge's variable when it names the host, else the
// host's own API URL. The token is the environment's (GITHUB_TOKEN before
// GH_TOKEN) only for the host it is configured for: the host the variable
// names, or the public forge while the variable is unset; any other host
// gets no token. When nothing decides the forge, Config returns the zero
// Config and ErrAmbiguousForge, naming the host where there is one.
func (e Env) Config(req EnvRequest) (Config, error) {
	ft, apiURL, token, repo, err := e.resolve(req)
	if err != nil {
		return Config{}, err
	}
	return Config{
		Forge:     ft,
		APIURL:    apiURL,
		Token:     strings.TrimSpace(token),
		UserAgent: req.UserAgent,
		Repo:      repo,
		RemoteURL: req.RemoteURL,
	}, nil
}

// resolve decides the forge of req and its API URL and token.
func (e Env) resolve(req EnvRequest) (ForgeType, string, string, Repo, error) {
	repo := req.Repo
	host := normHost(repo.Host)
	if req.RemoteURL != "" {
		if r, ok := e.ParseRemote(req.RemoteURL); ok && e.classify(r.Host) != ForgeTypeUnknown {
			host = r.Host
			repo = repo.or(r)
		} else if h := extractHostFromRemote(req.RemoteURL); h != "" && e.classify(h) == ForgeTypeUnknown {
			return "", "", "", Repo{}, fmt.Errorf("%w: cannot tell which forge serves the remote host %q; set GITHUB_API_URL "+
				"or GITLAB_API_URL to its API URL", ErrAmbiguousForge, h)
		}
	}

	// A repository whose host is known decides the forge by that host, and
	// nothing else: a host that names neither forge is not sent a request
	// meant for whichever forge the environment happens to configure.
	if host != "" {
		ft := e.classify(host)
		if ft == ForgeTypeUnknown {
			return "", "", "", Repo{}, fmt.Errorf("%w: cannot tell which forge serves %q; set GITHUB_API_URL "+
				"or GITLAB_API_URL to its API URL", ErrAmbiguousForge, host)
		}
		if req.Forge != ForgeTypeUnknown && req.Forge != ft {
			return "", "", "", Repo{}, fmt.Errorf("%w: the forge %s was named, but %s is on %s", ErrAmbiguousForge, req.Forge, host, ft)
		}
		apiURL, token := e.endpoint(ft, host)
		return ft, apiURL, token, repo, nil
	}

	if req.Forge != ForgeTypeUnknown {
		apiURL, token := e.forgeEndpoint(req.Forge)
		return req.Forge, apiURL, token, repo, nil
	}

	ghEnv := e.githubAPIURL != "" || e.githubToken != "" || e.ghToken != ""
	glEnv := e.gitlabAPIURL != "" || e.gitlabToken != ""
	switch {
	case ghEnv && !glEnv:
		apiURL, token := e.forgeEndpoint(ForgeTypeGitHub)
		return ForgeTypeGitHub, apiURL, token, repo, nil
	case glEnv && !ghEnv:
		apiURL, token := e.forgeEndpoint(ForgeTypeGitLab)
		return ForgeTypeGitLab, apiURL, token, repo, nil
	}

	// The environment configures both forges or neither: the origin remote
	// of the working tree decides — of req.Dir, not of wherever the process
	// happens to run.
	origin, ok := e.DetectRepo(req.Dir)
	if !ok {
		return "", "", "", Repo{}, fmt.Errorf("%w: unable to detect forge from environment or git origin remote", ErrAmbiguousForge)
	}
	ft := e.classify(origin.Host)
	if ft == ForgeTypeUnknown {
		return "", "", "", Repo{}, fmt.Errorf("%w: ambiguous forge from git remote host %q", ErrAmbiguousForge, origin.Host)
	}
	apiURL, token := e.endpoint(ft, origin.Host)
	return ft, apiURL, token, repo, nil
}

// apiURL is the forge's API URL variable; another forge than GitHub and
// GitLab has none.
func (e Env) apiURL(ft ForgeType) string {
	switch ft {
	case ForgeTypeGitHub:
		return e.githubAPIURL
	case ForgeTypeGitLab:
		return e.gitlabAPIURL
	}
	return ""
}

// token is the forge's token: GITLAB_TOKEN, or GITHUB_TOKEN before GH_TOKEN.
// Another forge than GitHub and GitLab has none: a GitHub or GitLab
// credential never goes to another forge's API.
func (e Env) token(ft ForgeType) string {
	switch ft {
	case ForgeTypeGitHub:
		return cmp.Or(e.githubToken, e.ghToken)
	case ForgeTypeGitLab:
		return e.gitlabToken
	}
	return ""
}

// forgeEndpoint is the API URL and token of a forge whose web host is not
// known: its variable, else its public API, and its token.
func (e Env) forgeEndpoint(ft ForgeType) (string, string) {
	apiURL := strings.TrimRight(strings.TrimSpace(e.apiURL(ft)), "/")
	if apiURL == "" {
		apiURL = defaultAPIURL(ft, "")
	}
	return apiURL, e.token(ft)
}

// endpoint is the API URL and token of a forge whose web host is known. The
// environment's token goes only where the environment points it: to the host
// of the forge's API URL variable when that names this host, or to the public
// forge while the variable is unset. Any other host — a self-hosted instance
// the variable does not name, or the public forge while the variable names
// an enterprise one — gets its own API URL and no token: a credential must
// not leave for a host it was not configured for.
func (e Env) endpoint(ft ForgeType, host string) (string, string) {
	h := normHost(host)
	public := "github.com"
	if ft == ForgeTypeGitLab {
		public = "gitlab.com"
	}
	envURL := strings.TrimSpace(e.apiURL(ft))
	switch {
	case envURL != "" && apiURLNames(envURL, h):
		return strings.TrimRight(envURL, "/"), e.token(ft)
	case h == public && envURL == "":
		return defaultAPIURL(ft, h), e.token(ft)
	}
	return defaultAPIURL(ft, h), ""
}

// classify is the forge a web host belongs to: the one whose API URL
// variable names it, then the one registered forge that recognises it;
// Unknown otherwise, when both variables name it, and when more than one
// forge recognises it.
func (e Env) classify(host string) ForgeType {
	h := normHost(host)
	if h == "" {
		return ForgeTypeUnknown
	}
	gh := apiURLNames(e.githubAPIURL, h)
	gl := apiURLNames(e.gitlabAPIURL, h)
	switch {
	case gh && !gl:
		return ForgeTypeGitHub
	case gl && !gh:
		return ForgeTypeGitLab
	case gh && gl:
		return ForgeTypeUnknown
	}
	if f, ok := forgeOfHost(h); ok {
		return f.Name
	}
	return ForgeTypeUnknown
}

// forgeOf is the registration of the forge classify gives a web host. A host
// both API URL variables name is a forge's, though neither decides which: its
// URLs are read in the shape either forge writes, as its remotes are.
func (e Env) forgeOf(host string) (Forge, bool) {
	if h := normHost(host); apiURLNames(e.githubAPIURL, h) && apiURLNames(e.gitlabAPIURL, h) {
		return Forge{ParseIssueURL: func(u *url.URL) (IssueRef, bool) { return parseThreadURL(u, false) }}, true
	}
	ft := e.classify(host)
	if ft == ForgeTypeUnknown {
		return Forge{}, false
	}
	return registered(ft)
}

// supports reports whether host is a forge's: named by an API URL variable,
// or recognised by exactly one registered forge.
func (e Env) supports(host string) bool {
	h := normHost(host)
	return apiURLNames(e.githubAPIURL, h) || apiURLNames(e.gitlabAPIURL, h) || recognisedHost(h)
}

// ParseRemote is ParseRemote that also accepts a self-hosted host
// GITHUB_API_URL or GITLAB_API_URL names.
func (e Env) ParseRemote(remote string) (Repo, bool) {
	return parseRemote(remote, e.supports)
}

// ParseIssueURL is ParseIssueURL that also accepts a self-hosted host
// GITHUB_API_URL or GITLAB_API_URL names, in the shape of the forge the
// variable is: a host GITHUB_API_URL names takes GitHub's shape (owner/name,
// no merge requests).
func (e Env) ParseIssueURL(s string) (IssueRef, bool) {
	return parseIssueURL(s, e.forgeOf)
}

// DetectRepo runs git -C <dir> remote get-url origin and parses the origin
// remote with Env.ParseRemote. A directory that is not a git working tree,
// has no origin, or an origin on no forge, and a git that cannot be run, are
// (Repo{}, false). An empty dir is the process's working directory.
func (e Env) DetectRepo(dir string) (Repo, bool) {
	if dir == "" {
		dir = "."
	}
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return Repo{}, false
	}
	return e.ParseRemote(strings.TrimSpace(string(out)))
}
