package issuex

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Options configures client creation for Git forge operations.
type Options struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
	UserAgent  string
	NoOp       bool
	Repo       Repo
	RemoteURL  string
	// Dir is the working tree whose origin remote decides the forge when
	// nothing else does. Empty means the process's working directory.
	Dir string
	// withholdEnvToken is set by forge detection when the API base it chose
	// is not the host the environment's token is configured for: the client
	// then sends no token rather than another host's.
	withholdEnvToken bool
}

// Config is everything a client is built from. Nothing is read from the
// process environment: an empty field means its default, never a value
// found elsewhere.
type Config struct {
	// Forge names the forge, github or gitlab. Empty means the forge is told
	// from APIURL, then from the host of RemoteURL.
	Forge ForgeType
	// APIURL is the forge's API address: an absolute https or http URL with
	// a host and no userinfo, query or fragment. Empty means the forge's
	// default API URL for the host of Repo, else of RemoteURL.
	APIURL string
	// Token is the credential sent with every request. Empty means none.
	Token string
	// UserAgent is the User-Agent of every request; empty means agent-fox.
	UserAgent string
	// Transport sends every request; nil means http.DefaultTransport.
	Transport http.RoundTripper
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Wait waits d, returning the context's error if the context ends first;
	// nil means a timer that ends with the context.
	Wait func(ctx context.Context, d time.Duration) error
	// Timeout is the deadline of one request; zero means 30 seconds.
	Timeout time.Duration
	// MaxResponseBytes is the body limit of one answer; zero means 8 MiB.
	MaxResponseBytes int64
	// Repo is the repository a call that names none works on.
	Repo Repo
	// RemoteURL is the repository's git remote, whose host tells the forge
	// and the default API URL when nothing else does.
	RemoteURL string

	// httpClient is the client the Options constructors hand an adapter: the
	// caller's own, used as is, or their 30-second default. It bounds each
	// request itself, so no deadline is added to it. New never sets it.
	httpClient *http.Client
}

// defaultTimeout is the deadline of one request when the Config names none.
const defaultTimeout = 30 * time.Second

// withDefaults is cfg with every empty setting filled with its default. The
// forge must be decided: the default API URL is the forge's.
func (cfg Config) withDefaults() Config {
	if cfg.APIURL == "" {
		host := cmp.Or(normHost(cfg.Repo.Host), extractHostFromRemote(cfg.RemoteURL))
		cfg.APIURL = defaultAPIURL(cfg.Forge, host)
	}
	cfg.UserAgent = cmp.Or(strings.TrimSpace(cfg.UserAgent), defaultUserAgent)
	if cfg.Transport == nil {
		cfg.Transport = http.DefaultTransport
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Wait == nil {
		cfg.Wait = waitFor
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.MaxResponseBytes <= 0 {
		cfg.MaxResponseBytes = MaxResponseBodyBytes
	}
	return cfg
}

// connection is the client an adapter sends with and the deadline it puts on
// each request. The client of the Options constructors bounds its requests
// itself, as it always has.
func (cfg Config) connection(checkRedirect func(*http.Request, []*http.Request) error) (*http.Client, time.Duration) {
	if cfg.httpClient != nil {
		return cfg.httpClient, 0
	}
	return &http.Client{Transport: cfg.Transport, CheckRedirect: checkRedirect}, cfg.Timeout
}

// waitFor waits d, or until ctx ends, and then returns ctx's error.
func waitFor(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// checkAPIURL returns an API URL without its trailing slash, or
// ErrInvalidConfig when it is not an absolute https or http URL with a host,
// or carries userinfo, a query or a fragment.
func checkAPIURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", invalidAPIURL(raw, "is not a URL")
	}
	switch {
	case u.Scheme != "https" && u.Scheme != "http":
		return "", invalidAPIURL(raw, "is not an absolute https or http URL")
	case u.Hostname() == "":
		return "", invalidAPIURL(raw, "has no host")
	case u.User != nil:
		return "", invalidAPIURL(raw, "carries userinfo; give the credential as the token")
	case u.RawQuery != "" || u.ForceQuery:
		return "", invalidAPIURL(raw, "has a query")
	case u.Fragment != "" || strings.Contains(raw, "#"):
		return "", invalidAPIURL(raw, "has a fragment")
	}
	return strings.TrimRight(raw, "/"), nil
}

// invalidAPIURL is the ErrInvalidConfig of an API URL, which it names
// without its userinfo, so that no password is repeated.
func invalidAPIURL(raw, why string) error {
	return fmt.Errorf("%w: API URL %q %s", ErrInvalidConfig, withoutUserinfo(raw), why)
}

// withoutUserinfo is a URL with its userinfo removed. A URL that does not
// parse loses everything of its authority up to the last "@".
func withoutUserinfo(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		u.User = nil
		return u.String()
	}
	scheme, rest, found := strings.Cut(raw, "://")
	if !found {
		scheme, rest = "", raw
	}
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		rest = rest[i+1:]
	}
	if found {
		return scheme + "://" + rest
	}
	return rest
}

// optionsConfig is the Config the Options constructors build a forge's
// adapter from, as they always have: an empty BaseURL is the forge's API URL
// variable, else its public API, and an empty Token is the environment's,
// unless forge detection withheld it.
func optionsConfig(ft ForgeType, o Options) Config {
	envVar, publicAPI := "GITHUB_API_URL", githubPublicAPI
	if ft == ForgeTypeGitLab {
		envVar, publicAPI = "GITLAB_API_URL", gitlabPublicAPI
	}
	apiURL := strings.TrimRight(strings.TrimSpace(o.BaseURL), "/")
	if apiURL == "" {
		apiURL = strings.TrimRight(strings.TrimSpace(cmp.Or(os.Getenv(envVar), publicAPI)), "/")
	}
	token := strings.TrimSpace(o.Token)
	if token == "" && !o.withholdEnvToken {
		token = envToken(ft)
	}
	// A supplied client is used as is: its timeout, or the lack of one, is
	// the caller's choice. The default GitLab client does not carry
	// PRIVATE-TOKEN across a redirect to another host: it is a header of
	// GitLab's own, which Go does not strip there the way it strips
	// Authorization.
	hc := o.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: defaultTimeout}
		if ft == ForgeTypeGitLab {
			hc.CheckRedirect = dropTokenAcrossHosts
		}
	}
	return Config{
		Forge:      ft,
		APIURL:     apiURL,
		Token:      token,
		UserAgent:  o.UserAgent,
		Repo:       o.Repo,
		RemoteURL:  o.RemoteURL,
		httpClient: hc,
	}.withDefaults()
}
