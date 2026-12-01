package issuex

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

var _ Client = (*gitlabClient)(nil)

type gitlabClient struct {
	baseURL    string
	token      string
	userAgent  string
	httpClient *http.Client
	repo       Repo
	// timeout is the deadline of one request.
	timeout time.Duration
	// maxBody is the body limit of one answer.
	maxBody int64
	now     func() time.Time
	wait    func(context.Context, time.Duration) error
}

// gitlabForge is GitLab's registration: GitLab takes assignees by id, not
// by name.
// A host or an API URL with gitlab in its name is GitLab's.
func gitlabForge() Forge {
	return Forge{
		Name:             ForgeTypeGitLab,
		RecognisesHost:   func(host string) bool { return holds(host, "gitlab") },
		RecognisesAPIURL: func(apiURL string) bool { return holds(apiURL, "gitlab") },
		DefaultAPIURL:    gitlabDefaultAPIURL,
		MaxBodyLength:    GitLabMaxBodyLength,
		AssigneesByName:  false,
		Operations:       allOperations(),
		IssueURL:         gitlabIssueURL,
		ParseIssueURL:    func(u *url.URL) (IssueRef, bool) { return parseThreadURL(u, false) },
		New:              newGitLabClient,
		Webhook:          gitlabWebhook(),
	}
}

// gitlabPublicAPI is the API URL of gitlab.com.
const gitlabPublicAPI = "https://gitlab.com/api/v4"

// gitlabDefaultAPIURL is /api/v4 of the host, gitlab.com's when there is
// none.
func gitlabDefaultAPIURL(host string) string {
	if host == "" || host == "gitlab.com" {
		return gitlabPublicAPI
	}
	return "https://" + host + "/api/v4"
}

// gitlabIssueURL is GitLab's web URL of an issue (/-/issues/N) or a merge
// request (/-/merge_requests/N); the owner may be a nested group.
func gitlabIssueURL(ref IssueRef) string {
	kind := "issues"
	if ref.IsPullRequest {
		kind = "merge_requests"
	}
	return fmt.Sprintf("https://%s/%s/-/%s/%d", ref.Repo.Host, ref.Repo.String(), kind, ref.Number)
}

// newGitLabClient is the GitLab adapter of a resolved Config, which it takes
// as it is: nothing is read from the environment here. An API URL that lacks
// /api/v4 gets it, whatever its source.
func newGitLabClient(cfg Config) (Client, error) {
	baseURL := strings.TrimRight(cfg.APIURL, "/")
	if !strings.HasSuffix(baseURL, "/api/v4") {
		baseURL += "/api/v4"
	}
	hc, timeout := cfg.connection()
	return &gitlabClient{
		baseURL:    baseURL,
		token:      cfg.Token,
		userAgent:  cfg.UserAgent,
		httpClient: hc,
		repo:       cfg.Repo,
		timeout:    timeout,
		maxBody:    cfg.MaxResponseBytes,
		now:        cfg.Now,
		wait:       cfg.Wait,
	}, nil
}

func (c *gitlabClient) Authenticated() bool {
	return c != nil && c.token != ""
}

func (c *gitlabClient) Close() error {
	if c != nil && c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
	return nil
}

func (c *gitlabClient) do(ctx context.Context, method, path string, reqBody, respTarget any) error {
	_, err := c.doWithResponse(ctx, method, path, reqBody, respTarget)
	return err
}

// doWithResponse is do, also returning the response of the successful
// request, whose body is already read, for its headers.
func (c *gitlabClient) doWithResponse(ctx context.Context, method, path string, reqBody, respTarget any) (*http.Response, error) {
	resp, _, err := c.forge().do(ctx, method, path, reqBody, respTarget)
	return resp, err
}

// forge describes GitLab to the shared request executor. GitLab reports a
// merge request that cannot be accepted as 406 as well as 405 and 409.
func (c *gitlabClient) forge() forgeHTTP {
	return forgeHTTP{
		baseURL:       c.baseURL,
		client:        c.httpClient,
		wait:          c.wait,
		now:           c.now,
		timeout:       c.timeout,
		maxBody:       c.maxBody,
		authenticated: c.Authenticated(),
		token:         c.token,
		header: func(req *http.Request) {
			req.Header.Set("Accept", "application/json")
			req.Header.Set("User-Agent", c.userAgent)
			if c.Authenticated() {
				req.Header.Set("PRIVATE-TOKEN", c.token)
			}
		},
		readAnswer: readGitLabAnswer,
		conflicts:  []int{http.StatusNotAcceptable},
	}
}

// readGitLabAnswer reads GitLab's error payload and its rate-limit headers,
// RateLimit-* before the X-RateLimit-* some versions send.
func readGitLabAnswer(resp *http.Response, body []byte) forgeAnswer {
	return forgeAnswer{
		message:    parseGitLabErrorMessage(body, http.StatusText(resp.StatusCode)),
		retryAfter: getHeader(resp.Header, "Retry-After"),
		reset:      cmp.Or(getHeader(resp.Header, "RateLimit-Reset"), getHeader(resp.Header, "X-RateLimit-Reset")),
		remaining:  cmp.Or(getHeader(resp.Header, "RateLimit-Remaining"), getHeader(resp.Header, "X-RateLimit-Remaining")),
	}
}

