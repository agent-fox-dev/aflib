package issuex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MaxResponseBodyBytes is the maximum number of bytes read from an HTTP response
// body by the shared transport safety utilities (8 MB = 8388608 bytes).
const MaxResponseBodyBytes = 8 << 20

// MaxResponseBytes is an alias for MaxResponseBodyBytes.
const MaxResponseBytes = MaxResponseBodyBytes

// LimitResponseBody wraps an io.Reader in an io.LimitReader bounded to MaxResponseBodyBytes (8 MB).
func LimitResponseBody(r io.Reader) io.Reader {
	return io.LimitReader(r, MaxResponseBodyBytes)
}

// ReadResponseBody reads from r bounded to MaxResponseBodyBytes (8 MB).
func ReadResponseBody(r io.Reader) ([]byte, error) {
	if r == nil {
		return nil, nil
	}
	return io.ReadAll(LimitResponseBody(r))
}

// ReadResponse reads resp.Body bounded to MaxResponseBodyBytes (8 MB) and closes resp.Body.
func ReadResponse(resp *http.Response) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil
	}
	defer resp.Body.Close()
	return ReadResponseBody(resp.Body)
}

// maxRedirects is the number of redirects followed for one request.
const maxRedirects = 10

// errRedirectRefused is the cause of a redirect the client does not follow.
var errRedirectRefused = errors.New("redirect refused")

// sameOriginRedirects is the redirect policy of every client: a redirect is
// followed only to the scheme, host and port of the request it answers, at
// most maxRedirects times for one request. Any other is refused before its
// target is requested, so the credential header, which Go copies onto a
// redirect it follows (GitLab's PRIVATE-TOKEN even across hosts), never
// leaves the configured origin. The refusal does not name the target.
func sameOriginRedirects(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return fmt.Errorf("%w: more than %d redirects", errRedirectRefused, maxRedirects)
	}
	if len(via) > 0 && origin(req.URL) != origin(via[0].URL) {
		return fmt.Errorf("%w: the redirect leaves the scheme, host and port of the request", errRedirectRefused)
	}
	return nil
}

