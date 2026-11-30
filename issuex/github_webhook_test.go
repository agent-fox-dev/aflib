package issuex

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// GitHub's documented test vector of a webhook signature.
const (
	githubVectorSecret    = "It's a Secret to Everybody"
	githubVectorBody      = "Hello, World!"
	githubVectorSignature = "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17"
)

// githubSignature is the X-Hub-Signature-256 value of body under secret.
func githubSignature(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestGitHubWebhook_VerifiesTheDocumentedTestVector(t *testing.T) {
	h := headers(
		"X-Hub-Signature-256", githubVectorSignature,
		"X-GitHub-Delivery", "72d3162e-cc78-11e3-81ab-4c9367dc0958",
		"X-GitHub-Event", "issues",
	)
	d, err := webhookOf(t, ForgeTypeGitHub).Verify(h, []byte(githubVectorBody), githubVectorSecret)
	if err != nil {
		t.Fatalf("Verify(the test vector) error = %v, want nil", err)
	}
	if d.ID != "72d3162e-cc78-11e3-81ab-4c9367dc0958" || d.Event != "issues" {
		t.Errorf("Verify(the test vector) = %+v, want the id and event of the headers", d)
	}
}

// Every delivery GitHub's scheme cannot authenticate fails the same way,
// before its id or event name is looked at.
func TestGitHubWebhook_RefusesWhatDoesNotVerifyWithOneMessage(t *testing.T) {
	const delivery, event = "72d3162e-cc78-11e3-81ab-4c9367dc0958", "issues"
	valid := githubVectorSignature
	identity := []string{"X-GitHub-Delivery", delivery, "X-GitHub-Event", event}
	for _, tc := range []struct {
		name   string
		h      http.Header
		body   string
		secret string
		value  string // the signature the delivery gave, which the message must not hold
	}{
		{"no signature header", headers(identity...), githubVectorBody, githubVectorSecret, ""},
		{"the valid header twice", headers(append([]string{"X-Hub-Signature-256", valid, "X-Hub-Signature-256", valid}, identity...)...), githubVectorBody, githubVectorSecret, valid},
		{"the hex in upper case", headers(append([]string{"X-Hub-Signature-256", "sha256=" + strings.ToUpper(strings.TrimPrefix(valid, "sha256="))}, identity...)...), githubVectorBody, githubVectorSecret, strings.ToUpper(strings.TrimPrefix(valid, "sha256="))},
		{"no sha256= prefix", headers(append([]string{"X-Hub-Signature-256", strings.TrimPrefix(valid, "sha256=")}, identity...)...), githubVectorBody, githubVectorSecret, strings.TrimPrefix(valid, "sha256=")},
		{"the signature of another secret", headers(append([]string{"X-Hub-Signature-256", githubSignature("another secret", githubVectorBody)}, identity...)...), githubVectorBody, githubVectorSecret, githubSignature("another secret", githubVectorBody)},
		{"the valid signature with one body byte changed", headers(append([]string{"X-Hub-Signature-256", valid}, identity...)...), "Hello, World?", githubVectorSecret, valid},
		{"a valid signature under an empty secret", headers(append([]string{"X-Hub-Signature-256", githubSignature("", githubVectorBody)}, identity...)...), githubVectorBody, "", githubSignature("", githubVectorBody)},
		{"a wrong signature and no delivery header", headers("X-Hub-Signature-256", "sha256=00", "X-GitHub-Event", event), githubVectorBody, githubVectorSecret, "sha256=00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := webhookOf(t, ForgeTypeGitHub).Verify(tc.h, []byte(tc.body), tc.secret)
			assertUnverified(t, d, err, tc.secret, tc.value)
		})
	}
}

