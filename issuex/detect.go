package issuex

import (
	"fmt"
	"net/url"
	"strings"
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

// defaultUserAgent is the user agent sent when the caller names none.
const defaultUserAgent = "agent-fox"

// tellForge is the forge cfg names, else the one registered forge that
// recognises its API URL, else the one that recognises the host of its remote
// URL. It reads no environment variable and runs no git. An API URL or host
// more than one forge recognises, or nothing any forge recognises, is
// ErrAmbiguousForge: a forge is never chosen by the order of registration,
// and an ambiguous API URL is not settled by the remote.
func tellForge(cfg Config) (ForgeType, error) {
	if cfg.Forge != ForgeTypeUnknown {
		return cfg.Forge, nil
	}
	var looked []string
	if cfg.APIURL != "" {
		switch fs := recognising(cfg.APIURL, apiURLRule); len(fs) {
		case 0:
			looked = append(looked, fmt.Sprintf("the API URL %q", cfg.APIURL))
		case 1:
			return fs[0].Name, nil
		default:
			return ForgeTypeUnknown, fmt.Errorf("%w: the API URL %q is recognised by %s; name the forge", ErrAmbiguousForge, cfg.APIURL, forgeNames(fs))
		}
	}
	if cfg.RemoteURL != "" {
		// The host only: a remote URL may carry a credential.
		host := extractHostFromRemote(cfg.RemoteURL)
		var fs []Forge
		if host != "" {
			fs = recognising(host, hostRule)
		}
		switch len(fs) {
		case 0:
			looked = append(looked, fmt.Sprintf("the remote host %q", host))
		case 1:
			return fs[0].Name, nil
		default:
			return ForgeTypeUnknown, fmt.Errorf("%w: the remote host %q is recognised by %s; name the forge", ErrAmbiguousForge, host, forgeNames(fs))
		}
	}
	if len(looked) == 0 {
		return ForgeTypeUnknown, fmt.Errorf("%w: no forge named, and no API URL or remote URL to tell it from", ErrAmbiguousForge)
	}
	return ForgeTypeUnknown, fmt.Errorf("%w: cannot tell which forge serves %s; name the forge", ErrAmbiguousForge, strings.Join(looked, " or "))
}

// defaultAPIURL is the API URL the registration of the forge ft gives for a
// web host; "" when no forge of that name is registered or its registration
// gives none.
func defaultAPIURL(ft ForgeType, host string) string {
	f, ok := registered(ft)
	if !ok || f.DefaultAPIURL == nil {
		return ""
	}
	return f.DefaultAPIURL(normHost(host))
}

// holds reports whether s contains word, case-insensitively: how GitHub and
// GitLab recognise their hosts and API URLs, by their name in them.
func holds(s, word string) bool {
	return strings.Contains(strings.ToLower(s), word)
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

// extractHostFromRemote is the normalised host of a remote URL of any
// scheme, or of SCP-like syntax; "" when it has none.
func extractHostFromRemote(remote string) string {
	if _, host, _, ok := splitRemote(remote); ok {
		return normHost(host)
	}
	return ""
}
