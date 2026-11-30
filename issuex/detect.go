package issuex

import (
	"cmp"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
)

// ForgeType identifies a supported Git forge platform.
type ForgeType string

const (
	// ForgeTypeUnknown represents an unknown or unresolved forge type.
	ForgeTypeUnknown ForgeType = ""
	// ForgeTypeGitHub represents the GitHub platform.
	ForgeTypeGitHub ForgeType = "github"
	// ForgeTypeGitLab represents the GitLab platform.
	ForgeTypeGitLab ForgeType = "gitlab"
)

// The public forges' API addresses, and the user agent sent when the caller
// names none.
const (
	githubPublicAPI  = "https://api.github.com"
	gitlabPublicAPI  = "https://gitlab.com/api/v4"
	defaultUserAgent = "agent-fox"
)

var (
	adaptersMu sync.RWMutex
	adapters   = make(map[ForgeType]func(Config) (Client, error))
)

// RegisterAdapter registers a client factory function for a specific ForgeType.
// This allows provider packages (such as issuex_github or issuex_gitlab) to register their implementations.
// The factory receives the resolved Config: its forge decided and every empty
// setting filled with its default.
func RegisterAdapter(forge ForgeType, factory func(Config) (Client, error)) {
	adaptersMu.Lock()
	defer adaptersMu.Unlock()
	adapters[forge] = factory
}

// adapterFor is the factory registered for a forge. Every forge reaches its
// adapter through the registry, GitHub and GitLab (registered in init)
// included: a forge with no adapter is ErrUnsupportedForge.
func adapterFor(ft ForgeType) (func(Config) (Client, error), error) {
	adaptersMu.RLock()
	factory, ok := adapters[ft]
	adaptersMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %q has no registered adapter", ErrUnsupportedForge, string(ft))
	}
	return factory, nil
}

// tellForge is the forge cfg names, else the one its API URL names, else the
// one the host of its remote URL names. It reads no environment variable and
// runs no git. A URL or host that names both forges, or nothing that names
// one, is ErrAmbiguousForge: a forge is never chosen by order.
func tellForge(cfg Config) (ForgeType, error) {
	if cfg.Forge != ForgeTypeUnknown {
		return cfg.Forge, nil
	}
	var looked []string
	if cfg.APIURL != "" {
		if ft := forgeNamedIn(cfg.APIURL); ft != ForgeTypeUnknown {
			return ft, nil
		}
		if namesBothForges(cfg.APIURL) {
			return ForgeTypeUnknown, fmt.Errorf("%w: the API URL %q names both github and gitlab; name the forge", ErrAmbiguousForge, cfg.APIURL)
		}
		looked = append(looked, fmt.Sprintf("the API URL %q", cfg.APIURL))
	}
	if cfg.RemoteURL != "" {
		// The host only: a remote URL may carry a credential.
		host := extractHostFromRemote(cfg.RemoteURL)
		if ft := forgeNamedIn(host); ft != ForgeTypeUnknown {
			return ft, nil
		}
		if namesBothForges(host) {
			return ForgeTypeUnknown, fmt.Errorf("%w: the remote host %q names both github and gitlab; name the forge", ErrAmbiguousForge, host)
		}
		looked = append(looked, fmt.Sprintf("the remote host %q", host))
	}
	if len(looked) == 0 {
		return ForgeTypeUnknown, fmt.Errorf("%w: no forge named, and no API URL or remote URL to tell it from", ErrAmbiguousForge)
	}
	return ForgeTypeUnknown, fmt.Errorf("%w: cannot tell which forge serves %s; name the forge", ErrAmbiguousForge, strings.Join(looked, " or "))
}

// namesBothForges reports whether s contains both "github" and "gitlab",
// case-insensitively.
func namesBothForges(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "github") && strings.Contains(s, "gitlab")
}

// defaultAPIURL is the API URL of a forge's web host: the public forge's when
// the host is the public one or unknown, else the host's own API path.
func defaultAPIURL(ft ForgeType, host string) string {
	public, publicAPI, suffix := "github.com", githubPublicAPI, "/api/v3"
	if ft == ForgeTypeGitLab {
		public, publicAPI, suffix = "gitlab.com", gitlabPublicAPI, "/api/v4"
	}
	h := normHost(host)
	if h == "" || h == public {
		return publicAPI
	}
	return "https://" + h + suffix
}