// A delivery that verifies is still refused without a valid id or event
// name, naming which; the id is checked first.
func TestGitHubWebhook_RefusesAVerifiedDeliveryWithoutIdentity(t *testing.T) {
	signed := func(kv ...string) http.Header {
		return headers(append([]string{"X-Hub-Signature-256", githubVectorSignature}, kv...)...)
	}
	for _, tc := range []struct {
		name  string
		h     http.Header
		field string // empty when the delivery verifies
	}{
		{"no id header", signed("X-GitHub-Event", "issues"), "id"},
		{"an empty id", signed("X-GitHub-Delivery", "", "X-GitHub-Event", "issues"), "id"},
		{"an id of 256 characters", signed("X-GitHub-Delivery", strings.Repeat("a", 256), "X-GitHub-Event", "issues"), "id"},
		{"an id with a tab", signed("X-GitHub-Delivery", "a\tb", "X-GitHub-Event", "issues"), "id"},
		{"an id with a non-ASCII letter", signed("X-GitHub-Delivery", "é", "X-GitHub-Event", "issues"), "id"},
		{"an id with DEL", signed("X-GitHub-Delivery", "a\x7fb", "X-GitHub-Event", "issues"), "id"},
		{"no event header", signed("X-GitHub-Delivery", "d1"), "event"},
		{"an empty event header", signed("X-GitHub-Delivery", "d1", "X-GitHub-Event", ""), "event"},
		{"neither id nor event header", signed(), "id"},
		{"an id of 255 characters", signed("X-GitHub-Delivery", strings.Repeat("a", 255), "X-GitHub-Event", "issues"), ""},
		{"an id from space to tilde", signed("X-GitHub-Delivery", "a b~", "X-GitHub-Event", "issues"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := webhookOf(t, ForgeTypeGitHub).Verify(tc.h, []byte(githubVectorBody), githubVectorSecret)
			if tc.field != "" {
				assertIdentityRefused(t, d, err, tc.field)
				return
			}
			if err != nil || d.ID != tc.h.Get("X-GitHub-Delivery") || d.Event != "issues" {
				t.Errorf("Verify = %+v, %v; want the delivery's id and event", d, err)
			}
		})
	}
}

// reduceGitHub reduces body under GitHub's scheme and fails the test unless
// it gives exactly one event, which it returns with the reduction.
func reduceGitHub(t *testing.T, event string, body []byte) (Reduction, Event) {
	t.Helper()
	r, err := webhookOf(t, ForgeTypeGitHub).Reduce(event, body)
	if err != nil {
		t.Fatalf("Reduce(%s) error = %v, want nil", event, err)
	}
	if len(r.Events) != 1 {
		t.Fatalf("Reduce(%s) gave %d events %+v, want one", event, len(r.Events), r.Events)
	}
	return r, r.Events[0]
}

func TestGitHubWebhook_ReducesAnIssuesActionToOneIssueEvent(t *testing.T) {
	for _, tc := range []struct {
		action string
		label  string
	}{
		{"opened", ""},
		{"edited", ""},
		{"closed", ""},
		{"reopened", ""},
		{"labeled", "p1"},
		{"unlabeled", "p1"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			_, e := reduceGitHub(t, "issues", webhookFixture(t, "github_issues_"+tc.action+".json"))
			want := Event{
				Kind:   EventIssue,
				Action: tc.action,
				Number: 42,
				URL:    "https://github.com/o/r/issues/42",
				Title:  "A bug",
				Labels: []string{"bug", "p1"},
				Label:  tc.label,
			}
			if !eventsEqual(e, want) {
				t.Errorf("Reduce(issues %s) = %+v, want %+v", tc.action, e, want)
			}
		})
	}
}

// eventsEqual reports whether two events are equal, field by field; no
// labels and an empty list of labels are equal.
func eventsEqual(a, b Event) bool {
	if !slices.Equal(a.Labels, b.Labels) {
		return false
	}
	a.Labels, b.Labels = nil, nil
	return reflect.DeepEqual(a, b)
}

func TestGitHubWebhook_ReducesACreatedCommentToOneCommentEvent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fixture string
		number  int
		url     string
		onPR    bool
	}{
		{"a comment on an issue", "github_issue_comment_created.json", 42, "https://github.com/o/r/issues/42#issuecomment-1001", false},
		{"a comment on a pull request", "github_issue_comment_created_on_pull_request.json", 7, "https://github.com/o/r/pull/7#issuecomment-1002", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e := reduceGitHub(t, "issue_comment", webhookFixture(t, tc.fixture))
			want := Event{Kind: EventComment, Action: "created", Number: tc.number, URL: tc.url, OnPullRequest: tc.onPR}
			if !eventsEqual(e, want) {
				t.Errorf("Reduce(issue_comment created) = %+v, want %+v", e, want)
			}
		})
	}
	// A pull_request member of null is no pull request.
	body := editedBody(t, webhookFixture(t, "github_issue_comment_created.json"), func(m map[string]any) {
		object(t, m, "issue")["pull_request"] = nil
	})
	if _, e := reduceGitHub(t, "issue_comment", body); e.OnPullRequest {
		t.Errorf("Reduce(a comment whose issue.pull_request is null) gave OnPullRequest true, want false")
	}
}

