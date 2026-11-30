package issuex

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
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
// forge answered, where it answered.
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

	cause error
}

// Error names the request, the answer's status, if any, and the cause.
func (e *Error) Error() string {
	msg := e.Method + " " + e.Path
	if e.Status != 0 {
		msg += fmt.Sprintf(": %d %s", e.Status, http.StatusText(e.Status))
	}
	if e.cause != nil {
		msg += ": " + e.cause.Error()
	}
	return msg
}

// Unwrap returns the cause of the failure.
func (e *Error) Unwrap() error { return e.cause }

// HTTPError represents an HTTP error response returned by a forge API.
type HTTPError struct {
	Method             string
	Path               string
	Status             int
	Message            string
	RetryAfterHeader   string
	RateLimitReset     string
	RateLimitRemaining string
}

// Error formats the HTTPError as "<Method> <Path>: <Status> <Message>".
func (e *HTTPError) Error() string {
	return fmt.Sprintf("%s %s: %d %s", e.Method, e.Path, e.Status, e.Message)
}

// RetryAfter calculates the backoff duration when status is 429 or status is 403
// with RateLimitRemaining "0". It inspects numeric seconds in Retry-After header
// or epoch timestamp in X-RateLimit-Reset header, adds a 1-second buffer, and
// returns the duration with true. If not rate limited or headers are missing,
// it returns (0, false).
func (e *HTTPError) RetryAfter() (time.Duration, bool) {
	if e == nil {
		return 0, false
	}
	if e.Status != http.StatusTooManyRequests && !e.forbiddenByRateLimit() {
		return 0, false
	}

	if s := strings.TrimSpace(e.RetryAfterHeader); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 {
			return time.Duration(n)*time.Second + time.Second, true
		}
	}

	if s := strings.TrimSpace(e.RateLimitReset); s != "" {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			d := time.Until(time.Unix(n, 0))
			if d > 0 {
				return d + time.Second, true
			}
			return time.Second, true
		}
	}

	return 0, false
}

// IsNotFound returns true if the error wraps ErrNotFound or is an HTTPError with status 404,
// and false otherwise.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNotFound) {
		return true
	}
	var he *HTTPError
	if errors.As(err, &he) && he.Status == http.StatusNotFound {
		return true
	}
	return false
}

// IsConflict returns true if the error wraps ErrConflict or is an HTTPError with status 409,
// and false otherwise.
func IsConflict(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrConflict) {
		return true
	}
	var he *HTTPError
	if errors.As(err, &he) && he.Status == http.StatusConflict {
		return true
	}
	return false
}

// forbiddenByRateLimit reports a 403 that is a rate limit: the primary one
// (no requests remaining) or GitHub's secondary one, which answers 403 while
// requests remain and says so in its message ("You have exceeded a secondary
// rate limit"). A 403 that is neither is a refusal, not a wait.
func (e *HTTPError) forbiddenByRateLimit() bool {
	return e.Status == http.StatusForbidden &&
		(strings.TrimSpace(e.RateLimitRemaining) == "0" ||
			strings.Contains(strings.ToLower(e.Message), "secondary rate limit"))
}

// IsRateLimited returns true if the error wraps ErrRateLimited or is an HTTPError with status 429
// or a 403 rate limit (forbiddenByRateLimit), and false otherwise.
func IsRateLimited(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrRateLimited) {
		return true
	}
	var he *HTTPError
	if errors.As(err, &he) {
		if he.Status == http.StatusTooManyRequests {
			return true
		}
		if he.forbiddenByRateLimit() {
			return true
		}
	}
	return false
}

// IsNoToken returns true if the error wraps ErrNoToken, and false otherwise.
func IsNoToken(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrNoToken)
}
