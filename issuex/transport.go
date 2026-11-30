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

// maxRateLimitWait is the longest rate-limit backoff a request waits out; a
// longer one aborts the request instead.
const maxRateLimitWait = 120 * time.Second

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

// forgeHTTP is the one request loop every forge adapter runs on: the bounded
// body read, the single rate-limit retry with an injectable sleep, and the
// classification of every failure as an *Error of one kind. What differs
// between forges is passed in: the headers, the reading of an error answer,
// and the statuses a forge reports as a conflict. An adapter builds it per
// request from its own fields, so a sleep set on the adapter later is the
// one used.
type forgeHTTP struct {
	baseURL string
	client  *http.Client
	// sleep waits out a rate-limit backoff in place of wait; set by tests
	// through SetSleep.
	sleep func(time.Duration)
	// wait waits out a rate-limit backoff, ending with the context. If nil,
	// a timer that ends with the context is used.
	wait func(context.Context, time.Duration) error
	// timeout is the deadline of one request, its body read included; zero
	// adds none.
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
// else the time until the reset instant, plus one second; zero when it
// states none.
func (a forgeAnswer) statedWait() time.Duration {
	if n, err := strconv.Atoi(strings.TrimSpace(a.retryAfter)); err == nil && n >= 0 {
		return time.Duration(n)*time.Second + time.Second
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(a.reset), 10, 64); err == nil {
		if d := time.Until(time.Unix(n, 0)); d > 0 {
			return d + time.Second
		}
		return time.Second
	}
	return 0
}

// do sends one request and returns the successful response, whose body has
// already been read and closed, with that body. Every failure is an *Error,
// except the caller's context ending, which is returned as the context's
// error, and a request body that cannot be encoded, which is never sent. A
// rate-limited answer whose stated wait is within 120 seconds is retried
// once after sleeping; one that states no wait or a longer one, or a retry
// that is limited again, is an *Error of KindRateLimited. reqBody may be
// []byte, string, io.Reader or any value json.Marshal accepts; a 2xx body is
// decoded into respTarget, or written to it when it is an io.Writer.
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

	// The rate-limit wait (up to maxRateLimitWait) ends when the run is
	// cancelled. A sleep injected by a test is called as it is.
	sleep := h.sleep
	if sleep == nil {
		wait := h.wait
		if wait == nil {
			wait = waitFor
		}
		sleep = func(d time.Duration) { _ = wait(ctx, d) }
	}

	for attempt := 0; attempt < 2; attempt++ {
		resp, raw, err := h.attempt(ctx, method, fullURL, path, bodyBytes)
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

		e := h.answerError(method, path, resp, raw)

		// Rate limiting: wait out a short stated wait and retry once.
		if e.Kind == KindRateLimited && e.RetryAfter > 0 && attempt == 0 && e.RetryAfter <= maxRateLimitWait {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			sleep(e.RetryAfter)
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			continue
		}
		return nil, nil, e
	}

	return nil, nil, nil
}

// answerError is the *Error of an answer that is not a success: a rate
// limit, with the wait it states, or kind status, annotated where the
// status means more than it says.
func (h forgeHTTP) answerError(method, path string, resp *http.Response, body []byte) *Error {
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
		e.RetryAfter = a.statedWait()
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

// attempt sends the request once and reads its answer, under the deadline of
// one request, which lasts until the body is read.
func (h forgeHTTP) attempt(ctx context.Context, method, fullURL, path string, bodyBytes []byte) (*http.Response, []byte, error) {
	reqCtx := ctx
	if h.timeout > 0 {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, h.timeout)
		defer cancel()
	}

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
		return fmt.Errorf("%s %s: %w", method, path, ctx.Err())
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
