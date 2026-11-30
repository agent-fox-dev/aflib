package issuex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// scriptedTransport is an http.RoundTripper that answers with Responses in
// order, then with an empty 200, and records what it was asked.
type scriptedTransport struct {
	Responses    []*http.Response
	RequestCount int
	Requests     []*http.Request
}

func (tt *scriptedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tt.RequestCount++
	tt.Requests = append(tt.Requests, req)
	if len(tt.Responses) == 0 {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}, nil
	}
	resp := tt.Responses[0]
	tt.Responses = tt.Responses[1:]
	if resp.Header == nil {
		resp.Header = make(http.Header)
	}
	if resp.Body == nil {
		resp.Body = io.NopCloser(strings.NewReader(""))
	}
	if resp.Request == nil {
		resp.Request = req
	}
	return resp, nil
}

// scriptedForge is the shared request executor over a scriptedTransport,
// waiting through wait.
func scriptedForge(tt *scriptedTransport, wait func(context.Context, time.Duration) error) forgeHTTP {
	return forgeHTTP{
		baseURL:    "https://api.example.com",
		client:     &http.Client{Transport: tt},
		wait:       wait,
		timeout:    defaultTimeout,
		readAnswer: readGitHubAnswer,
	}
}

// waitRecorder is a Config.Wait that records each wait it is asked for and
// returns at once.
type waitRecorder struct {
	mu    sync.Mutex
	waits []time.Duration
}

func (w *waitRecorder) wait(_ context.Context, d time.Duration) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.waits = append(w.waits, d)
	return nil
}

func (w *waitRecorder) all() []time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]time.Duration(nil), w.waits...)
}

// noWait is a Config.Wait that returns at once.
func noWait(context.Context, time.Duration) error { return nil }

// rateLimitedOnce is a forge that answers its first request with status and
// header, and every later one with the repository o/r, counting requests.
func rateLimitedOnce(t *testing.T, status int, header http.Header) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if count.Add(1) == 1 {
			for k, v := range header {
				w.Header()[k] = v
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"slow down"}`))
			return
		}
		_, _ = w.Write([]byte(`{"full_name": "o/r", "path_with_namespace": "o/r"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &count
}

func TestRateLimit_WaitsTheStatedWaitAndSendsOnceMore(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	reset := strconv.FormatInt(now.Add(5*time.Second).Unix(), 10)
	for _, tc := range []struct {
		name   string
		forge  ForgeType
		status int
		header http.Header
		want   time.Duration
	}{
		{"429 Retry-After 2", ForgeTypeGitHub, 429, http.Header{"Retry-After": {"2"}}, 3 * time.Second},
		{"429 Retry-After 1", ForgeTypeGitHub, 429, http.Header{"Retry-After": {"1"}}, 2 * time.Second},
		{"429 Retry-After 10", ForgeTypeGitHub, 429, http.Header{"Retry-After": {"10"}}, 11 * time.Second},
		{"403 with no requests remaining and a reset 5s ahead", ForgeTypeGitHub, 403,
			http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {reset}}, 6 * time.Second},
		{"gitlab 429 Retry-After 2", ForgeTypeGitLab, 429, http.Header{"Retry-After": {"2"}}, 3 * time.Second},
		{"gitlab 429 Retry-After 10", ForgeTypeGitLab, 429, http.Header{"Retry-After": {"10"}}, 11 * time.Second},
		{"gitlab 429 with a reset 5s ahead", ForgeTypeGitLab, 429, http.Header{"Ratelimit-Reset": {reset}}, 6 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, count := rateLimitedOnce(t, tc.status, tc.header)
			waits := &waitRecorder{}
			c, err := New(Config{Forge: tc.forge, APIURL: srv.URL, Token: "tok",
				Now: func() time.Time { return now }, Wait: waits.wait})
			if err != nil {
				t.Fatal(err)
			}
			repo, err := c.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"})
			if err != nil {
				t.Fatalf("GetRepository: %v", err)
			}
			if repo.FullName != "o/r" {
				t.Errorf("FullName = %q, want the second answer's o/r", repo.FullName)
			}
			if got := waits.all(); len(got) != 1 || got[0] != tc.want {
				t.Errorf("waits = %v, want exactly one wait of %v", got, tc.want)
			}
			if got := count.Load(); got != 2 {
				t.Errorf("the forge received %d requests, want 2", got)
			}
		})
	}
}