func TestGitHubWebhook_ReducesAPullRequestActionToOnePullRequestEvent(t *testing.T) {
	withoutMerged := editedBody(t, webhookFixture(t, "github_pull_request_closed.json"), func(m map[string]any) {
		delete(object(t, m, "pull_request"), "merged")
	})
	for _, tc := range []struct {
		name string
		body []byte
		want string
	}{
		{"opened", webhookFixture(t, "github_pull_request_opened.json"), "opened"},
		{"reopened", webhookFixture(t, "github_pull_request_reopened.json"), "reopened"},
		{"synchronize", webhookFixture(t, "github_pull_request_synchronize.json"), "synchronize"},
		{"closed and not merged", webhookFixture(t, "github_pull_request_closed.json"), "closed"},
		{"closed and merged", webhookFixture(t, "github_pull_request_closed_merged.json"), "merged"},
		{"closed with no merged member", withoutMerged, "closed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e := reduceGitHub(t, "pull_request", tc.body)
			want := Event{
				Kind:       EventPullRequest,
				Action:     tc.want,
				Number:     7,
				URL:        "https://github.com/o/r/pull/7",
				HeadBranch: "feature/x",
				BaseBranch: "main",
			}
			if !eventsEqual(e, want) {
				t.Errorf("Reduce(pull_request %s) = %+v, want %+v", tc.name, e, want)
			}
		})
	}
}

func TestGitHubWebhook_ReducesAPushToOnePushEvent(t *testing.T) {
	tag := editedBody(t, webhookFixture(t, "github_push.json"), func(m map[string]any) {
		m["ref"] = "refs/tags/v1"
	})
	for _, tc := range []struct {
		name string
		body []byte
		ref  string
	}{
		{"a branch push", webhookFixture(t, "github_push.json"), "refs/heads/main"},
		{"a tag push", tag, "refs/tags/v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e := reduceGitHub(t, "push", tc.body)
			want := Event{Kind: EventPush, Ref: tc.ref, Before: "aaa", After: "bbb"}
			if !eventsEqual(e, want) {
				t.Errorf("Reduce(push) = %+v, want %+v", e, want)
			}
		})
	}
}

// The repository and the sender are what the body names, spelt as it spells
// them; a body that names neither still reduces.
func TestGitHubWebhook_GivesTheRepositoryAndSenderTheBodyNames(t *testing.T) {
	opened := webhookFixture(t, "github_issues_opened.json")
	for _, tc := range []struct {
		name               string
		event              string
		body               []byte
		repository, sender string
	}{
		{"an issues body naming both", "issues", editedBody(t, opened, func(m map[string]any) {
			object(t, m, "repository")["full_name"] = "Octo/Repo"
		}), "Octo/Repo", "ada"},
		{"an issues body without a repository", "issues", editedBody(t, opened, func(m map[string]any) {
			delete(m, "repository")
		}), "", "ada"},
		{"a push body without a sender", "push", editedBody(t, webhookFixture(t, "github_push.json"), func(m map[string]any) {
			delete(m, "sender")
		}), "o/r", ""},
		{"a body whose repository and sender are of another type", "issues", editedBody(t, opened, func(m map[string]any) {
			object(t, m, "repository")["full_name"] = 5
			m["sender"] = "ada"
		}), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := reduceGitHub(t, tc.event, tc.body)
			if r.Repository != tc.repository || r.Sender != tc.sender {
				t.Errorf("Reduce gave repository %q, sender %q; want %q, %q", r.Repository, r.Sender, tc.repository, tc.sender)
			}
		})
	}
}

