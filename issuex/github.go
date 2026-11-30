package issuex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

var _ Client = (*githubClient)(nil)

type githubClient struct {
	baseURL    string
	token      string
	userAgent  string
	httpClient *http.Client
	repo       Repo
	sleep      func(time.Duration)
	// timeout is the deadline of one request; zero leaves it to httpClient.
	timeout time.Duration
	// maxBody is the body limit of one answer.
	maxBody int64
	now     func() time.Time
	wait    func(context.Context, time.Duration) error
}

// NewGitHub constructs a GitHub client adapter directly from Options.
func NewGitHub(o Options) (Client, error) {
	return newGitHubClient(optionsConfig(ForgeTypeGitHub, o))
}

// newGitHubClient is the GitHub adapter of a resolved Config, which it takes
// as it is: nothing is read from the environment here.
func newGitHubClient(cfg Config) (Client, error) {
	hc, timeout := cfg.connection(nil)
	return &githubClient{
		baseURL:    strings.TrimRight(cfg.APIURL, "/"),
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

func (c *githubClient) Authenticated() bool {
	return c != nil && c.token != ""
}

func (c *githubClient) Close() error {
	if c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
	return nil
}

// SetSleep sets the rate-limit backoff sleep function on the client.
// If fn is nil, the default wait is used, which ends when the run is cancelled.
func (c *githubClient) SetSleep(fn func(time.Duration)) {
	// nil restores the default: a wait that ends when the run is cancelled.
	c.sleep = fn
}

// SetGitHubSleep sets the rate-limit sleep function on a GitHub Client.
// It is intended for deterministic testing of rate-limit backoff without delays.
func SetGitHubSleep(c Client, fn func(time.Duration)) {
	if gc, ok := c.(*githubClient); ok {
		gc.SetSleep(fn)
	}
}

func (c *githubClient) do(ctx context.Context, method, path string, reqBody, respTarget any) error {
	_, err := c.doWithResponse(ctx, method, path, reqBody, respTarget)
	return err
}

// doWithResponse is do, also returning the response of the successful
// request, whose body is already read, for its headers.
func (c *githubClient) doWithResponse(ctx context.Context, method, path string, reqBody, respTarget any) (*http.Response, error) {
	resp, _, err := c.forge().do(ctx, method, path, reqBody, respTarget)
	return resp, err
}

// forge describes GitHub to the shared request executor.
func (c *githubClient) forge() forgeHTTP {
	return forgeHTTP{
		baseURL:       c.baseURL,
		client:        c.httpClient,
		sleep:         c.sleep,
		wait:          c.wait,
		timeout:       c.timeout,
		maxBody:       c.maxBody,
		authenticated: c.Authenticated(),
		token:         c.token,
		header: func(req *http.Request) {
			req.Header.Set("Accept", "application/vnd.github+json")
			req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
			req.Header.Set("User-Agent", c.userAgent)
			if c.Authenticated() {
				req.Header.Set("Authorization", "Bearer "+c.token)
			}
		},
		readAnswer: readGitHubAnswer,
	}
}

// hasNextPage reports whether a response's Link header offers a rel="next"
// page, which GitHub omits on the last page.
func hasNextPage(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	for _, header := range resp.Header.Values("Link") {
		for _, link := range strings.Split(header, ",") {
			_, params, _ := strings.Cut(link, ";")
			for _, param := range strings.Split(params, ";") {
				name, value, _ := strings.Cut(strings.TrimSpace(param), "=")
				if strings.EqualFold(name, "rel") && slices.Contains(strings.Fields(strings.Trim(value, `"`)), "next") {
					return true
				}
			}
		}
	}
	return false
}

// readGitHubAnswer reads GitHub's error payload and its X-RateLimit headers.
func readGitHubAnswer(resp *http.Response, body []byte) forgeAnswer {
	return forgeAnswer{
		message:    parseErrorMessage(body, http.StatusText(resp.StatusCode)),
		retryAfter: getHeader(resp.Header, "Retry-After"),
		reset:      getHeader(resp.Header, "X-RateLimit-Reset"),
		remaining:  getHeader(resp.Header, "X-RateLimit-Remaining"),
	}
}

// parseErrorMessage is the message of GitHub's error payload with its field
// errors, else defaultMsg: never the body itself, which stays out of an
// error's message.
func parseErrorMessage(body []byte, defaultMsg string) string {
	var payload struct {
		Message string `json:"message"`
		Errors  []struct {
			Resource string `json:"resource"`
			Field    string `json:"field"`
			Code     string `json:"code"`
			Message  string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || strings.TrimSpace(payload.Message) == "" {
		return defaultMsg
	}

	msg := strings.TrimSpace(payload.Message)
	for _, e := range payload.Errors {
		var detail string
		if e.Field != "" && e.Code != "" {
			if e.Resource != "" {
				detail = e.Resource + "." + e.Field + "." + e.Code
			} else {
				detail = e.Field + "." + e.Code
			}
			if e.Message != "" {
				detail += ": " + e.Message
			}
		} else if e.Field != "" {
			detail = e.Field
			if e.Message != "" {
				detail += ": " + e.Message
			}
		} else if e.Code != "" {
			detail = e.Code
			if e.Message != "" {
				detail += ": " + e.Message
			}
		} else if e.Message != "" {
			detail = e.Message
		}
		if detail != "" {
			msg += " (" + detail + ")"
		}
	}
	return msg
}

// Repository operations

func (c *githubClient) GetRepository(ctx context.Context, repo Repo) (Repository, error) {
	repo = repo.or(c.repo)
	var out Repository
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/%s", repo.Owner, repo.Name), nil, &out)
	if err != nil {
		return Repository{}, err
	}
	return out, nil
}