// DetectForge resolves the ForgeType from explicit configuration,
// environment variables, or the local git origin remote.
func DetectForge(o Options) (ForgeType, error) {
	ft, _, err := detectForge(o)
	return ft, err
}

// detectForge resolves the ForgeType and effective Options from explicit configuration,
// environment variables, or local git origin remote.
func detectForge(o Options) (ForgeType, Options, error) {
	opts := o
	opts.BaseURL = strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")

	if opts.BaseURL != "" {
		if ft := forgeNamedIn(opts.BaseURL); ft != ForgeTypeUnknown {
			return ft, opts, nil
		}
		// A base URL that names neither forge (a test server, a GHE custom
		// domain) defers to the remote's or the repository's host; one that
		// names both is ambiguous outright.
		u := strings.ToLower(opts.BaseURL)
		if !strings.Contains(u, "github") || !strings.Contains(u, "gitlab") {
			if repo, ok := ParseRemote(opts.RemoteURL); ok {
				if ft := forgeNamedIn(repo.Host); ft != ForgeTypeUnknown {
					opts.Repo = opts.Repo.or(repo)
					return ft, opts, nil
				}
			}
			if opts.Repo.Valid() {
				if ft := forgeNamedIn(opts.Repo.Host); ft != ForgeTypeUnknown {
					return ft, opts, nil
				}
			}
		}
		return ForgeTypeUnknown, opts, fmt.Errorf("%w: cannot determine forge from base URL %q", ErrAmbiguousForge, opts.BaseURL)
	}

	if opts.RemoteURL != "" {
		if repo, ok := ParseRemote(opts.RemoteURL); ok {
			if ft := classifyHost(repo.Host); ft != ForgeTypeUnknown {
				opts = hostEndpoint(ft, repo.Host, opts)
				opts.Repo = opts.Repo.or(repo)
				return ft, opts, nil
			}
		} else if host := extractHostFromRemote(opts.RemoteURL); host != "" && classifyHost(host) == ForgeTypeUnknown {
			return ForgeTypeUnknown, opts, fmt.Errorf("%w: ambiguous forge from remote URL host %q", ErrAmbiguousForge, host)
		}
	}

	// A repository whose host is known decides the forge by that host, and
	// nothing else: a host that names neither forge is not sent a request
	// meant for whichever forge the environment happens to configure.
	if opts.Repo.Host != "" {
		ft := classifyHost(opts.Repo.Host)
		if ft == ForgeTypeUnknown {
			return ForgeTypeUnknown, opts, fmt.Errorf("%w: cannot tell which forge serves %q; set GITHUB_API_URL "+
				"or GITLAB_API_URL to its API URL", ErrAmbiguousForge, opts.Repo.Host)
		}
		return ft, hostEndpoint(ft, opts.Repo.Host, opts), nil
	}

	ghEnv := os.Getenv("GITHUB_API_URL") != "" || os.Getenv("GITHUB_TOKEN") != "" || os.Getenv("GH_TOKEN") != ""
	glEnv := os.Getenv("GITLAB_API_URL") != "" || os.Getenv("GITLAB_TOKEN") != ""

	if ghEnv && !glEnv {
		opts.BaseURL = cmp.Or(opts.BaseURL, os.Getenv("GITHUB_API_URL"), githubPublicAPI)
		opts.Token = cmp.Or(opts.Token, envToken(ForgeTypeGitHub))
		return ForgeTypeGitHub, opts, nil
	}

	if glEnv && !ghEnv {
		opts.BaseURL = cmp.Or(opts.BaseURL, os.Getenv("GITLAB_API_URL"), gitlabPublicAPI)
		opts.Token = cmp.Or(opts.Token, envToken(ForgeTypeGitLab))
		return ForgeTypeGitLab, opts, nil
	}

	// Environment variables are either both present or both absent: the
	// origin remote of the working tree decides — of opts.Dir (--dir), not
	// of wherever the process happens to run.
	dir := opts.Dir
	if dir == "" {
		dir = "."
	}
	repo, ok := DetectRepo(dir)
	if !ok {
		return ForgeTypeUnknown, opts, fmt.Errorf("%w: unable to detect forge from environment or git origin remote", ErrAmbiguousForge)
	}
	ft := classifyHost(repo.Host)
	if ft == ForgeTypeUnknown {
		return ForgeTypeUnknown, opts, fmt.Errorf("%w: ambiguous forge from git remote host %q", ErrAmbiguousForge, repo.Host)
	}
	return ft, hostEndpoint(ft, repo.Host, opts), nil
}