// origin is the scheme, host and port of u, the port made explicit.
func origin(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// forgeHTTP is the one request loop every forge adapter runs on: the one
// deadline of a request, the bounded body read, the single rate-limit retry
// within that deadline, and the classification of every failure as an
// *Error of one kind. What differs between forges is passed in: the headers,
// the reading of an error answer, and the statuses a forge reports as a
// conflict.
type forgeHTTP struct {
	baseURL string
	client  *http.Client
	// wait waits out a rate-limit backoff, ending with the context. If nil,
	// a timer that ends with the context is used.
	wait func(context.Context, time.Duration) error
	// now is the clock a reset header is read against; nil is time.Now.
	now func() time.Time
	// timeout is the deadline of one request, from its first byte sent to
	// the last byte of its answer read, the rate-limit wait and the retry
	// included; zero adds none.
	timeout time.Duration
	// maxBody is the body limit of one answer; zero is MaxResponseBodyBytes.
	maxBody int64
	// authenticated reports whether the adapter holds a credential; an
	// unauthenticated 404 is annotated.
	authenticated bool
	// token is the credential, known here only to keep it out of every
	// error message.
	token string
	// header sets the forge's headers, credential included, on a request.
	header func(*http.Request)
	// readAnswer reads the forge's error payload and rate-limit headers.
	readAnswer func(resp *http.Response, body []byte) forgeAnswer
	// conflicts lists the statuses, beyond 405 and 409, the forge reports as
	// ErrConflict.
	conflicts []int
}

// forgeAnswer is what an error answer says, read the forge's way: its
// message and the rate-limit headers.
type forgeAnswer struct {
	message    string
	retryAfter string
	reset      string
	remaining  string
}

// rateLimited reports an answer that is a rate limit: a 429, or a 403 that
// is the primary limit (no requests remaining) or GitHub's secondary one,
// which answers 403 while requests remain and says so in its message ("You
// have exceeded a secondary rate limit"). A 403 that is neither is a
// refusal, not a wait.
func (a forgeAnswer) rateLimited(status int) bool {
	return status == http.StatusTooManyRequests ||
		status == http.StatusForbidden &&
			(strings.TrimSpace(a.remaining) == "0" ||
				strings.Contains(strings.ToLower(a.message), "secondary rate limit"))
}

// statedWait is the wait a rate limit states: the seconds of Retry-After,
// else the time from now until the reset instant, plus one second; zero when
// it states none.
func (a forgeAnswer) statedWait(now time.Time) time.Duration {
	if n, err := strconv.Atoi(strings.TrimSpace(a.retryAfter)); err == nil && n >= 0 {
		return time.Duration(n)*time.Second + time.Second
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(a.reset), 10, 64); err == nil {
		if d := time.Unix(n, 0).Sub(now); d > 0 {
			return d + time.Second
		}
		return time.Second
	}
	return 0
}

// do sends one request and returns the successful response, whose body has
// already been read and closed, with that body. Every failure is an *Error,
// except the caller's context ending, which is returned as the context's
// error, and a request body that cannot be encoded, which is never sent. The
// request has one deadline for its whole answer. A rate-limited answer whose
// stated wait fits in what is left of it is retried once after the wait; one
// that states no wait or a longer one, or a retry that is limited again, is
// an *Error of KindRateLimited. reqBody may be []byte, string, io.Reader or
// any value json.Marshal accepts; a 2xx body is decoded into respTarget, or
// written to it when it is an io.Writer.
func (h forgeHTTP) do(ctx context.Context, method, path string, reqBody, respTarget any) (*http.Response, []byte, error) {
	var bodyBytes []byte
	if reqBody != nil {
		switch v := reqBody.(type) {
		case []byte:
			bodyBytes = v
		case string:
			bodyBytes = []byte(v)
		case io.Reader:
			b, err := io.ReadAll(v)
			if err != nil {
				return nil, nil, fmt.Errorf("%s %s: reading request body: %w", method, path, err)
			}
			bodyBytes = b
		default:
			b, err := json.Marshal(v)
			if err != nil {
				return nil, nil, fmt.Errorf("%s %s: encoding request body: %w", method, path, err)
			}
			bodyBytes = b
		}
	}

	fullURL := path
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		p := path
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		fullURL = strings.TrimRight(h.baseURL, "/") + p
	}

	wait := h.wait
	if wait == nil {
		wait = waitFor
	}
	now := h.now
	if now == nil {
		now = time.Now
	}

	// One deadline for the whole answer: both attempts and the wait between
	// them come out of it.
	reqCtx := ctx
	if h.timeout > 0 {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, h.timeout)
		defer cancel()
	}

	for attempt := 0; attempt < 2; attempt++ {
		if ctx.Err() != nil {
			return nil, nil, h.cancelled(ctx, method, path)
		}
		resp, raw, err := h.attempt(ctx, reqCtx, method, fullURL, path, bodyBytes)
		if err != nil {
			return nil, nil, err
		}

		// 2xx response
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if respTarget != nil {
				if w, ok := respTarget.(io.Writer); ok {
					if _, err := w.Write(raw); err != nil {
						return nil, nil, h.unreadable(method, path, resp, fmt.Errorf("writing the answer: %w", err))
					}
				} else {
					if err := json.Unmarshal(raw, respTarget); err != nil {
						return nil, nil, h.unreadable(method, path, resp, fmt.Errorf("decoding the answer: %w", err))
					}
				}
			}
			return resp, raw, nil
		}

		e := h.answerError(method, path, resp, raw, now())

		// Rate limiting: wait out a stated wait that fits in what is left of
		// the deadline, and retry once.
		if e.Kind == KindRateLimited && e.RetryAfter > 0 && attempt == 0 && e.RetryAfter <= timeLeft(reqCtx) {
			if err := wait(ctx, e.RetryAfter); err != nil {
				if ctx.Err() != nil {
					return nil, nil, h.cancelled(ctx, method, path)
				}
				return nil, nil, e
			}
			continue
		}
		return nil, nil, e
	}

	return nil, nil, nil
}

// timeLeft is what is left of ctx's deadline; a context without one leaves
// the default deadline of one request.
func timeLeft(ctx context.Context) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		return time.Until(deadline)
	}
	return defaultTimeout
}

// cancelled is the error of a request whose caller's context ended: the
// context's own error, not an *Error.
func (h forgeHTTP) cancelled(ctx context.Context, method, path string) error {
	return fmt.Errorf("%s %s: %w", method, path, ctx.Err())
}

