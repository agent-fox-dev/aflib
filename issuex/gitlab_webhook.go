package issuex

import (
	"crypto/subtle"
	"slices"
)

// gitlabWebhook is GitLab's webhook scheme: a delivery is GitLab's when it
// carries X-Gitlab-Token, which is the secret itself, so the headers alone
// authenticate it. Its id is Idempotency-Key, else X-Gitlab-Event-UUID, and
// its event name X-Gitlab-Event; gitlabEvents reduces its bodies. A push
// body has no user object and names its sender by user_username.
func gitlabWebhook() *WebhookScheme {
	return &WebhookScheme{
		Header:          "X-Gitlab-Token",
		ByHeader:        true,
		Authenticates:   gitlabTokenAuthenticates,
		IDHeaders:       []string{"Idempotency-Key", "X-Gitlab-Event-UUID"},
		EventHeader:     "X-Gitlab-Event",
		RepositoryField: "project.path_with_namespace",
		SenderFields:    []string{"user.username", "user_username"},
		Events:          gitlabEvents,
	}
}

// gitlabTokenAuthenticates reports whether the token equals the secret,
// compared in constant time; the body plays no part.
func gitlabTokenAuthenticates(token string, _ []byte, secret string) bool {
	return subtle.ConstantTimeCompare([]byte(token), []byte(secret)) == 1
}

// gitlabEvents reduces a GitLab body to the events its event name and action
// map to: Issue Hook, Note Hook on an issue or a merge request, Merge Request
// Hook, Push Hook and Tag Push Hook. Every other event, action or note's
// thread maps to none, Confidential Issue Hook and Pipeline Hook included.
func gitlabEvents(event string, body []byte) ([]Event, error) {
	p, err := decodePayload(body)
	if err != nil {
		return nil, err
	}
	action := p.optionalString("object_attributes.action")
	switch event {
	case "Issue Hook":
		return gitlabIssueEvents(p, action)
	case "Note Hook":
		return gitlabNoteEvents(p)
	case "Merge Request Hook":
		return gitlabMergeRequestEvents(p, action)
	case "Push Hook", "Tag Push Hook":
		return gitlabPushEvents(p)
	}
	return nil, nil
}

// gitlabIssueActions are GitLab's issue actions that map to one issue event
// each, by the neutral action.
var gitlabIssueActions = map[string]string{"open": "opened", "close": "closed", "reopen": "reopened"}

// gitlabIssueEvents are the issue events of an Issue Hook body. GitLab sends
// every edit as update, saying in changes what changed: a new title or
// description is edited, and a label change is a list before and after,
// which gives one unlabeled event per label removed and one labeled event
// per label added, each group in ascending order of name so the events of a
// delivery come in an order that does not depend on the payload's.
func gitlabIssueEvents(p payload, action string) ([]Event, error) {
	neutral, mapped := gitlabIssueActions[action]
	if !mapped && action != "update" {
		return nil, nil
	}
	number, err := p.requiredInt("object_attributes.iid")
	if err != nil {
		return nil, err
	}
	labels := p.names("labels", "title")
	issue := func(action, label string) Event {
		return Event{
			Kind:   EventIssue,
			Action: action,
			Number: number,
			URL:    p.optionalString("object_attributes.url"),
			Title:  p.optionalString("object_attributes.title"),
			Labels: slices.Clone(labels),
			Label:  label,
		}
	}
	if mapped {
		return []Event{issue(neutral, "")}, nil
	}
	var events []Event
	if p.has("changes.title") || p.has("changes.description") {
		events = append(events, issue("edited", ""))
	}
	previous := p.names("changes.labels.previous", "title")
	current := p.names("changes.labels.current", "title")
	for _, label := range missingFrom(previous, current) {
		events = append(events, issue("unlabeled", label))
	}
	for _, label := range missingFrom(current, previous) {
		events = append(events, issue("labeled", label))
	}
	return events, nil
}

// missingFrom is every name of names that is not in other, once each, in
// ascending order.
func missingFrom(names, other []string) []string {
	var out []string
	for _, name := range names {
		if !slices.Contains(other, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// gitlabNoteEvents is the comment event of a Note Hook body on an issue or a
// merge request, numbered by the issue's or the merge request's iid; a note
// on a commit or a snippet maps to none.
func gitlabNoteEvents(p payload) ([]Event, error) {
	var field string
	switch p.optionalString("object_attributes.noteable_type") {
	case "Issue":
		field = "issue.iid"
	case "MergeRequest":
		field = "merge_request.iid"
	default:
		return nil, nil
	}
	number, err := p.requiredInt(field)
	if err != nil {
		return nil, err
	}
	return []Event{{
		Kind:          EventComment,
		Action:        "created",
		Number:        number,
		URL:           p.optionalString("object_attributes.url"),
		OnPullRequest: field == "merge_request.iid",
	}}, nil
}

// gitlabMergeRequestActions are GitLab's merge request actions that map to
// one pull request event each, by the neutral action.
var gitlabMergeRequestActions = map[string]string{"open": "opened", "close": "closed", "reopen": "reopened", "merge": "merged"}

// gitlabMergeRequestEvents is the pull request event of a Merge Request Hook
// body. GitLab sends new commits as update with oldrev, the commit the merge
// request pointed at before, which is synchronize; an update without oldrev
// changed something else and maps to none, as do approvals.
func gitlabMergeRequestEvents(p payload, action string) ([]Event, error) {
	neutral, mapped := gitlabMergeRequestActions[action]
	if action == "update" && p.has("object_attributes.oldrev") {
		neutral, mapped = "synchronize", true
	}
	if !mapped {
		return nil, nil
	}
	number, err := p.requiredInt("object_attributes.iid")
	if err != nil {
		return nil, err
	}
	return []Event{{
		Kind:       EventPullRequest,
		Action:     neutral,
		Number:     number,
		URL:        p.optionalString("object_attributes.url"),
		HeadBranch: p.optionalString("object_attributes.source_branch"),
		BaseBranch: p.optionalString("object_attributes.target_branch"),
	}}, nil
}

// gitlabPushEvents is the push event of a Push Hook or Tag Push Hook body.
func gitlabPushEvents(p payload) ([]Event, error) {
	ref, err := p.requiredString("ref")
	if err != nil {
		return nil, err
	}
	return []Event{{
		Kind:   EventPush,
		Ref:    ref,
		Before: p.optionalString("before"),
		After:  p.optionalString("after"),
	}}, nil
}