func TestRateLimit_SendsTheRequestBodyAgain(t *testing.T) {
	reqBody := `{"title":"sample"}`
	tt := &scriptedTransport{Responses: []*http.Response{
		{StatusCode: 429, Header: http.Header{"Retry-After": {"1"}}},
		{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))},
	}}
	resp, _, err := scriptedForge(tt, noWait).do(context.Background(), http.MethodPost, "/test", reqBody, nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("expected success on the retry, got err=%v", err)
	}
	if tt.RequestCount != 2 {
		t.Fatalf("expected 2 requests, got: %d", tt.RequestCount)
	}
	retried, err := io.ReadAll(tt.Requests[1].Body)
	if err != nil {
		t.Fatalf("reading the retried body: %v", err)
	}
	if string(retried) != reqBody {
		t.Fatalf("retried body %q, want %q", retried, reqBody)
	}
}

func TestRateLimit_FailsWithoutWaitingWhenNoWaitFits(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	beyond := strconv.FormatInt(now.Add(100*time.Second).Unix(), 10)
	for _, forge := range []ForgeType{ForgeTypeGitHub, ForgeTypeGitLab} {
		for _, tc := range []struct {
			name       string
			header     http.Header
			always     bool
			requests   int32
			waits      int
			retryAfter time.Duration
		}{
			{"no Retry-After and no reset", nil, false, 1, 0, 0},
			{"Retry-After longer than the deadline", http.Header{"Retry-After": {"60"}}, false, 1, 0, 61 * time.Second},
			{"a reset beyond the deadline by the configured clock", http.Header{"X-Ratelimit-Reset": {beyond}}, false, 1, 0, 101 * time.Second},
			{"the retry limited again", http.Header{"Retry-After": {"1"}}, true, 2, 1, 2 * time.Second},
		} {
			t.Run(string(forge)+": "+tc.name, func(t *testing.T) {
				const body = `{"message":"slow down"}`
				var count atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if count.Add(1) > 1 && !tc.always {
						_, _ = w.Write([]byte(`{}`))
						return
					}
					for k, v := range tc.header {
						w.Header()[k] = v
					}
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(body))
				}))
				defer srv.Close()
				waits := &waitRecorder{}
				c, err := New(Config{Forge: forge, APIURL: srv.URL, Token: "tok", Timeout: 30 * time.Second,
					Now: func() time.Time { return now }, Wait: waits.wait})
				if err != nil {
					t.Fatal(err)
				}
				_, err = c.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"})
				var e *Error
				if !errors.As(err, &e) || e.Kind != KindRateLimited {
					t.Fatalf("err = %v, want an *Error of kind rate limited", err)
				}
				if e.Status != http.StatusTooManyRequests {
					t.Errorf("Status = %d, want 429", e.Status)
				}
				if got, want := e.Header.Get("Retry-After"), tc.header.Get("Retry-After"); got != want {
					t.Errorf("Retry-After = %q, want the answer's %q", got, want)
				}
				if string(e.Body) != body {
					t.Errorf("Body = %q, want the answer's %q", e.Body, body)
				}
				if e.RetryAfter != tc.retryAfter {
					t.Errorf("RetryAfter = %v, want %v", e.RetryAfter, tc.retryAfter)
				}
				if !IsRateLimited(err) {
					t.Errorf("IsRateLimited(%v) = false", err)
				}
				if got := count.Load(); got != tc.requests {
					t.Errorf("the forge received %d requests, want %d", got, tc.requests)
				}
				if got := waits.all(); len(got) != tc.waits {
					t.Errorf("waits = %v, want %d", got, tc.waits)
				}
			})
		}
	}
}