// answerError is the *Error of an answer that is not a success: a rate
// limit, with the wait it states as of now, or kind status, annotated where
// the status means more than it says.
func (h forgeHTTP) answerError(method, path string, resp *http.Response, body []byte, now time.Time) *Error {
	a := h.readAnswer(resp, body)
	e := &Error{
		Kind:    KindStatus,
		Method:  method,
		Path:    path,
		Status:  resp.StatusCode,
		Header:  resp.Header,
		Body:    body,
		message: redacted(a.message, h.token),
	}
	switch {
	case a.rateLimited(resp.StatusCode):
		e.Kind = KindRateLimited
		e.RetryAfter = a.statedWait(now)
	case resp.StatusCode == http.StatusNotFound && !h.authenticated:
		e.note = "resource may be private and require credentials"
	case slices.Contains(h.conflicts, resp.StatusCode):
		e.conflict = true
	}
	return e
}

// unreadable is the *Error of an answer below 400 that could not be taken
// as it came.
func (h forgeHTTP) unreadable(method, path string, resp *http.Response, cause error) *Error {
	return &Error{
		Kind:   KindUnreadable,
		Method: method,
		Path:   path,
		Status: resp.StatusCode,
		Header: resp.Header,
		cause:  scrubbed(cause, h.token),
	}
}

// attempt sends the request once under reqCtx, the request's deadline
// derived from the caller's ctx, and reads its answer.
func (h forgeHTTP) attempt(ctx, reqCtx context.Context, method, fullURL, path string, bodyBytes []byte) (*http.Response, []byte, error) {
	var bodyReader io.Reader
	if len(bodyBytes) > 0 {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, fullURL, bodyReader)
	if err != nil {
		return nil, nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	if h.header != nil {
		h.header(req)
	}
	if len(bodyBytes) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := h.client.Do(req)
	if err != nil {
		if ended := h.ended(ctx, reqCtx, method, path, err); ended != nil {
			return nil, nil, ended
		}
		// The URL of a client error, a redirect's Location included, stays
		// out of the message: the request is named by its method and path.
		cause := err
		var ue *url.Error
		if errors.As(err, &ue) {
			cause = ue.Err
		}
		e := &Error{Kind: KindUnreachable, Method: method, Path: path, cause: scrubbed(cause, h.token)}
		if resp != nil {
			// The client returns the redirect it would not follow beside
			// the error, its body already closed.
			e.Kind, e.Status, e.Header = KindRedirect, resp.StatusCode, resp.Header
		}
		return nil, nil, e
	}
	defer resp.Body.Close()

	limit := h.maxBody
	if limit <= 0 {
		limit = MaxResponseBodyBytes
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if ended := h.ended(ctx, reqCtx, method, path, err); ended != nil {
			return nil, nil, ended
		}
		// A body that ends early, or breaks off, is not the answer.
		return nil, nil, h.unreadable(method, path, resp, fmt.Errorf("reading the answer: %w", err))
	}
	if int64(len(raw)) > limit {
		if resp.StatusCode < 400 {
			// A cut answer is not the answer: no partial result.
			return nil, nil, h.unreadable(method, path, resp,
				fmt.Errorf("the answer is larger than the body limit of %d bytes", limit))
		}
		raw = raw[:limit]
	}
	return resp, raw, nil
}

// ended is the error of a request whose time ran out, nil when err is not
// that. When the caller's context ended, that is the answer, as the
// context's error; when the request's own deadline passed, it is an *Error
// of KindTimeout, whose cause is not the context's error, so that it is not
// mistaken for the caller's deadline.
func (h forgeHTTP) ended(ctx, reqCtx context.Context, method, path string, err error) error {
	if ctx.Err() != nil {
		return h.cancelled(ctx, method, path)
	}
	var ne net.Error
	if reqCtx.Err() == nil && (!errors.As(err, &ne) || !ne.Timeout()) {
		return nil
	}
	cause := errors.New("no complete answer in time")
	if h.timeout > 0 {
		cause = fmt.Errorf("no complete answer within %s", h.timeout)
	}
	return &Error{Kind: KindTimeout, Method: method, Path: path, cause: cause}
}

// getHeader retrieves a header value by key, first via h.Get and falling back
// to case-insensitive matching for non-canonical map keys.
func getHeader(h http.Header, key string) string {
	if h == nil {
		return ""
	}
	if v := h.Get(key); v != "" {
		return v
	}
	for k, vv := range h {
		if strings.EqualFold(k, key) && len(vv) > 0 {
			return vv[0]
		}
	}
	return ""
}
