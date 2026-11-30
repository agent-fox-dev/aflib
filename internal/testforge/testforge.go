// Package testforge registers testforge, a forge that exists only for the
// tests of issuex. Being a package of its own, outside issuex, it shows that
// a forge registered by another package is listed, detected and built by
// issuex.New with no file of issuex naming it.
//
// Its adapter sends real HTTP requests through the Config's transport to
// paths under its own prefix, /tf/, and its Server answers them. It applies
// no body limit and no assignee rule of its own, and it implements
// MergePullRequest although its registration does not list it: those rules
// are the registration's, applied by issuex.
package testforge

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/agent-fox-dev/aflib/issuex"
)

// Name is the test forge's name.
const Name issuex.ForgeType = "testforge"

// MaxBodyLength is the test forge's body limit, in code points: small, so a
// test reaches it with a short text.
const MaxBodyLength = 10

// The headers of the test forge's webhook deliveries: the token that
// authenticates a delivery, its id and its event name.
const (
	TokenHeader    = "X-Testforge-Token"
	DeliveryHeader = "X-Testforge-Delivery"
	EventHeader    = "X-Testforge-Event"
)

// publicHost is the host whose API is the default when no host is known.
const publicHost = "testforge.example.com"

// prefix is the start of every path the adapter sends, after the API URL's.
const prefix = "/tf"

func init() {
	issuex.Register(registration())
}

// registration is the test forge's registration: a host or an API URL that
// holds "testforge" is the test forge's, so that no real host is ever
// claimed by it. Its default API URL (/tf-api) and its web URLs
// (/<owner>/<name>/tickets/<n>, /changes/<n> for a pull request) are its
// own, told apart from GitHub's and GitLab's.
func registration() issuex.Forge {
	return issuex.Forge{
		Name:             Name,
		RecognisesHost:   namesTestForge,
		RecognisesAPIURL: namesTestForge,
		DefaultAPIURL: func(host string) string {
			if host == "" {
				host = publicHost
			}
			return "https://" + host + "/tf-api"
		},
		MaxBodyLength:   MaxBodyLength,
		AssigneesByName: false,
		IssueURL:        issueURL,
		ParseIssueURL:   parseIssueURL,
		Operations: []issuex.Operation{
			issuex.OperationGetRepository,
			issuex.OperationCreateIssue,
			issuex.OperationReadIssue,
			issuex.OperationUpdateIssue,
			issuex.OperationCloseIssue,
			issuex.OperationListIssues,
			issuex.OperationAddComment,
			issuex.OperationListComments,
			issuex.OperationAddLabels,
			issuex.OperationRemoveLabel,
			issuex.OperationEnsureLabel,
			issuex.OperationCreatePullRequest,
			issuex.OperationReadPullRequest,
			issuex.OperationListChangedFiles,
			issuex.OperationGetPRState,
			issuex.OperationListCheckRuns,
			issuex.OperationListReviews,
			issuex.OperationPostReviewComment,
			issuex.OperationClosePullRequest,
		},
		New:     newClient,
		Webhook: webhook(),
	}
}

// webhook is the test forge's webhook scheme, its own and none of GitHub's
// or GitLab's: a delivery is the test forge's when it carries TokenHeader,
// whose value is the secret itself, so the headers alone authenticate it.
// Its bodies name the repository at repository.path and the sender at
// sender.login.
func webhook() *issuex.WebhookScheme {
	return &issuex.WebhookScheme{
		Header:   TokenHeader,
		ByHeader: true,
		Authenticates: func(token string, _ []byte, secret string) bool {
			return subtle.ConstantTimeCompare([]byte(token), []byte(secret)) == 1
		},
		IDHeaders:       []string{DeliveryHeader},
		EventHeader:     EventHeader,
		RepositoryField: "repository.path",
		SenderFields:    []string{"sender.login"},
		Events:          events,
	}
}

// ticketEvent is the event name of the one delivery the test forge maps: a
// ticket's, whose body is
//
//	{"action": "opened", "ticket": {"number": 1, "url": "...", "title": "..."}, ...}
const ticketEvent = "ticket"