func TestSharedRequestContextCancellation(t *testing.T) {
	tt := &scriptedTransport{Responses: []*http.Response{
		{StatusCode: 429, Header: http.Header{"Retry-After": {"10"}}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := scriptedForge(tt, noWait).do(ctx, http.MethodGet, "/test", nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
	if tt.RequestCount != 0 {
		t.Errorf("a cancelled call sent %d requests, want none", tt.RequestCount)
	}
}

// stallingForge is a forge that answers the repository o/r after stall when
// half is false; with half it sends the headers and half the body at once and
// then stalls. It never stalls past the end of the test.
func stallingForge(t *testing.T, stall time.Duration, half bool) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const body = `{"full_name": "o/r", "path_with_namespace": "o/r"}`
		w.Header().Set("Content-Type", "application/json")
		if half {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			_, _ = w.Write([]byte(body[:len(body)/2]))
			w.(http.Flusher).Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-release:
			return
		case <-time.After(stall):
		}
		if half {
			_, _ = w.Write([]byte(body[len(body)/2:]))
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	return srv
}

func TestRequest_FailsAtTheDeadline(t *testing.T) {
	for _, tc := range []struct {
		name string
		half bool
	}{
		{"stalls before the headers", false},
		{"stalls inside the body", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := stallingForge(t, time.Minute, tc.half)
			c, err := New(Config{Forge: ForgeTypeGitHub, APIURL: srv.URL, Token: "tok", Timeout: 100 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			_, err = c.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"})
			elapsed := time.Since(start)
			var e *Error
			if !errors.As(err, &e) || e.Kind != KindTimeout {
				t.Fatalf("err = %v, want an *Error of kind timeout", err)
			}
			if errors.Unwrap(e) == nil {
				t.Errorf("a timeout carries no cause: %v", e)
			}
			if elapsed >= 1100*time.Millisecond {
				t.Errorf("the call returned after %s, want within a second of the 100ms deadline", elapsed)
			}
		})
	}

	t.Run("a longer deadline is the one applied", func(t *testing.T) {
		srv := stallingForge(t, 200*time.Millisecond, false)
		c, err := New(Config{Forge: ForgeTypeGitHub, APIURL: srv.URL, Token: "tok", Timeout: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if repo, err := c.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"}); err != nil || repo.FullName != "o/r" {
			t.Errorf("GetRepository = %+v, %v; want o/r within the 5s deadline", repo, err)
		}
	})

	// The deadline is one for the whole answer: the rate-limit wait and the
	// retry come out of it, not a deadline of their own.
	t.Run("the wait and the retry share the one deadline", func(t *testing.T) {
		release := make(chan struct{})
		var count atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if count.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer srv.Close()
		defer close(release)
		// The stated second fits while the first answer comes within a
		// second; the wait then spends most of what is left, so the retry
		// meets the deadline the first attempt started.
		const timeout = 2 * time.Second
		wait := func(ctx context.Context, d time.Duration) error {
			return waitFor(ctx, 1500*time.Millisecond)
		}
		c, err := New(Config{Forge: ForgeTypeGitHub, APIURL: srv.URL, Token: "tok", Timeout: timeout, Wait: wait})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		_, err = c.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"})
		elapsed := time.Since(start)
		var e *Error
		if !errors.As(err, &e) || e.Kind != KindTimeout {
			t.Fatalf("err = %v, want an *Error of kind timeout", err)
		}
		if count.Load() != 2 {
			t.Errorf("the forge received %d requests, want 2", count.Load())
		}
		if elapsed >= timeout+600*time.Millisecond {
			t.Errorf("the call returned after %s, want by the one %s deadline", elapsed, timeout)
		}
	})
}

// redirectingForge is a forge whose first request is redirected through a
// chain of hops on its own origin, the last of which answers the repository
// o/final. It records the credential header of every request.
func redirectingForge(t *testing.T, hops int, credential string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var creds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		creds = append(creds, r.Header.Get(credential))
		n := len(creds)
		mu.Unlock()
		if n <= hops {
			http.Redirect(w, r, fmt.Sprintf("/hop/%d", n), http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"full_name": "o/final", "path_with_namespace": "o/final"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), creds...)
	}
}

func TestRedirect_SameOriginIsFollowed(t *testing.T) {
	for _, forge := range []struct {
		forge      ForgeType
		credential string
		want       string
	}{
		{ForgeTypeGitHub, "Authorization", "Bearer tok"},
		{ForgeTypeGitLab, "PRIVATE-TOKEN", "tok"},
	} {
		for _, hops := range []int{1, 10} {
			t.Run(fmt.Sprintf("%s: %d redirects", forge.forge, hops), func(t *testing.T) {
				srv, creds := redirectingForge(t, hops, forge.credential)
				c, err := New(Config{Forge: forge.forge, APIURL: srv.URL, Token: "tok"})
				if err != nil {
					t.Fatal(err)
				}
				repo, err := c.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"})
				if err != nil {
					t.Fatalf("GetRepository: %v", err)
				}
				if repo.FullName != "o/final" {
					t.Errorf("FullName = %q, want the final answer's o/final", repo.FullName)
				}
				got := creds()
				if len(got) != hops+1 {
					t.Fatalf("the forge received %d requests, want %d", len(got), hops+1)
				}
				for i, cred := range got {
					if cred != forge.want {
						t.Errorf("request %d carried %s %q, want %q", i+1, forge.credential, cred, forge.want)
					}
				}
			})
		}
	}
}

// TestAdaptersShareOneTransportContract verifies that GitHub and GitLab, which
// run on the same request executor, map the same upstream answer to the same
// error, so the two cannot drift apart again (issue #91), and send every
// request through the configured transport with their own headers.
func TestAdaptersShareOneTransportContract(t *testing.T) {
	// want is the one sentinel the answer stands for, nil for none (a 500 is
	// kind status and no sentinel); private is whether the message says the
	// resource may be private.
	cases := []struct {
		name         string
		status       int
		header       http.Header
		token        string
		wantRequests int32
		want         error
		private      bool
	}{
		{"404 unauthenticated says the resource may be private", 404, nil, "", 1, ErrNotFound, true},
		{"404 authenticated is plain ErrNotFound", 404, nil, "tok", 1, ErrNotFound, false},
		{"405 is a conflict", 405, nil, "tok", 1, ErrConflict, false},
		{"409 is a conflict", 409, nil, "tok", 1, ErrConflict, false},
		{"429 whose wait fits the deadline is retried once, then ErrRateLimited", 429, http.Header{"Retry-After": {"5"}}, "tok", 2, ErrRateLimited, false},
		{"429 whose wait exceeds the deadline is not retried", 429, http.Header{"Retry-After": {"300"}}, "tok", 1, ErrRateLimited, false},
		{"500 is kind status and no sentinel", 500, nil, "tok", 1, nil, false},
	}
	for _, forge := range []ForgeType{ForgeTypeGitHub, ForgeTypeGitLab} {
		for _, tc := range cases {
			t.Run(string(forge)+": "+tc.name, func(t *testing.T) {
				var requests atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					for k, v := range tc.header {
						w.Header()[k] = v
					}
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"message": "upstream"}`))
				}))
				defer srv.Close()

				c, err := New(Config{Forge: forge, APIURL: srv.URL, Token: tc.token, Wait: noWait})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				_, err = c.GetRepository(context.Background(), Repo{Owner: "org", Name: "repo"})
				if err == nil {
					t.Fatal("expected an error")
				}
				checkAnswerError(t, err, tc.status, tc.want, tc.private)
				if got := requests.Load(); got != tc.wantRequests {
					t.Errorf("%d request(s), want %d", got, tc.wantRequests)
				}
			})
		}
	}

	for _, tc := range []struct {
		forge      ForgeType
		headers    map[string]string
		credential string
		withToken  string
	}{
		{ForgeTypeGitHub, map[string]string{"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28"},
			"Authorization", "Bearer tok"},
		{ForgeTypeGitLab, map[string]string{"Accept": "application/json"}, "PRIVATE-TOKEN", "tok"},
	} {
		for _, token := range []string{"", "tok"} {
			t.Run(fmt.Sprintf("%s: every request goes through the configured transport (token %q)", tc.forge, token), func(t *testing.T) {
				rec := &RecordingTransport{}
				c, err := New(Config{Forge: tc.forge, APIURL: "https://forge.example.com/api/v4",
					Token: token, UserAgent: "parleyd/1.2", Transport: rec})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				repo := Repo{Owner: "o", Name: "r"}
				if _, err := c.GetRepository(context.Background(), repo); err != nil {
					t.Fatalf("GetRepository: %v", err)
				}
				if _, err := c.ReadPullRequest(context.Background(), IssueRef{Repo: repo, Number: 1, IsPullRequest: true}); err != nil {
					t.Fatalf("ReadPullRequest: %v", err)
				}
				if got := rec.Count(); got != 2 {
					t.Fatalf("the transport received %d requests, want 2", got)
				}
				want := ""
				if token != "" {
					want = tc.withToken
				}
				for _, req := range rec.Requests() {
					checkForgeRequest(t, req, tc.headers, tc.credential, want)
				}
			})
		}
	}
}

// checkAnswerError asserts that err is the *Error of a forge's answer with
// status: kind rate limited when want is ErrRateLimited, kind status
// otherwise; standing for the sentinel want and no other (none when want is
// nil); and saying the resource may be private exactly when private is set.
func checkAnswerError(t *testing.T, err error, status int, want error, private bool) {
	t.Helper()
	wantKind := KindStatus
	if want == ErrRateLimited {
		wantKind = KindRateLimited
	}
	var e *Error
	if !errors.As(err, &e) || e.Kind != wantKind || e.Status != status {
		t.Errorf("got %v, want an *Error of kind %s with status %d", err, wantKind, status)
	}
	for _, sentinel := range []error{ErrNotFound, ErrConflict, ErrRateLimited} {
		if errors.Is(err, sentinel) != (sentinel == want) {
			t.Errorf("errors.Is(%v, %v) = %v, want %v", err, sentinel, !(sentinel == want), sentinel == want)
		}
	}
	if got := strings.Contains(err.Error(), "resource may be private"); got != private {
		t.Errorf("%v: says the resource may be private = %v, want %v", err, got, private)
	}
}

// checkForgeRequest asserts that req went to forge.example.com with the user
// agent parleyd/1.2 and the forge's headers, and carried wantCredential in
// the forge's credential header and no other credential.
func checkForgeRequest(t *testing.T, req *http.Request, headers map[string]string, credential, wantCredential string) {
	t.Helper()
	if req.URL.Host != "forge.example.com" {
		t.Errorf("%s %s went to %s, want forge.example.com", req.Method, req.URL.Path, req.URL.Host)
	}
	if got := req.Header.Get("User-Agent"); got != "parleyd/1.2" {
		t.Errorf("%s: User-Agent = %q, want parleyd/1.2", req.URL.Path, got)
	}
	for k, v := range headers {
		if got := req.Header.Get(k); got != v {
			t.Errorf("%s: %s = %q, want %q", req.URL.Path, k, got, v)
		}
	}
	if got := req.Header.Get(credential); got != wantCredential {
		t.Errorf("%s: %s = %q, want %q", req.URL.Path, credential, got, wantCredential)
	}
	if got := req.Header.Get("Authorization") + req.Header.Get("PRIVATE-TOKEN"); got != wantCredential {
		t.Errorf("%s: credential headers %q, want only %q", req.URL.Path, got, wantCredential)
	}
}
