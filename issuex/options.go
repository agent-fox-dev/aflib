package issuex

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Config is everything a client is built from. Nothing is read from the
// process environment: an empty field means its default, never a value
// found elsewhere.
type Config struct {
	// Forge names the forge: a registered forge's name, such as github or
	// gitlab. Empty means the forge is told from APIURL, then from the host
	// of RemoteURL, by the registered forges' rules.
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
	// Now is the clock a rate limit's reset instant is read against; nil
	// means time.Now.
	Now func() time.Time
	// Wait waits d, returning the context's error if the context ends first;
	// nil means a timer that ends with the context.
	Wait func(ctx context.Context, d time.Duration) error
	// Timeout is the one deadline of a request's whole answer, connecting,
	// reading the body, a rate-limit wait and its retry included; zero means
	// 30 seconds.
	Timeout time.Duration
	// MaxResponseBytes is the body limit of one answer; zero means 8 MiB.
	MaxResponseBytes int64
	// Repo is the repository a call that names none works on.
	Repo Repo
	// RemoteURL is the repository's git remote, whose host tells the forge
	// and the default API URL when nothing else does.
	RemoteURL string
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
// each request: one client per issuex client, around the configured
// transport, following redirects on the request's own origin only, the same
// for every forge.
func (cfg Config) connection() (*http.Client, time.Duration) {
	return &http.Client{Transport: cfg.Transport, CheckRedirect: sameOriginRedirects}, cfg.Timeout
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
// without its userinfo, query and fragment: each may hold a credential, and
// an error message must not repeat one.
func invalidAPIURL(raw, why string) error {
	return fmt.Errorf("%w: API URL %q %s", ErrInvalidConfig, withoutSecrets(raw), why)
}

// withoutSecrets is a URL with its userinfo, query and fragment removed. A
// URL that does not parse loses everything of its authority up to the last
// "@" and everything from its first "?" or "#".
func withoutSecrets(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		u.User = nil
		u.RawQuery, u.ForceQuery = "", false
		u.Fragment, u.RawFragment = "", ""
		return u.String()
	}
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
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
