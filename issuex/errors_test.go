package issuex_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agent-fox-dev/aflib/issuex"
)

// errorRepo is the repository the error tests read.
var errorRepo = issuex.Repo{Owner: "o", Name: "r"}

// clientOver builds a client of the forge whose every request rt answers.
func clientOver(t *testing.T, cfg issuex.Config, rt http.RoundTripper) issuex.Client {
	t.Helper()
	if cfg.Forge == "" {
		cfg.Forge = issuex.ForgeTypeGitHub
	}
	if cfg.APIURL == "" {
		cfg.APIURL = "https://forge.example.com"
	}
	cfg.Transport = rt
	c, err := issuex.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

// answering is a transport answering every request with the status, the
// headers and the body.
func answering(status int, header http.Header, body string) *issuex.RecordingTransport {
	return &issuex.RecordingTransport{Respond: func(req *http.Request) *http.Response {
		return issuex.Reply(req, status, header.Clone(), body)
	}}
}

// roundTripFunc is a transport that is a function.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// stalling is a transport that answers nothing until the request's context
// ends, and then fails with err(req).
func stalling(err func(*http.Request) error) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, err(req)
	})
}

// redirecting is a transport that answers every request with a redirect to
// location, which never ends in an answer.
func redirecting(location string) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return issuex.Reply(req, http.StatusFound, http.Header{"Location": {location}}, ""), nil
	})
}

func TestError_CarriesTheForgesAnswer(t *testing.T) {
	sixtyFour := strings.Repeat("0123456789abcdef", 4)
	for _, tc := range []struct {
		name        string
		forge       issuex.ForgeType
		status      int
		contentType string
		body        string
		limit       int64
		wantBody    string
		path        string
	}{
		{"github 404", issuex.ForgeTypeGitHub, http.StatusNotFound, "application/json",
			`{"message":"Not Found"}`, 0, `{"message":"Not Found"}`, "/repos/o/r"},
		{"github 422 with an errors array", issuex.ForgeTypeGitHub, http.StatusUnprocessableEntity, "application/json",
			`{"message":"Validation Failed","errors":[{"resource":"Repository","field":"name","code":"invalid"}]}`, 0,
			`{"message":"Validation Failed","errors":[{"resource":"Repository","field":"name","code":"invalid"}]}`, "/repos/o/r"},
		{"gitlab 400", issuex.ForgeTypeGitLab, http.StatusBadRequest, "application/json",
			`{"message":{"title":["is too long"]}}`, 0, `{"message":{"title":["is too long"]}}`, "/projects/o%2Fr"},
		{"500 cut at the body limit", issuex.ForgeTypeGitHub, http.StatusInternalServerError, "text/plain; charset=utf-8",
			sixtyFour, 16, sixtyFour[:16], "/repos/o/r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := answering(tc.status, http.Header{"Content-Type": {tc.contentType}}, tc.body)
			c := clientOver(t, issuex.Config{Forge: tc.forge, Token: "tok", MaxResponseBytes: tc.limit}, rt)
			_, err := c.GetRepository(context.Background(), errorRepo)
			var e *issuex.Error
			if !errors.As(err, &e) || e.Kind != issuex.KindStatus {
				t.Fatalf("err = %v, want an *Error of kind status", err)
			}
			if e.Status != tc.status {
				t.Errorf("Status = %d, want %d", e.Status, tc.status)
			}
			if got := e.Header.Get("Content-Type"); got != tc.contentType {
				t.Errorf("Content-Type = %q, want %q", got, tc.contentType)
			}
			if string(e.Body) != tc.wantBody {
				t.Errorf("Body = %q, want %q", e.Body, tc.wantBody)
			}
			for _, want := range []string{"GET", tc.path, strconv.Itoa(tc.status)} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Error() = %q does not name %q", err.Error(), want)
				}
			}
		})
	}
}

