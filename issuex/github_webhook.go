package issuex

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"slices"
)

// githubWebhook is GitHub's webhook scheme: a delivery is GitHub's when it
// carries X-Hub-Signature-256, which signs the body, so the scheme is not
// header-only. Its id is X-GitHub-Delivery and its event name X-GitHub-Event;
// githubEvents reduces its bodies.
func githubWebhook() *WebhookScheme {
	return &WebhookScheme{
		Header:          "X-Hub-Signature-256",
		ByHeader:        false,
		Authenticates:   githubSignatureAuthenticates,
		IDHeaders:       []string{"X-GitHub-Delivery"},
		EventHeader:     "X-GitHub-Event",
		RepositoryField: "repository.full_name",
		SenderFields:    []string{"sender.login"},
		Events:          githubEvents,
	}
}

// githubSignatureAuthenticates reports whether value is "sha256=" and the
// lower-case hex HMAC-SHA256 of the raw body under secret, compared in
// constant time; upper-case hex does not authenticate.
func githubSignatureAuthenticates(value string, body []byte, secret string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(value), []byte(expected))
}

// githubEvents reduces a GitHub body to the event its event name and action
// map to: issues, issue_comment created, pull_request and push. Every other
// event or action, ping included, maps to none.
func githubEvents(event string, body []byte) ([]Event, error) {
	p, err := decodePayload(body)
	if err != nil {
		return nil, err
	}
	action := p.optionalString("action")
	var e Event
	switch {
	case event == "issues" && slices.Contains([]string{"opened", "edited", "closed", "reopened", "labeled", "unlabeled"}, action):
		e, err = githubIssueEvent(p, action)
	case event == "issue_comment" && action == "created":
		e, err = githubCommentEvent(p, action)
	case event == "pull_request" && slices.Contains([]string{"opened", "reopened", "synchronize", "closed"}, action):
		e, err = githubPullRequestEvent(p, action)
	case event == "push":
		e, err = githubPushEvent(p)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return []Event{e}, nil
}

// githubIssueEvent is the issue event of an issues body; a labeled or
// unlabeled one carries the label of the action, which it requires.
func githubIssueEvent(p payload, action string) (Event, error) {
	number, err := p.requiredInt("issue.number")
	if err != nil {
		return Event{}, err
	}
	e := Event{
		Kind:   EventIssue,
		Action: action,
		Number: number,
		URL:    p.optionalString("issue.html_url"),
		Title:  p.optionalString("issue.title"),
		Labels: p.names("issue.labels", "name"),
	}
	if action == "labeled" || action == "unlabeled" {
		if e.Label, err = p.requiredString("label.name"); err != nil {
			return Event{}, err
		}
	}
	return e, nil
}

// githubCommentEvent is the comment event of an issue_comment body. GitHub
// sends a comment on a pull request as one on its issue, which then has a
// pull_request member.
func githubCommentEvent(p payload, action string) (Event, error) {
	number, err := p.requiredInt("issue.number")
	if err != nil {
		return Event{}, err
	}
	return Event{
		Kind:          EventComment,
		Action:        action,
		Number:        number,
		URL:           p.optionalString("comment.html_url"),
		OnPullRequest: p.has("issue.pull_request"),
	}, nil
}

// githubPullRequestEvent is the pull request event of a pull_request body;
// GitHub sends a merge as closed with merged true, which is reported as
// merged.
func githubPullRequestEvent(p payload, action string) (Event, error) {
	number, err := p.requiredInt("pull_request.number")
	if err != nil {
		return Event{}, err
	}
	if action == "closed" && p.optionalBool("pull_request.merged") {
		action = "merged"
	}
	return Event{
		Kind:       EventPullRequest,
		Action:     action,
		Number:     number,
		URL:        p.optionalString("pull_request.html_url"),
		HeadBranch: p.optionalString("pull_request.head.ref"),
		BaseBranch: p.optionalString("pull_request.base.ref"),
	}, nil
}

// githubPushEvent is the push event of a push body, a branch's or a tag's.
func githubPushEvent(p payload) (Event, error) {
	ref, err := p.requiredString("ref")
	if err != nil {
		return Event{}, err
	}
	return Event{
		Kind:   EventPush,
		Ref:    ref,
		Before: p.optionalString("before"),
		After:  p.optionalString("after"),
	}, nil
}
