package issuex

import (
	"fmt"
	"unicode/utf8"
)

// The largest body, in Unicode code points, each forge accepts for an issue,
// a pull or merge request, or a comment. A body over the limit is refused
// outright (GitHub answers 422), so the client refuses it before sending
// anything, and a caller that renders an unbounded body measures it against
// MaxBodyLength first.
const (
	GitHubMaxBodyLength = 65536
	GitLabMaxBodyLength = 1000000
)

// BodyLimiter is a client that reports its forge's body limit.
type BodyLimiter interface {
	MaxBodyLength() int
}

// MaxBodyLength is the body limit of the forge c talks to. A client that does
// not report one gets the smallest known limit, GitHub's, so a body measured
// against it fits every forge.
//
// The limits are in code points; a caller measuring in bytes (len) is safe,
// because a body never has more code points than bytes.
func MaxBodyLength(c Client) int {
	if l, ok := c.(BodyLimiter); ok {
		if n := l.MaxBodyLength(); n > 0 {
			return n
		}
	}
	return GitHubMaxBodyLength
}

// MaxBodyLength is GitHub's limit on an issue, pull request or comment body.
func (c *githubClient) MaxBodyLength() int { return GitHubMaxBodyLength }

// MaxBodyLength is GitLab's limit on a description or note.
func (c *gitlabClient) MaxBodyLength() int { return GitLabMaxBodyLength }

// BodyLimitError is a write the client refused, before sending anything,
// because a text in it is longer than the forge takes. It is
// ErrInvalidRequest.
type BodyLimitError struct {
	// Field is the text refused: body, or comment.
	Field string
	// Length is the text's length in Unicode code points.
	Length int
	// Limit is the forge's limit, in code points.
	Limit int
}

// Error names the field, its length and the limit, never the text.
func (e *BodyLimitError) Error() string {
	return fmt.Sprintf("%s: the %s has %d characters, and the forge takes at most %d", ErrInvalidRequest, e.Field, e.Length, e.Limit)
}

// Unwrap is ErrInvalidRequest: the write was refused before it was sent.
func (e *BodyLimitError) Unwrap() error { return ErrInvalidRequest }

// checkBodyLength is a *BodyLimitError when text, the field of a write, holds
// more code points than limit, and nil otherwise.
func checkBodyLength(field, text string, limit int) error {
	// A text has no more code points than bytes, so a short one is not
	// counted.
	if len(text) <= limit {
		return nil
	}
	if n := utf8.RuneCountInString(text); n > limit {
		return &BodyLimitError{Field: field, Length: n, Limit: limit}
	}
	return nil
}
