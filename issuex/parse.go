package issuex

import (
	"net/url"
	"strconv"
	"strings"
)

// ParseRepo parses a slash-delimited repository path (e.g. "owner/repo" or "group/subgroup/project") into a Repo.
// The last segment is assigned to Name, and all preceding segments joined by slash are assigned to Owner.
// Returns (Repo{}, false) if the input is empty or lacks slash-delimited segments.
func ParseRepo(s string) (Repo, bool) {
	s = strings.TrimSpace(s)
	if s == "" || !strings.Contains(s, "/") {
		return Repo{}, false
	}
	parts := strings.Split(s, "/")
	for _, p := range parts {
		if p == "" {
			return Repo{}, false
		}
	}
	name := strings.TrimSuffix(parts[len(parts)-1], ".git")
	if name == "" {
		return Repo{}, false
	}
	owner := strings.Join(parts[:len(parts)-1], "/")
	return Repo{Owner: owner, Name: name}, true
}

// namesAForge reports whether a host's name holds github or gitlab, which is
// how ParseRemote and ParseIssueURL recognise a forge's host: they read no
// environment variable, so a self-hosted host named only by an API URL
// variable is Env's to recognise.
func namesAForge(host string) bool {
	h := normHost(host)
	return strings.Contains(h, "github") || strings.Contains(h, "gitlab")
}

// splitRemote splits a remote URL into its lower-cased scheme, its host and
// its path. SCP-like syntax ([user@]host:path) has no scheme.
func splitRemote(remote string) (scheme, host, path string, ok bool) {
	s := strings.TrimSpace(remote)
	switch {
	case strings.Contains(s, "://"):
		u, err := url.Parse(s)
		if err != nil {
			return "", "", "", false
		}
		return strings.ToLower(u.Scheme), u.Hostname(), u.Path, true
	case strings.Contains(s, ":"):
		userHost, repoPath, _ := strings.Cut(s, ":")
		if at := strings.Index(userHost, "@"); at >= 0 {
			userHost = userHost[at+1:]
		}
		return "", userHost, repoPath, true
	}
	return "", "", "", false
}

// ParseRemote parses git remote URLs across HTTPS, SSH, and SCP-style syntax into a Repo, on a host
// whose name holds github or gitlab; Env.ParseRemote also accepts a host an API URL variable names.
// It supports multi-segment owner paths (e.g. for GitLab) and strips the .git suffix.
// Returns (Repo{}, false) for invalid remote URLs, missing hosts, or unsupported formats.
func ParseRemote(remote string) (Repo, bool) {
	return parseRemote(remote, namesAForge)
}

// parseRemote is ParseRemote on the hosts supported accepts.
func parseRemote(remote string, supported func(host string) bool) (Repo, bool) {
	scheme, host, path, ok := splitRemote(remote)
	if !ok {
		return Repo{}, false
	}
	switch scheme {
	case "", "https", "http", "ssh", "git":
	default:
		return Repo{}, false
	}

	host = normHost(host)
	if host == "" || !supported(host) {
		return Repo{}, false
	}

	path = strings.TrimSuffix(path, ".git")
	path = strings.Trim(path, "/")
	if path == "" {
		return Repo{}, false
	}

	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return Repo{}, false
	}
	for _, p := range parts {
		if p == "" {
			return Repo{}, false
		}
	}

	name := parts[len(parts)-1]
	owner := strings.Join(parts[:len(parts)-1], "/")

	return Repo{
		Host:  host,
		Owner: owner,
		Name:  name,
	}, true
}

const (
	threadIssue = 1
	threadPR    = 2
)

// threadWords are the path words that name an issue or a pull/merge request.
var threadWords = map[string]int{
	"issues": threadIssue, "issue": threadIssue,
	"pull": threadPR, "pulls": threadPR, "merge_requests": threadPR, "merge_request": threadPR,
}

// threadSubPages are the tabs of a pull or merge request a URL may point at.
var threadSubPages = map[string]bool{
	"files": true, "commits": true, "checks": true, "diffs": true, "changes": true, "pipelines": true,
}

func isNumber(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n > 0
}

// ParseIssueURL parses GitHub web issue/PR URLs and GitLab web issue/MR URLs into an IssueRef, on a
// host whose name holds github or gitlab; Env.ParseIssueURL also accepts a host an API URL variable names.
// Returns (IssueRef{}, false) if the input is malformed, non-numeric, or a non-issue path.
func ParseIssueURL(s string) (IssueRef, bool) {
	return parseIssueURL(s, namesAForge, forgeNamedIn)
}

// parseIssueURL is ParseIssueURL on the hosts supported accepts, classify
// telling which of them are GitHub's.
func parseIssueURL(s string, supported func(host string) bool, classify func(host string) ForgeType) (IssueRef, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return IssueRef{}, false
	}

	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return IssueRef{}, false
	}

	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	if host == "" || !supported(host) {
		return IssueRef{}, false
	}

	path := strings.Trim(u.Path, "/")
	if path == "" {
		return IssueRef{}, false
	}

	// GitLab writes /group/sub/proj/-/issues/123; GitHub, and GitLab's
	// legacy form, /owner/repo/issues/123. Either may continue with a
	// sub-page of the thread (/pull/42/files, /-/merge_requests/5/diffs).
	segs := strings.Split(path, "/")
	repoSegs, action := segs, []string(nil)
	if idx := strings.Index(path, "/-/"); idx >= 0 {
		repoSegs = strings.Split(path[:idx], "/")
		action = strings.Split(path[idx+3:], "/")
	} else {
		for k := 2; k+1 < len(segs); k++ {
			if threadWords[segs[k]] != 0 && isNumber(segs[k+1]) {
				repoSegs, action = segs[:k], segs[k:]
				break
			}
		}
	}
	if len(repoSegs) < 2 || len(action) < 2 || len(action) > 3 {
		return IssueRef{}, false
	}
	for _, p := range repoSegs {
		if p == "" {
			return IssueRef{}, false
		}
	}
	kind := threadWords[action[0]]
	if kind == 0 || !isNumber(action[1]) {
		return IssueRef{}, false
	}
	isPR := kind == threadPR
	if len(action) == 3 && (!isPR || !threadSubPages[action[2]]) {
		return IssueRef{}, false
	}
	// A GitHub repository is owner/name, and GitHub has no merge requests.
	if classify(host) == ForgeTypeGitHub && (len(repoSegs) != 2 || strings.HasPrefix(action[0], "merge_request")) {
		return IssueRef{}, false
	}
	num, err := strconv.Atoi(action[1])
	if err != nil || num <= 0 {
		return IssueRef{}, false
	}
	return IssueRef{
		Repo: Repo{
			Host:  host,
			Owner: strings.Join(repoSegs[:len(repoSegs)-1], "/"),
			Name:  repoSegs[len(repoSegs)-1],
		},
		Number:        num,
		IsPullRequest: isPR,
	}, true
}