// events reduces a body issuex has already read as one JSON object: an
// opened ticket is one issue opened event, which requires the ticket's
// number, an integer; every other event or action is none. Names match
// exactly, and a field the mapping does not require that is absent or of
// another JSON type is left empty, as for every forge (ADR 05).
func events(event string, body []byte) ([]issuex.Event, error) {
	if event != ticketEvent {
		return nil, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, &issuex.DeliveryError{Field: "body", Err: issuex.ErrDeliveryMalformed}
	}
	if text(top["action"]) != "opened" {
		return nil, nil
	}
	var ticket map[string]json.RawMessage
	if json.Unmarshal(top["ticket"], &ticket) != nil {
		ticket = nil
	}
	var number *int
	if json.Unmarshal(ticket["number"], &number) != nil || number == nil {
		return nil, &issuex.DeliveryError{Field: "ticket.number", Err: issuex.ErrDeliveryMalformed}
	}
	return []issuex.Event{{
		Kind:   issuex.EventIssue,
		Action: "opened",
		Number: *number,
		URL:    text(ticket["url"]),
		Title:  text(ticket["title"]),
	}}, nil
}

// text is a JSON string's value; empty when raw is absent or not a string.
func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func namesTestForge(s string) bool {
	return strings.Contains(strings.ToLower(s), string(Name))
}

// The path words of the test forge's web URLs: an issue is a ticket, a pull
// request a change.
const (
	ticketsWord = "tickets"
	changesWord = "changes"
)

// issueURL is https://<host>/<owner>/<name>/tickets/<n>, or /changes/<n> for
// a pull request; the owner may be nested.
func issueURL(ref issuex.IssueRef) string {
	kind := ticketsWord
	if ref.IsPullRequest {
		kind = changesWord
	}
	return "https://" + ref.Repo.Host + "/" + ref.Repo.String() + "/" + kind + "/" + strconv.Itoa(ref.Number)
}

// parseIssueURL reads the path issueURL writes.
func parseIssueURL(u *url.URL) (issuex.IssueRef, bool) {
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) < 4 || slices.Contains(segs, "") {
		return issuex.IssueRef{}, false
	}
	n, err := strconv.Atoi(segs[len(segs)-1])
	if err != nil || n <= 0 {
		return issuex.IssueRef{}, false
	}
	var isPR bool
	switch segs[len(segs)-2] {
	case ticketsWord:
	case changesWord:
		isPR = true
	default:
		return issuex.IssueRef{}, false
	}
	repo := issuex.Repo{Owner: strings.Join(segs[:len(segs)-3], "/"), Name: segs[len(segs)-3]}
	return issuex.IssueRef{Repo: repo, Number: n, IsPullRequest: isPR}, true
}

// client is the test forge's adapter.
type client struct {
	base      string
	token     string
	userAgent string
	http      *http.Client
	repo      issuex.Repo
}

var _ issuex.Client = (*client)(nil)

func newClient(cfg issuex.Config) (issuex.Client, error) {
	return &client{
		base:      strings.TrimRight(cfg.APIURL, "/"),
		token:     cfg.Token,
		userAgent: cfg.UserAgent,
		http:      &http.Client{Transport: cfg.Transport, Timeout: cfg.Timeout},
		repo:      cfg.Repo,
	}, nil
}

func (c *client) Authenticated() bool { return c.token != "" }

func (c *client) Close() error {
	c.http.CloseIdleConnections()
	return nil
}

