package issuex

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Sentinel errors defined by the issuex package.
var (
	// ErrNoToken indicates that an operation requiring authentication was attempted without credentials.
	ErrNoToken = errors.New("no authentication token configured")

	// ErrNotFound indicates that the requested repository, issue, or pull request was not found.
	ErrNotFound = errors.New("resource not found")

	// ErrConflict indicates a state conflict, such as a merge conflict or duplicate label.
	ErrConflict = errors.New("conflict")

	// ErrRateLimited indicates that the forge rate limit has been exceeded and retries were exhausted or backoff was too long.
	ErrRateLimited = errors.New("rate limited")

	// ErrUnsupportedForge indicates that the requested or detected forge type is not supported.
	ErrUnsupportedForge = errors.New("unsupported forge")

	// ErrAmbiguousForge indicates that the forge type could not be determined from configuration or environment.
	ErrAmbiguousForge = errors.New("ambiguous forge")

	// ErrInvalidConfig indicates a Config a client cannot be built from.
	ErrInvalidConfig = errors.New("invalid configuration")

	// ErrInvalidRequest indicates a call the client refuses before anything is sent.
	ErrInvalidRequest = errors.New("invalid request")
)

// Kind is the way a request failed.
type Kind string

// The kinds of a failed request.
const (
	KindStatus      Kind = "status"
	KindRateLimited Kind = "rate_limited"
	KindTimeout     Kind = "timeout"
	KindUnreachable Kind = "unreachable"
	KindRedirect    Kind = "redirect"
	KindUnreadable  Kind = "unreadable"
)

// Error is a failed request: the way it failed, the request, and what the
// forge answered, where it answered. Every request that fails, other than
// by the caller's context ending, fails with an *Error.
//
// Its message names the request, the status and the cause, never the body,
// a redirect's Location or the client's token.
type Error struct {
	// Kind is the way the request failed.
	Kind Kind
	// Method and Path are the request's.
	Method string
	Path   string
	// Status is the answer's status; zero when there was no answer.
	Status int
	// Header is the answer's headers; nil when there was no answer.
	Header http.Header
	// Body is the answer's body, cut at the body limit.
	Body []byte
	// RetryAfter is the wait the forge stated; zero when it stated none.
	RetryAfter time.Duration

	// message is the forge's own account of the failure, read from its
	// error payload, without the token.
	message string
	// note tells the caller what the answer may mean.
	note string
	// conflict marks a status the forge reports a conflict with beyond 405
	// and 409, such as GitLab's 406.
	conflict bool
	cause    error
}

// Error names the request, the kind of failure, the answer's status, if
// any, and the cause.
func (e *Error) Error() string {
	msg := e.Method + " " + e.Path
	if e.Kind != KindStatus && e.Kind != "" {
		msg += ": " + strings.ReplaceAll(string(e.Kind), "_", " ")
	}
	if e.Status != 0 {
		msg += fmt.Sprintf(": %d %s", e.Status, cmp.Or(e.message, http.StatusText(e.Status)))
	}
	if e.note != "" {
		msg += ": " + e.note
	}
	if e.cause != nil {
		msg += ": " + e.cause.Error()
	}
	return msg
}

// Unwrap returns the cause of the failure.
func (e *Error) Unwrap() error { return e.cause }

// Is reports the sentinel an answer stands for: ErrNotFound for a 404,
// ErrConflict for a 405, a 409 or a conflict status of the forge's own, and
// ErrRateLimited for a rate limit. A failure without such an answer is none
// of them.
func (e *Error) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.Kind == KindStatus && e.Status == http.StatusNotFound
	case ErrConflict:
		return e.Kind == KindStatus &&
			(e.Status == http.StatusConflict || e.Status == http.StatusMethodNotAllowed || e.conflict)
	case ErrRateLimited:
		return e.Kind == KindRateLimited
	}
	return false
}

// IsNotFound reports whether err is, or wraps, ErrNotFound: a 404 answer.
func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}

// IsConflict reports whether err is, or wraps, ErrConflict: a 405 or 409
// answer, or GitLab's 406.
func IsConflict(err error) bool {
	return errors.Is(err, ErrConflict)
}

// IsRateLimited reports whether err is, or wraps, ErrRateLimited: a request
// the forge rate limited.
func IsRateLimited(err error) bool {
	return errors.Is(err, ErrRateLimited)
}

// IsNoToken returns true if the error wraps ErrNoToken, and false otherwise.
func IsNoToken(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrNoToken)
}

// redacted is s with every form of token a URL may carry replaced, so that
// an error message never repeats the credential.
func redacted(s, token string) string {
	if token == "" {
		return s
	}
	for _, form := range []string{token, url.QueryEscape(token), url.PathEscape(token)} {
		s = strings.ReplaceAll(s, form, "[redacted]")
	}
	return s
}

// scrubbed is err fit to be the cause of an *Error: err itself when no
// message along its chain carries the token, else only its message with the
// token redacted.
func scrubbed(err error, token string) error {
	if err == nil || token == "" {
		return err
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		if msg := e.Error(); redacted(msg, token) != msg {
			return errors.New(redacted(err.Error(), token))
		}
	}
	return err
}