func TestClassifiers_AgreeWithTheSentinels(t *testing.T) {
	jsonType := http.Header{"Content-Type": {"application/json"}}
	for _, tc := range []struct {
		name               string
		cfg                issuex.Config
		rt                 http.RoundTripper
		kind               issuex.Kind
		notFound, conflict bool
		rateLimited        bool
		privateNote        bool
	}{
		{"404", issuex.Config{Token: "tok"}, answering(404, jsonType, `{"message":"Not Found"}`),
			issuex.KindStatus, true, false, false, false},
		{"404 without a token", issuex.Config{}, answering(404, jsonType, `{"message":"Not Found"}`),
			issuex.KindStatus, true, false, false, true},
		{"409", issuex.Config{Token: "tok"}, answering(409, jsonType, `{"message":"Conflict"}`),
			issuex.KindStatus, false, true, false, false},
		{"405", issuex.Config{Token: "tok"}, answering(405, jsonType, `{"message":"Method Not Allowed"}`),
			issuex.KindStatus, false, true, false, false},
		{"gitlab 406", issuex.Config{Forge: issuex.ForgeTypeGitLab, Token: "tok"}, answering(406, jsonType, `{"message":"406"}`),
			issuex.KindStatus, false, true, false, false},
		{"github 406", issuex.Config{Token: "tok"}, answering(406, jsonType, `{"message":"Not Acceptable"}`),
			issuex.KindStatus, false, false, false, false},
		{"429 with no wait", issuex.Config{Token: "tok"}, answering(429, jsonType, `{"message":"slow down"}`),
			issuex.KindRateLimited, false, false, true, false},
		{"500", issuex.Config{Token: "tok"}, answering(500, jsonType, `{"message":"boom"}`),
			issuex.KindStatus, false, false, false, false},
		{"timeout", issuex.Config{Token: "tok", Timeout: 20 * time.Millisecond},
			stalling(func(req *http.Request) error { return req.Context().Err() }),
			issuex.KindTimeout, false, false, false, false},
		{"unreachable", issuex.Config{Token: "tok"},
			roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, &net.DNSError{Err: "no such host", Name: "forge.example.com", IsNotFound: true}
			}),
			issuex.KindUnreachable, false, false, false, false},
		{"redirect", issuex.Config{Token: "tok"}, redirecting("https://forge.example.com/repos/o/r"),
			issuex.KindRedirect, false, false, false, false},
		{"unreadable", issuex.Config{Token: "tok", MaxResponseBytes: 4}, answering(200, jsonType, `{"full_name":"o/r"}`),
			issuex.KindUnreadable, false, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := clientOver(t, tc.cfg, tc.rt).GetRepository(context.Background(), errorRepo)
			var e *issuex.Error
			if !errors.As(err, &e) || e.Kind != tc.kind {
				t.Fatalf("err = %v, want an *Error of kind %s", err, tc.kind)
			}
			if got := issuex.IsNotFound(err); got != tc.notFound {
				t.Errorf("IsNotFound = %v, want %v", got, tc.notFound)
			}
			if got := issuex.IsConflict(err); got != tc.conflict {
				t.Errorf("IsConflict = %v, want %v", got, tc.conflict)
			}
			if got := issuex.IsRateLimited(err); got != tc.rateLimited {
				t.Errorf("IsRateLimited = %v, want %v", got, tc.rateLimited)
			}
			if got := errors.Is(err, issuex.ErrNotFound); got != tc.notFound {
				t.Errorf("errors.Is(err, ErrNotFound) = %v, want %v", got, tc.notFound)
			}
			if got := errors.Is(err, issuex.ErrConflict); got != tc.conflict {
				t.Errorf("errors.Is(err, ErrConflict) = %v, want %v", got, tc.conflict)
			}
			if got := errors.Is(err, issuex.ErrRateLimited); got != tc.rateLimited {
				t.Errorf("errors.Is(err, ErrRateLimited) = %v, want %v", got, tc.rateLimited)
			}
			if got := strings.Contains(err.Error(), "resource may be private"); got != tc.privateNote {
				t.Errorf("Error() = %q; says the resource may be private: %v, want %v", err.Error(), got, tc.privateNote)
			}
		})
	}
}