// An event, or an event's action, that GitHub's mapping does not name
// reduces to no events, with the repository and the sender of the body.
func TestGitHubWebhook_ReducesAnUnmappedEventOrActionToNoEvents(t *testing.T) {
	withAction := func(fixture, action string) []byte {
		return editedBody(t, webhookFixture(t, fixture), func(m map[string]any) { m["action"] = action })
	}
	const named = `"repository":{"full_name":"o/r"},"sender":{"login":"ada"}`
	for _, tc := range []struct {
		name  string
		event string
		body  []byte
	}{
		{"ping", "ping", []byte(`{"zen":"Keep it logically awesome.","hook_id":1,` + named + `}`)},
		{"issue_comment edited", "issue_comment", withAction("github_issue_comment_created.json", "edited")},
		{"issue_comment deleted", "issue_comment", withAction("github_issue_comment_created.json", "deleted")},
		{"issues assigned", "issues", withAction("github_issues_opened.json", "assigned")},
		{"issues without an action", "issues", editedBody(t, webhookFixture(t, "github_issues_opened.json"), func(m map[string]any) { delete(m, "action") })},
		{"pull_request labeled", "pull_request", withAction("github_pull_request_opened.json", "labeled")},
		{"star created", "star", []byte(`{"action":"created","starred_at":"2026-11-30T12:00:00Z",` + named + `}`)},
		{"an empty event name", "", webhookFixture(t, "github_issues_opened.json")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := webhookOf(t, ForgeTypeGitHub).Reduce(tc.event, tc.body)
			if err != nil || len(r.Events) != 0 {
				t.Fatalf("Reduce(%q) = %+v, %v; want no events and no error", tc.event, r, err)
			}
			if r.Repository != "o/r" || r.Sender != "ada" {
				t.Errorf("Reduce(%q) gave repository %q, sender %q; want o/r, ada", tc.event, r.Repository, r.Sender)
			}
		})
	}
}

// A mapped body without a field its mapping requires, or with that field of
// another JSON type, is refused, naming the field.
func TestGitHubWebhook_RefusesABodyWithoutARequiredField(t *testing.T) {
	edit := func(fixture string, f func(map[string]any)) []byte {
		return editedBody(t, webhookFixture(t, fixture), f)
	}
	setIssueNumber := func(v any) func(map[string]any) {
		return func(m map[string]any) { object(t, m, "issue")["number"] = v }
	}
	for _, tc := range []struct {
		name  string
		event string
		body  []byte
		field string
	}{
		{"issues opened without issue", "issues", edit("github_issues_opened.json", func(m map[string]any) { delete(m, "issue") }), "issue.number"},
		{"issues opened with a string number", "issues", edit("github_issues_opened.json", setIssueNumber("42")), "issue.number"},
		{"issues opened with a fractional number", "issues", edit("github_issues_opened.json", setIssueNumber(json.RawMessage("4.5"))), "issue.number"},
		{"issues opened with a null number", "issues", edit("github_issues_opened.json", setIssueNumber(nil)), "issue.number"},
		{"issues opened whose issue is an array", "issues", edit("github_issues_opened.json", func(m map[string]any) { m["issue"] = []any{} }), "issue.number"},
		{"issues labeled without label", "issues", edit("github_issues_labeled.json", func(m map[string]any) { delete(m, "label") }), "label.name"},
		{"issues unlabeled with a numeric label name", "issues", edit("github_issues_unlabeled.json", func(m map[string]any) { object(t, m, "label")["name"] = 7 }), "label.name"},
		{"issue_comment created without issue.number", "issue_comment", edit("github_issue_comment_created.json", func(m map[string]any) { delete(object(t, m, "issue"), "number") }), "issue.number"},
		{"pull_request opened without pull_request.number", "pull_request", edit("github_pull_request_opened.json", func(m map[string]any) { delete(object(t, m, "pull_request"), "number") }), "pull_request.number"},
		{"push without ref", "push", edit("github_push.json", func(m map[string]any) { delete(m, "ref") }), "ref"},
		{"push with a numeric ref", "push", edit("github_push.json", func(m map[string]any) { m["ref"] = 5 }), "ref"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := webhookOf(t, ForgeTypeGitHub).Reduce(tc.event, tc.body)
			assertMalformed(t, r, err, tc.field)
		})
	}
}

