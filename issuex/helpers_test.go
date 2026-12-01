package issuex

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The shared fixtures of the package's tests. They are exported so that the
// external issuex_test files reach them too; they exist only in test builds.

// ClearForgeEnv empties the five variables the environment step reads, so a
// test does not depend on the developer's own forge configuration.
func ClearForgeEnv(t *testing.T) {
	t.Helper()
	for _, v := range []string{"GITHUB_API_URL", "GITHUB_TOKEN", "GH_TOKEN", "GITLAB_API_URL", "GITLAB_TOKEN"} {
		t.Setenv(v, "")
	}
}

// RecordingTransport is an http.RoundTripper that records every request it is
// sent and answers it from memory, so no request reaches the network.
type RecordingTransport struct {
	// Respond answers a request; nil answers 200 with an empty JSON object.
	Respond func(*http.Request) *http.Response

	mu       sync.Mutex
	requests []*http.Request
}

// RoundTrip records req and answers it.
func (rt *RecordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.requests = append(rt.requests, req)
	rt.mu.Unlock()
	if rt.Respond != nil {
		resp := rt.Respond(req)
		if resp.Request == nil {
			resp.Request = req
		}
		return resp, nil
	}
	return Answer(req, http.StatusOK, "{}"), nil
}

// Requests returns the requests recorded so far, in the order they were sent.
func (rt *RecordingTransport) Requests() []*http.Request {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return append([]*http.Request(nil), rt.requests...)
}

// Count is the number of requests recorded so far.
func (rt *RecordingTransport) Count() int {
	return len(rt.Requests())
}

// Last is the last request recorded, nil when there is none.
func (rt *RecordingTransport) Last() *http.Request {
	reqs := rt.Requests()
	if len(reqs) == 0 {
		return nil
	}
	return reqs[len(reqs)-1]
}

// Answer is a response to req with the status and a JSON body.
func Answer(req *http.Request, status int, body string) *http.Response {
	return Reply(req, status, http.Header{"Content-Type": {"application/json"}}, body)
}

// Reply is a response to req with the status, the headers and the body.
func Reply(req *http.Request, status int, header http.Header, body string) *http.Response {
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{
		StatusCode:    status,
		Status:        http.StatusText(status),
		Header:        header,
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}
}

// request is one request a recording server received.
type request struct {
	Method, Path string
	Query        url.Values
	Header       http.Header
	Body         map[string]any
}

type recorder struct {
	mu   sync.Mutex
	reqs []request
}

func (r *recorder) record(q request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, q)
}

func (r *recorder) all() []request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]request(nil), r.reqs...)
}

// find returns the requests with the method and path.
func (r *recorder) find(method, path string) []request {
	var out []request
	for _, q := range r.all() {
		if q.Method == method && q.Path == path {
			out = append(out, q)
		}
	}
	return out
}

// recordingServer answers every request through respond (status, JSON body) and
// records each one with its query and its decoded JSON body.
func recordingServer(t *testing.T, respond func(r request) (int, string)) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone()}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) == nil {
			q.Body = body
		}
		rec.record(q)
		status, resp := respond(q)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// RecordingServer is an httptest server standing for a forge: it answers
// every request 200 with an empty JSON object and records each one.
type RecordingServer struct {
	*httptest.Server
	rec *recorder
}

// NewRecordingServer starts a RecordingServer, closed when the test ends.
func NewRecordingServer(t *testing.T) *RecordingServer {
	t.Helper()
	srv, rec := recordingServer(t, func(request) (int, string) { return 200, `{}` })
	return &RecordingServer{Server: srv, rec: rec}
}

// Requests returns the requests the server received, in order.
func (s *RecordingServer) Requests() []request {
	return s.rec.all()
}

// GitRepo makes a git working tree whose origin remote is origin, and skips
// the test when git is not installed.
func GitRepo(t *testing.T, origin string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", origin}} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// adapterOf is the forge's adapter behind the client New returned: what the
// registration's New built, without the rules New's client applies.
func adapterOf(c Client) Client {
	if rc, ok := c.(*registeredClient); ok {
		return rc.adapter
	}
	return c
}

// newTestGitHubClient is the GitHub adapter New builds from cfg.
func newTestGitHubClient(cfg Config) *githubClient {
	cfg.Forge = ForgeTypeGitHub
	c, err := New(cfg)
	if err != nil {
		panic(err)
	}
	return adapterOf(c).(*githubClient)
}

// newTestGitLabClient is the GitLab adapter New builds from cfg.
func newTestGitLabClient(cfg Config) *gitlabClient {
	cfg.Forge = ForgeTypeGitLab
	c, err := New(cfg)
	if err != nil {
		panic(err)
	}
	return adapterOf(c).(*gitlabClient)
}

// ForgeNames are the names of the registered forges, in registration order.
func ForgeNames() []ForgeType {
	var names []ForgeType
	for _, f := range Forges() {
		names = append(names, f.Name)
	}
	return names
}

// showBool is a *bool as a test message shows it: nil, true or false.
func showBool(b *bool) string {
	if b == nil {
		return "nil"
	}
	return strconv.FormatBool(*b)
}

// sameBool reports whether two *bool are both nil or both point to the same
// value.
func sameBool(a, b *bool) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}