func TestClassifiers_SeeASentinelThroughWrapping(t *testing.T) {
	classifiers := map[string]func(error) bool{
		"IsNotFound": issuex.IsNotFound, "IsConflict": issuex.IsConflict,
		"IsRateLimited": issuex.IsRateLimited, "IsNoToken": issuex.IsNoToken,
	}
	sentinels := map[string]error{
		"IsNotFound": issuex.ErrNotFound, "IsConflict": issuex.ErrConflict,
		"IsRateLimited": issuex.ErrRateLimited, "IsNoToken": issuex.ErrNoToken,
	}
	for name, is := range classifiers {
		for other, sentinel := range sentinels {
			want := name == other
			if got := is(sentinel); got != want {
				t.Errorf("%s(%v) = %v, want %v", name, sentinel, got, want)
			}
			if got := is(fmt.Errorf("wrapped: %w", sentinel)); got != want {
				t.Errorf("%s(wrapped %v) = %v, want %v", name, sentinel, got, want)
			}
		}
		if is(errors.New("some other error")) || is(nil) {
			t.Errorf("%s is true for an unrelated error or nil", name)
		}
	}
}

func TestRateLimitError_CarriesTheStatedWait(t *testing.T) {
	in := func(d time.Duration) string { return strconv.FormatInt(time.Now().Add(d).Unix(), 10) }
	for _, tc := range []struct {
		name     string
		status   int
		header   http.Header
		body     string
		kind     issuex.Kind
		min, max time.Duration
	}{
		{"429 with Retry-After", 429, http.Header{"Retry-After": {"30"}}, `{}`,
			issuex.KindRateLimited, 31 * time.Second, 31 * time.Second},
		{"403 with no requests remaining and Retry-After", 403,
			http.Header{"X-Ratelimit-Remaining": {"0"}, "Retry-After": {"15"}}, `{}`,
			issuex.KindRateLimited, 16 * time.Second, 16 * time.Second},
		{"403 with no requests remaining and a reset ahead", 403,
			http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {in(10 * time.Second)}}, `{}`,
			issuex.KindRateLimited, 9 * time.Second, 12 * time.Second},
		{"403 with no requests remaining and a reset past", 403,
			http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {in(-10 * time.Second)}}, `{}`,
			issuex.KindRateLimited, time.Second, time.Second},
		{"429 with a reset ahead", 429, http.Header{"X-Ratelimit-Reset": {in(10 * time.Second)}}, `{}`,
			issuex.KindRateLimited, 9 * time.Second, 12 * time.Second},
		{"a secondary rate limit with Retry-After", 403,
			http.Header{"X-Ratelimit-Remaining": {"4999"}, "Retry-After": {"3"}},
			`{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`,
			issuex.KindRateLimited, 4 * time.Second, 4 * time.Second},
		{"429 with no wait", 429, nil, `{}`, issuex.KindRateLimited, 0, 0},
		{"429 with a Retry-After that is no number", 429, http.Header{"Retry-After": {"not-a-number"}}, `{}`,
			issuex.KindRateLimited, 0, 0},
		{"500 with Retry-After", 500, http.Header{"Retry-After": {"30"}}, `{}`, issuex.KindStatus, 0, 0},
		{"403 with requests remaining and Retry-After", 403,
			http.Header{"X-Ratelimit-Remaining": {"5"}, "Retry-After": {"30"}}, `{}`, issuex.KindStatus, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := issuex.Config{Token: "tok", Wait: func(context.Context, time.Duration) error { return nil }}
			_, err := clientOver(t, cfg, answering(tc.status, tc.header, tc.body)).GetRepository(context.Background(), errorRepo)
			var e *issuex.Error
			if !errors.As(err, &e) || e.Kind != tc.kind {
				t.Fatalf("err = %v, want an *Error of kind %s", err, tc.kind)
			}
			if e.Method != http.MethodGet || e.Path != "/repos/o/r" || e.Status != tc.status {
				t.Errorf("request %s %s answered %d, want GET /repos/o/r answered %d", e.Method, e.Path, e.Status, tc.status)
			}
			if got, want := e.Header.Get("Retry-After"), tc.header.Get("Retry-After"); got != want {
				t.Errorf("Retry-After = %q, want the answer's %q", got, want)
			}
			if e.RetryAfter < tc.min || e.RetryAfter > tc.max {
				t.Errorf("RetryAfter = %v, want between %v and %v", e.RetryAfter, tc.min, tc.max)
			}
			limited := tc.kind == issuex.KindRateLimited
			if issuex.IsRateLimited(err) != limited || errors.Is(err, issuex.ErrRateLimited) != limited {
				t.Errorf("IsRateLimited = %v, errors.Is ErrRateLimited = %v, want %v",
					issuex.IsRateLimited(err), errors.Is(err, issuex.ErrRateLimited), limited)
			}
		})
	}
}

