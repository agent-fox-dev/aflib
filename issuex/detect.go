package issuex

import (
	"fmt"
	"net/url"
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

// extractHostFromRemote is the normalised host of a remote URL of any
// scheme, or of SCP-like syntax; "" when it has none.
func extractHostFromRemote(remote string) string {
	if _, host, _, ok := splitRemote(remote); ok {
		return normHost(host)
	}
	return ""
}