// normHost is a host name compared case-insensitively and without "www.".
func normHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if i := strings.IndexByte(h, ':'); i >= 0 {
		h = h[:i]
	}
	return strings.TrimPrefix(h, "www.")
}

// apiURLNames reports whether apiURL is the API of the web host host: the
// same host, or api.<host> (api.github.com for github.com).
func apiURLNames(apiURL, host string) bool {
	if strings.TrimSpace(apiURL) == "" {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(apiURL))
	if err != nil || u.Hostname() == "" {
		return false
	}
	uh := normHost(u.Hostname())
	return uh == host || uh == "api."+host
}

// classifyHost is the forge a web host belongs to. A configured
// GITHUB_API_URL or GITLAB_API_URL that names the host decides first; then
// the host's own name ("github" or "gitlab" in it). Unknown otherwise.
func classifyHost(host string) ForgeType {
	h := normHost(host)
	if h == "" {
		return ForgeTypeUnknown
	}
	gh := apiURLNames(os.Getenv("GITHUB_API_URL"), h)
	gl := apiURLNames(os.Getenv("GITLAB_API_URL"), h)
	switch {
	case gh && !gl:
		return ForgeTypeGitHub
	case gl && !gh:
		return ForgeTypeGitLab
	case gh && gl:
		return ForgeTypeUnknown
	}
	return forgeNamedIn(h)
}

// forgeNamedIn is the forge whose name ("github" or "gitlab") s contains,
// case-insensitively; Unknown when it names both or neither.
func forgeNamedIn(s string) ForgeType {
	s = strings.ToLower(s)
	hasGH, hasGL := strings.Contains(s, "github"), strings.Contains(s, "gitlab")
	switch {
	case hasGH && !hasGL:
		return ForgeTypeGitHub
	case hasGL && !hasGH:
		return ForgeTypeGitLab
	}
	return ForgeTypeUnknown
}

// envToken is the forge's token from the environment.
func envToken(ft ForgeType) string {
	if ft == ForgeTypeGitLab {
		return os.Getenv("GITLAB_TOKEN")
	}
	if tok := os.Getenv("GITHUB_TOKEN"); tok != "" {
		return tok
	}
	return os.Getenv("GH_TOKEN")
}

// hostEndpoint fills in the API base and the token for a forge whose web host
// is known. The environment's token goes only where the environment points
// it: to the host of GITHUB_API_URL / GITLAB_API_URL when that names this
// host, or to the public forge when no API URL is configured. Any other host
// — a self-hosted instance with no API URL configured, or the public forge
// while the API URL names an enterprise one — gets its own API address and no
// token: a credential must not leave for a host it was not configured for.
// An explicit BaseURL is the caller's choice and is left alone.
func hostEndpoint(ft ForgeType, host string, opts Options) Options {
	if opts.BaseURL != "" {
		return opts
	}
	h := normHost(host)
	envVar, public, publicAPI, suffix := "GITHUB_API_URL", "github.com", githubPublicAPI, "/api/v3"
	if ft == ForgeTypeGitLab {
		envVar, public, publicAPI, suffix = "GITLAB_API_URL", "gitlab.com", gitlabPublicAPI, "/api/v4"
	}
	envURL := strings.TrimSpace(os.Getenv(envVar))
	withhold := false
	switch {
	case envURL != "" && apiURLNames(envURL, h):
		opts.BaseURL = strings.TrimRight(envURL, "/")
	case h == public:
		opts.BaseURL = publicAPI
		withhold = envURL != "" && !apiURLNames(envURL, public)
	default:
		opts.BaseURL = "https://" + h + suffix
		withhold = true
	}
	if opts.Token == "" {
		if withhold {
			opts.withholdEnvToken = true
		} else {
			opts.Token = envToken(ft)
		}
	}
	return opts
}

// extractHostFromRemote is the normalised host of a remote URL of any
// scheme, or of SCP-like syntax; "" when it has none.
func extractHostFromRemote(remote string) string {
	if _, host, _, ok := splitRemote(remote); ok {
		return normHost(host)
	}
	return ""
}