// parseGitLabErrorMessage is the message of GitLab's error payload (a
// string, a validation object, or error and error_description), else
// defaultMsg: never the body itself, which stays out of an error's message.
func parseGitLabErrorMessage(body []byte, defaultMsg string) string {
	if len(bytes.TrimSpace(body)) == 0 {
		return defaultMsg
	}

	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return defaultMsg
	}

	// Check error and error_description fields
	errVal, hasErr := raw["error"]
	errDescVal, hasErrDesc := raw["error_description"]
	if hasErr || hasErrDesc {
		errStr, _ := errVal.(string)
		errDescStr, _ := errDescVal.(string)
		if errStr != "" && errDescStr != "" {
			return fmt.Sprintf("%s: %s", errStr, errDescStr)
		}
		if errStr != "" {
			return errStr
		}
		if errDescStr != "" {
			return errDescStr
		}
	}

	// Check message field: string or validation object {"field": ["error1", ...]}
	if msgVal, ok := raw["message"]; ok {
		switch m := msgVal.(type) {
		case string:
			if s := strings.TrimSpace(m); s != "" {
				return s
			}
		case map[string]any:
			var parts []string
			for _, k := range slices.Sorted(maps.Keys(m)) {
				v := m[k]
				switch val := v.(type) {
				case []any:
					var strVals []string
					for _, item := range val {
						if s, ok := item.(string); ok {
							strVals = append(strVals, s)
						} else {
							strVals = append(strVals, fmt.Sprint(item))
						}
					}
					parts = append(parts, fmt.Sprintf("%s: %s", k, strings.Join(strVals, ", ")))
				case string:
					parts = append(parts, fmt.Sprintf("%s: %s", k, val))
				default:
					parts = append(parts, fmt.Sprintf("%s: %v", k, val))
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "; ")
			}
		}
	}

	return defaultMsg
}

// projectPath is a Repo as GitLab's one-segment project id: its groups and
// name joined by %2F, each escaped as pathSegment escapes a segment, so that
// a group or name of . or .. cannot step out of the project.
func projectPath(repo Repo) string {
	parts := strings.Split(repo.String(), "/")
	for i, part := range parts {
		parts[i] = pathSegment(part)
	}
	return strings.Join(parts, "%2F")
}

type gitlabProjectPermissions struct {
	ProjectAccess *gitlabAccessLevel `json:"project_access"`
	GroupAccess   *gitlabAccessLevel `json:"group_access"`
}

type gitlabAccessLevel struct {
	AccessLevel int `json:"access_level"`
}

type gitlabProjectResponse struct {
	PathWithNamespace string                    `json:"path_with_namespace"`
	DefaultBranch     string                    `json:"default_branch"`
	Visibility        string                    `json:"visibility"`
	Archived          bool                      `json:"archived"`
	Permissions       *gitlabProjectPermissions `json:"permissions"`
	MergeMethod       *string                   `json:"merge_method"`
	SquashOption      *string                   `json:"squash_option"`
}

// gitlabMergeSettings are the merge commit and rebase a project's
// merge_method allows: merge allows a merge commit, rebase_merge and ff a
// rebase, any other method neither. A project that gives no method reports
// neither setting.
func gitlabMergeSettings(method *string) (mergeCommit, rebase *bool) {
	if method == nil {
		return nil, nil
	}
	switch *method {
	case "merge":
		return new(true), new(false)
	case "rebase_merge", "ff":
		return new(false), new(true)
	}
	return new(false), new(false)
}

// gitlabSquashSetting is whether a project's squash_option allows squash:
// never does not, any other option does, and a project that gives none
// does not report it.
func gitlabSquashSetting(option *string) *bool {
	if option == nil {
		return nil
	}
	return new(*option != "never")
}

func (c *gitlabClient) GetRepository(ctx context.Context, repo Repo) (Repository, error) {
	repo = repo.or(c.repo)

	path := fmt.Sprintf("/projects/%s", projectPath(repo))
	var project gitlabProjectResponse
	err := c.do(ctx, http.MethodGet, path, nil, &project)
	if err != nil {
		if IsNotFound(err) && !c.Authenticated() {
			return Repository{}, fmt.Errorf("%w: repository may be private and require setting GITLAB_TOKEN: %w", ErrNotFound, err)
		}
		return Repository{}, err
	}

	// A visibility other than public, an absent one included, is private:
	// only a public project is readable by anyone.
	isPrivate := project.Visibility != "public"

	var effectiveLevel int
	if project.Permissions != nil {
		if project.Permissions.ProjectAccess != nil && project.Permissions.ProjectAccess.AccessLevel > effectiveLevel {
			effectiveLevel = project.Permissions.ProjectAccess.AccessLevel
		}
		if project.Permissions.GroupAccess != nil && project.Permissions.GroupAccess.AccessLevel > effectiveLevel {
			effectiveLevel = project.Permissions.GroupAccess.AccessLevel
		}
	}

	pull := effectiveLevel >= 20 || !isPrivate
	push := effectiveLevel >= 30
	admin := effectiveLevel >= 40

	mergeCommit, rebase := gitlabMergeSettings(project.MergeMethod)
	return Repository{
		FullName:      project.PathWithNamespace,
		DefaultBranch: project.DefaultBranch,
		Private:       isPrivate,
		Archived:      project.Archived,
		Permissions: RepoPermissions{
			Push:  push,
			Pull:  pull,
			Admin: admin,
		},
		AllowMergeCommit: mergeCommit,
		AllowSquashMerge: gitlabSquashSetting(project.SquashOption),
		AllowRebaseMerge: rebase,
	}, nil
}