// A field the mapping does not require that is absent, or of another JSON
// type, leaves its event field empty.
func TestGitHubWebhook_LeavesAFieldTheMappingDoesNotRequireEmpty(t *testing.T) {
	edit := func(fixture string, f func(map[string]any)) []byte {
		return editedBody(t, webhookFixture(t, fixture), f)
	}
	for _, tc := range []struct {
		name  string
		event string
		body  []byte
		want  Event
	}{
		{"an issue without title, URL or labels", "issues", edit("github_issues_opened.json", func(m map[string]any) {
			issue := object(t, m, "issue")
			delete(issue, "title")
			delete(issue, "html_url")
			delete(issue, "labels")
		}), Event{Kind: EventIssue, Action: "opened", Number: 42}},
		{"an issue whose title is a number and labels an object", "issues", edit("github_issues_edited.json", func(m map[string]any) {
			issue := object(t, m, "issue")
			issue["title"] = 1
			issue["labels"] = map[string]any{"name": "bug"}
		}), Event{Kind: EventIssue, Action: "edited", Number: 42, URL: "https://github.com/o/r/issues/42"}},
		{"a comment without its comment", "issue_comment", edit("github_issue_comment_created.json", func(m map[string]any) {
			delete(m, "comment")
		}), Event{Kind: EventComment, Action: "created", Number: 42}},
		{"a pull request without URL, head or base", "pull_request", edit("github_pull_request_opened.json", func(m map[string]any) {
			pr := object(t, m, "pull_request")
			delete(pr, "html_url")
			delete(pr, "head")
			pr["base"] = "main"
		}), Event{Kind: EventPullRequest, Action: "opened", Number: 7}},
		{"a closed pull request whose merged is a string", "pull_request", edit("github_pull_request_closed_merged.json", func(m map[string]any) {
			object(t, m, "pull_request")["merged"] = "true"
		}), Event{Kind: EventPullRequest, Action: "closed", Number: 7, URL: "https://github.com/o/r/pull/7", HeadBranch: "feature/x", BaseBranch: "main"}},
		{"a push without before or after", "push", edit("github_push.json", func(m map[string]any) {
			delete(m, "before")
			m["after"] = nil
		}), Event{Kind: EventPush, Ref: "refs/heads/main"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e := reduceGitHub(t, tc.event, tc.body)
			if !eventsEqual(e, tc.want) {
				t.Errorf("Reduce(%s) = %+v, want %+v", tc.event, e, tc.want)
			}
		})
	}
}

// No text is cut: a label, a title, a URL and a ref of any length come
// through byte for byte.
func TestGitHubWebhook_PassesEveryTextThroughWhole(t *testing.T) {
	long := func(n int) string { return strings.Repeat("é", n/2) }
	label, title, url := long(2000), long(300), "https://github.com/o/r/issues/42?"+long(4000)
	labeled := editedBody(t, webhookFixture(t, "github_issues_labeled.json"), func(m map[string]any) {
		object(t, m, "label")["name"] = label
		issue := object(t, m, "issue")
		issue["title"] = title
		issue["html_url"] = url
		issue["labels"] = []any{map[string]any{"name": "bug"}, map[string]any{"name": label}}
	})
	_, e := reduceGitHub(t, "issues", labeled)
	if len(e.Label) != 2000 || e.Label != label {
		t.Errorf("Reduce gave a label of %d bytes, want the body's 2,000", len(e.Label))
	}
	if e.Title != title || e.URL != url || !slices.Equal(e.Labels, []string{"bug", label}) {
		t.Errorf("Reduce gave a title of %d bytes, a URL of %d and labels of %v bytes; want the body's %d, %d and [3 2000]",
			len(e.Title), len(e.URL), labelLengths(e.Labels), len(title), len(url))
	}
	ref := "refs/heads/" + long(1000)
	pushed := editedBody(t, webhookFixture(t, "github_push.json"), func(m map[string]any) { m["ref"] = ref })
	if _, e := reduceGitHub(t, "push", pushed); e.Ref != ref {
		t.Errorf("Reduce gave a ref of %d bytes, want the body's %d", len(e.Ref), len(ref))
	}
}

// labelLengths is the length of each label, in bytes.
func labelLengths(labels []string) []int {
	n := make([]int, len(labels))
	for i, l := range labels {
		n[i] = len(l)
	}
	return n
}