// failingReader yields its prefix and then fails with err.
type failingReader struct {
	prefix io.Reader
	err    error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if n, err := r.prefix.Read(p); err != io.EOF {
		return n, err
	}
	return 0, r.err
}

func TestError_KeepsTheTokenOutOfItsMessage(t *testing.T) {
	const token = "tok-9f3a7c1e"
	withToken := func(req *http.Request) string { return req.URL.String() + "?access_token=" + token }
	jsonType := http.Header{"Content-Type": {"application/json"}}
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		rt      http.RoundTripper
		kind    issuex.Kind
	}{
		{"status: the forge repeats the token in its 401 body", 0,
			answering(401, jsonType, `{"message":"Bad credentials: `+token+`"}`), issuex.KindStatus},
		{"rate limited: the forge repeats the token in its body", 0,
			answering(429, jsonType, `{"message":"slow down, `+token+`"}`), issuex.KindRateLimited},
		{"redirect: the Location of a cross-origin redirect holds the token", 0,
			redirecting("https://elsewhere.example.com/login?token=" + token), issuex.KindRedirect},
		{"timeout: the transport's error holds the token", 20 * time.Millisecond,
			stalling(func(req *http.Request) error {
				return &url.Error{Op: "Get", URL: withToken(req), Err: req.Context().Err()}
			}), issuex.KindTimeout},
		{"unreachable: the transport's error holds the token", 0,
			roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return nil, &url.Error{Op: "Get", URL: withToken(req),
					Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}}
			}), issuex.KindUnreachable},
		{"unreadable: the body's read error holds the token", 0,
			roundTripFunc(func(req *http.Request) (*http.Response, error) {
				resp := issuex.Reply(req, 200, jsonType, "")
				resp.ContentLength = -1
				resp.Body = io.NopCloser(&failingReader{prefix: strings.NewReader(`{"full_name":`),
					err: errors.New("reading " + withToken(req) + ": connection reset")})
				return resp, nil
			}), issuex.KindUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := issuex.Config{Token: token, Timeout: tc.timeout}
			_, err := clientOver(t, cfg, tc.rt).GetRepository(context.Background(), errorRepo)
			var fe *issuex.Error
			if !errors.As(err, &fe) || fe.Kind != tc.kind {
				t.Fatalf("err = %v, want an *Error of kind %s", err, tc.kind)
			}
			for e := err; e != nil; e = errors.Unwrap(e) {
				if strings.Contains(e.Error(), token) {
					t.Errorf("%T's message carries the token: %q", e, e.Error())
				}
			}
		})
	}
}