// do sends one request to the path under the prefix and decodes the answer
// into out, when out is not nil.
func (c *client) do(ctx context.Context, method, path string, query url.Values, in, out any) error {
	u := c.base + prefix + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%w: testforge %s %s", issuex.ErrNotFound, method, path)
	case resp.StatusCode >= 300:
		return fmt.Errorf("testforge %s %s: status %d", method, path, resp.StatusCode)
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// write is do for a request that changes something, refused without a token
// as GitHub's and GitLab's are.
func (c *client) write(ctx context.Context, method, path string, in, out any) error {
	if !c.Authenticated() {
		return issuex.ErrNoToken
	}
	return c.do(ctx, method, path, nil, in, out)
}

// repoPath is the path of a repository, the Config's when repo is empty.
func (c *client) repoPath(repo issuex.Repo) string {
	if repo.Owner == "" && repo.Name == "" {
		repo = c.repo
	}
	return "/repos/" + url.PathEscape(repo.Owner) + "/" + url.PathEscape(repo.Name)
}

func (c *client) ticketPath(ref issuex.IssueRef) string {
	return c.repoPath(ref.Repo) + "/tickets/" + strconv.Itoa(ref.Number)
}

func (c *client) changePath(ref issuex.IssueRef) string {
	return c.repoPath(ref.Repo) + "/changes/" + strconv.Itoa(ref.Number)
}

// page is one page as the test forge answers it.
type page[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next"`
}

// list reads one page of a list.
func list[T any](ctx context.Context, c *client, path string, query url.Values, p issuex.Page) (issuex.List[T], error) {
	if p.Size < 1 || p.Size > 100 {
		return issuex.List[T]{}, fmt.Errorf("%w: page size %d is not from 1 to 100", issuex.ErrInvalidRequest, p.Size)
	}
	if query == nil {
		query = url.Values{}
	}
	query.Set("size", strconv.Itoa(p.Size))
	if p.Position != "" {
		query.Set("position", p.Position)
	}
	var got page[T]
	if err := c.do(ctx, http.MethodGet, path, query, nil, &got); err != nil {
		return issuex.List[T]{}, err
	}
	return issuex.List[T]{Items: got.Items, Next: got.Next}, nil
}

func (c *client) GetRepository(ctx context.Context, repo issuex.Repo) (issuex.Repository, error) {
	var out issuex.Repository
	err := c.do(ctx, http.MethodGet, c.repoPath(repo), nil, nil, &out)
	return out, err
}

func (c *client) CreateIssue(ctx context.Context, repo issuex.Repo, req issuex.CreateIssueRequest) (issuex.Issue, error) {
	var out issuex.Issue
	err := c.write(ctx, http.MethodPost, c.repoPath(repo)+"/tickets", req, &out)
	return out, err
}

func (c *client) ReadIssue(ctx context.Context, ref issuex.IssueRef) (issuex.IssueThread, error) {
	var th issuex.IssueThread
	if err := c.do(ctx, http.MethodGet, c.ticketPath(ref), nil, nil, &th.Issue); err != nil {
		return issuex.IssueThread{}, err
	}
	comments, err := c.ListComments(ctx, ref, issuex.Page{Size: 100})
	th.Comments, th.CommentsNext, th.CommentsErr = comments.Items, comments.Next, err
	return th, nil
}

// UpdateIssue sends every field the update sets, assignees included: the
// registration, not the adapter, says the forge does not take them.
func (c *client) UpdateIssue(ctx context.Context, ref issuex.IssueRef, req issuex.UpdateIssueRequest) (issuex.Issue, error) {
	var out issuex.Issue
	err := c.write(ctx, http.MethodPatch, c.ticketPath(ref), req, &out)
	return out, err
}

func (c *client) CloseIssue(ctx context.Context, ref issuex.IssueRef, comment string) error {
	return c.write(ctx, http.MethodPost, c.ticketPath(ref)+"/close", map[string]string{"comment": comment}, nil)
}

func (c *client) ListIssues(ctx context.Context, repo issuex.Repo, filter issuex.IssueFilter, p issuex.Page) (issuex.List[issuex.Issue], error) {
	q := url.Values{}
	if filter.State != "" {
		q.Set("state", filter.State)
	}
	if len(filter.Labels) > 0 {
		q.Set("labels", strings.Join(filter.Labels, ","))
	}
	return list[issuex.Issue](ctx, c, c.repoPath(repo)+"/tickets", q, p)
}

func (c *client) AddComment(ctx context.Context, ref issuex.IssueRef, body string) (string, error) {
	var out struct {
		ID int64 `json:"id"`
	}
	if err := c.write(ctx, http.MethodPost, c.ticketPath(ref)+"/comments", map[string]string{"body": body}, &out); err != nil {
		return "", err
	}
	return strconv.FormatInt(out.ID, 10), nil
}

func (c *client) ListComments(ctx context.Context, ref issuex.IssueRef, p issuex.Page) (issuex.List[issuex.Comment], error) {
	return list[issuex.Comment](ctx, c, c.ticketPath(ref)+"/comments", nil, p)
}

func (c *client) AddLabels(ctx context.Context, ref issuex.IssueRef, labels []string) error {
	return c.write(ctx, http.MethodPost, c.ticketPath(ref)+"/labels", map[string][]string{"labels": labels}, nil)
}

func (c *client) RemoveLabel(ctx context.Context, ref issuex.IssueRef, label string) error {
	return c.write(ctx, http.MethodDelete, c.ticketPath(ref)+"/labels/"+url.PathEscape(label), nil, nil)
}

func (c *client) EnsureLabel(ctx context.Context, repo issuex.Repo, label issuex.Label) (issuex.Label, bool, error) {
	var out struct {
		Label   issuex.Label `json:"label"`
		Created bool         `json:"created"`
	}
	if err := c.write(ctx, http.MethodPut, c.repoPath(repo)+"/labels/"+url.PathEscape(label.Name), label, &out); err != nil {
		return issuex.Label{}, false, err
	}
	return out.Label, out.Created, nil
}

func (c *client) CreatePullRequest(ctx context.Context, repo issuex.Repo, req issuex.CreatePullRequestRequest) (issuex.PullRequest, error) {
	var out issuex.PullRequest
	err := c.write(ctx, http.MethodPost, c.repoPath(repo)+"/changes", req, &out)
	return out, err
}

func (c *client) ReadPullRequest(ctx context.Context, ref issuex.IssueRef) (issuex.PullRequest, error) {
	var out issuex.PullRequest
	err := c.do(ctx, http.MethodGet, c.changePath(ref), nil, nil, &out)
	return out, err
}

func (c *client) ListChangedFiles(ctx context.Context, ref issuex.IssueRef, p issuex.Page) (issuex.List[issuex.ChangedFile], error) {
	return list[issuex.ChangedFile](ctx, c, c.changePath(ref)+"/files", nil, p)
}

func (c *client) GetPRState(ctx context.Context, ref issuex.IssueRef) (issuex.PRState, error) {
	var out issuex.PRState
	err := c.do(ctx, http.MethodGet, c.changePath(ref)+"/state", nil, nil, &out)
	return out, err
}

func (c *client) ListCheckRuns(ctx context.Context, ref issuex.IssueRef, p issuex.Page) (issuex.List[issuex.CheckRun], error) {
	return list[issuex.CheckRun](ctx, c, c.changePath(ref)+"/checks", nil, p)
}

func (c *client) ListReviews(ctx context.Context, ref issuex.IssueRef, p issuex.Page) (issuex.List[issuex.Review], error) {
	return list[issuex.Review](ctx, c, c.changePath(ref)+"/reviews", nil, p)
}

func (c *client) PostReviewComment(ctx context.Context, ref issuex.IssueRef, body string) error {
	return c.write(ctx, http.MethodPost, c.changePath(ref)+"/comments", map[string]string{"body": body}, nil)
}

// MergePullRequest sends the merge: the registration does not list the
// operation, and refusing it is issuex's part, not the adapter's.
func (c *client) MergePullRequest(ctx context.Context, ref issuex.IssueRef, opts issuex.MergeOptions) (issuex.MergeResult, error) {
	var out issuex.MergeResult
	err := c.write(ctx, http.MethodPost, c.changePath(ref)+"/merge", opts, &out)
	return out, err
}

func (c *client) ClosePullRequest(ctx context.Context, ref issuex.IssueRef) error {
	return c.write(ctx, http.MethodPost, c.changePath(ref)+"/close", nil, nil)
}
