package issuex

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

const gitlabSecret = "s3cret-token"

// The id is Idempotency-Key's when that header is present, and
// X-Gitlab-Event-UUID's otherwise.
func TestGitLabWebhook_VerifiesTheTokenAndPrefersTheIdempotencyKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []string
		want string
	}{
		{"both id headers", []string{"Idempotency-Key", "k1", "X-Gitlab-Event-UUID", "u1"}, "k1"},
		{"only the event UUID", []string{"X-Gitlab-Event-UUID", "u1"}, "u1"},
		{"only the idempotency key", []string{"Idempotency-Key", "k1"}, "k1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := headers(append([]string{"X-Gitlab-Token", gitlabSecret, "X-Gitlab-Event", "Issue Hook"}, tc.ids...)...)
			d, err := webhookOf(t, ForgeTypeGitLab).Verify(h, nil, gitlabSecret)
			if err != nil || d.ID != tc.want || d.Event != "Issue Hook" {
				t.Errorf("Verify = %+v, %v; want id %q and event Issue Hook", d, err, tc.want)
			}
		})
	}
}

// Every delivery GitLab's scheme cannot authenticate fails the same way,
// before its id or event name is looked at.
func TestGitLabWebhook_RefusesWhatDoesNotVerifyWithOneMessage(t *testing.T) {
	identity := []string{"X-Gitlab-Event", "Issue Hook", "X-Gitlab-Event-UUID", "u1"}
	token := func(values ...string) http.Header {
		var kv []string
		for _, v := range values {
			kv = append(kv, "X-Gitlab-Token", v)
		}
		return headers(append(kv, identity...)...)
	}
	for _, tc := range []struct {
		name   string
		h      http.Header
		secret string
		value  string // the token the delivery gave, which the message must not hold
	}{
		{"no token header", token(), gitlabSecret, ""},
		{"the token twice", token(gitlabSecret, gitlabSecret), gitlabSecret, gitlabSecret},
		{"another token", token("another-token"), gitlabSecret, "another-token"},
		{"a prefix of the secret", token(gitlabSecret[:4]), gitlabSecret, gitlabSecret[:4]},
		{"the secret with a trailing space", token(gitlabSecret + " "), gitlabSecret, gitlabSecret + " "},
		{"an empty secret with an empty token", token(""), "", ""},
		{"no token header and no id", headers("X-Gitlab-Event", "Issue Hook"), gitlabSecret, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := webhookOf(t, ForgeTypeGitLab).Verify(tc.h, []byte(`{}`), tc.secret)
			assertUnverified(t, d, err, tc.secret, tc.value)
		})
	}
}

// A delivery that verifies is still refused without a valid id or event
// name, naming which; the id is checked first.
func TestGitLabWebhook_RefusesAVerifiedDeliveryWithoutIdentity(t *testing.T) {
	signed := func(kv ...string) http.Header {
		return headers(append([]string{"X-Gitlab-Token", gitlabSecret}, kv...)...)
	}
	for _, tc := range []struct {
		name  string
		h     http.Header
		field string // empty when the delivery verifies
	}{
		{"no id header", signed("X-Gitlab-Event", "Issue Hook"), "id"},
		{"an empty id", signed("X-Gitlab-Event-UUID", "", "X-Gitlab-Event", "Issue Hook"), "id"},
		{"an empty idempotency key beside an event UUID", signed("Idempotency-Key", "", "X-Gitlab-Event-UUID", "u1", "X-Gitlab-Event", "Issue Hook"), "id"},
		{"an id of 256 characters", signed("X-Gitlab-Event-UUID", strings.Repeat("a", 256), "X-Gitlab-Event", "Issue Hook"), "id"},
		{"an id with a tab", signed("X-Gitlab-Event-UUID", "a\tb", "X-Gitlab-Event", "Issue Hook"), "id"},
		{"an id with a non-ASCII letter", signed("Idempotency-Key", "é", "X-Gitlab-Event", "Issue Hook"), "id"},
		{"an id with DEL", signed("X-Gitlab-Event-UUID", "a\x7fb", "X-Gitlab-Event", "Issue Hook"), "id"},
		{"no event header", signed("X-Gitlab-Event-UUID", "u1"), "event"},
		{"an empty event header", signed("X-Gitlab-Event-UUID", "u1", "X-Gitlab-Event", ""), "event"},
		{"neither id nor event header", signed(), "id"},
		{"an id of 255 characters", signed("X-Gitlab-Event-UUID", strings.Repeat("a", 255), "X-Gitlab-Event", "Issue Hook"), ""},
		{"an id from space to tilde", signed("Idempotency-Key", "a b~", "X-Gitlab-Event", "Issue Hook"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := webhookOf(t, ForgeTypeGitLab).Verify(tc.h, nil, gitlabSecret)
			if tc.field != "" {
				assertIdentityRefused(t, d, err, tc.field)
				return
			}
			want := tc.h.Get("Idempotency-Key") + tc.h.Get("X-Gitlab-Event-UUID")
			if err != nil || d.ID != want || d.Event != "Issue Hook" {
				t.Errorf("Verify = %+v, %v; want id %q and event Issue Hook", d, err, want)
			}
		})
	}
}

// reduceGitLab reduces body under GitLab's scheme and fails the test unless
// it gives exactly one event, which it returns with the reduction.
func reduceGitLab(t *testing.T, event string, body []byte) (Reduction, Event) {
	t.Helper()
	r, err := webhookOf(t, ForgeTypeGitLab).Reduce(event, body)
	if err != nil {
		t.Fatalf("Reduce(%s) error = %v, want nil", event, err)
	}
	if len(r.Events) != 1 {
		t.Fatalf("Reduce(%s) gave %d events %+v, want one", event, len(r.Events), r.Events)
	}
	return r, r.Events[0]
}

// gitlabLabels is a GitLab list of labels with the titles given, in order.
func gitlabLabels(titles ...string) []any {
	labels := []any{}
	for i, title := range titles {
		labels = append(labels, map[string]any{"id": 300 + i, "title": title, "color": "#428bca"})
	}
	return labels
}

func TestGitLabWebhook_ReducesAnIssueOpenCloseOrReopenToOneIssueEvent(t *testing.T) {
	for _, tc := range []struct{ action, want string }{
		{"open", "opened"},
		{"close", "closed"},
		{"reopen", "reopened"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			_, e := reduceGitLab(t, "Issue Hook", webhookFixture(t, "gitlab_issue_"+tc.action+".json"))
			want := Event{
				Kind:   EventIssue,
				Action: tc.want,
				Number: 23,
				URL:    "https://gitlab.com/g/p/-/issues/23",
				Title:  "A bug",
				Labels: []string{"bug"},
			}
			if !eventsEqual(e, want) {
				t.Errorf("Reduce(Issue Hook %s) = %+v, want %+v", tc.action, e, want)
			}
		})
	}
	// The labels come in the body's order, not sorted.
	body := editedBody(t, webhookFixture(t, "gitlab_issue_open.json"), func(m map[string]any) {
		m["labels"] = gitlabLabels("p1", "bug")
	})
	if _, e := reduceGitLab(t, "Issue Hook", body); !slices.Equal(e.Labels, []string{"p1", "bug"}) {
		t.Errorf("Reduce gave labels %v, want the body's order [p1 bug]", e.Labels)
	}
}

// An update says what changed: edited for a new title or description, then
// one unlabeled event per label removed and one labeled event per label
// added, each group in ascending order of name.
func TestGitLabWebhook_ReducesAnIssueUpdateToEditedThenLabelEvents(t *testing.T) {
	labelChange := func(previous, current []string) map[string]any {
		return map[string]any{"previous": gitlabLabels(previous...), "current": gitlabLabels(current...)}
	}
	text := map[string]any{"previous": "Bug", "current": "A bug"}
	for _, tc := range []struct {
		name    string
		changes map[string]any
		want    []string // action, then label after a space when it has one
	}{
		{"title only", map[string]any{"title": text}, []string{"edited"}},
		{"description only", map[string]any{"description": text}, []string{"edited"}},
		{"labels only", map[string]any{"labels": labelChange([]string{"bug", "zeta", "alpha"}, []string{"bug", "new", "also"})},
			[]string{"unlabeled alpha", "unlabeled zeta", "labeled also", "labeled new"}},
		{"title and labels", map[string]any{"title": text, "labels": labelChange([]string{"a"}, []string{"b"})},
			[]string{"edited", "unlabeled a", "labeled b"}},
		{"assignees only", map[string]any{"assignees": map[string]any{"previous": []any{}, "current": []any{map[string]any{"username": "ada"}}}}, nil},
		{"labels the same before and after", map[string]any{"labels": labelChange([]string{"a"}, []string{"a"})}, nil},
		{"a title of null", map[string]any{"title": nil}, nil},
		{"no changes", map[string]any{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := editedBody(t, webhookFixture(t, "gitlab_issue_update.json"), func(m map[string]any) {
				m["changes"] = tc.changes
			})
			r, err := webhookOf(t, ForgeTypeGitLab).Reduce("Issue Hook", body)
			if err != nil {
				t.Fatalf("Reduce(Issue Hook update) error = %v, want nil", err)
			}
			var got []string
			for _, e := range r.Events {
				got = append(got, strings.TrimSpace(e.Action+" "+e.Label))
				want := Event{
					Kind:   EventIssue,
					Action: e.Action,
					Number: 23,
					URL:    "https://gitlab.com/g/p/-/issues/23",
					Title:  "A bug",
					Labels: []string{"bug"},
					Label:  e.Label,
				}
				if !eventsEqual(e, want) {
					t.Errorf("Reduce(Issue Hook update) gave %+v, want the issue's number, URL, title and labels: %+v", e, want)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("Reduce(Issue Hook update) gave events %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGitLabWebhook_ReducesANoteOnAnIssueOrMergeRequestToOneCommentEvent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fixture string
		number  int
		url     string
		onMR    bool
	}{
		{"a note on an issue", "gitlab_note_issue.json", 23, "https://gitlab.com/g/p/-/issues/23#note_1241", false},
		{"a note on a merge request", "gitlab_note_merge_request.json", 5, "https://gitlab.com/g/p/-/merge_requests/5#note_1242", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e := reduceGitLab(t, "Note Hook", webhookFixture(t, tc.fixture))
			want := Event{Kind: EventComment, Action: "created", Number: tc.number, URL: tc.url, OnPullRequest: tc.onMR}
			if !eventsEqual(e, want) {
				t.Errorf("Reduce(Note Hook) = %+v, want %+v", e, want)
			}
		})
	}
}

func TestGitLabWebhook_ReducesAMergeRequestActionToOnePullRequestEvent(t *testing.T) {
	for _, tc := range []struct{ action, want string }{
		{"open", "opened"},
		{"close", "closed"},
		{"reopen", "reopened"},
		{"merge", "merged"},
		{"update", "synchronize"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			_, e := reduceGitLab(t, "Merge Request Hook", webhookFixture(t, "gitlab_merge_request_"+tc.action+".json"))
			want := Event{
				Kind:       EventPullRequest,
				Action:     tc.want,
				Number:     5,
				URL:        "https://gitlab.com/g/p/-/merge_requests/5",
				HeadBranch: "feature/x",
				BaseBranch: "main",
			}
			if !eventsEqual(e, want) {
				t.Errorf("Reduce(Merge Request Hook %s) = %+v, want %+v", tc.action, e, want)
			}
		})
	}
}

func TestGitLabWebhook_ReducesAPushOrTagPushToOnePushEvent(t *testing.T) {
	for _, tc := range []struct {
		event, fixture, ref, before string
	}{
		{"Push Hook", "gitlab_push.json", "refs/heads/main", "aaa"},
		{"Tag Push Hook", "gitlab_tag_push.json", "refs/tags/v1", "0000000000000000000000000000000000000000"},
	} {
		t.Run(tc.event, func(t *testing.T) {
			_, e := reduceGitLab(t, tc.event, webhookFixture(t, tc.fixture))
			want := Event{Kind: EventPush, Ref: tc.ref, Before: tc.before, After: "bbb"}
			if !eventsEqual(e, want) {
				t.Errorf("Reduce(%s) = %+v, want %+v", tc.event, e, want)
			}
		})
	}
}

// The repository and the sender are what the body names, spelt as it spells
// them, the sender of a push from user_username; a body that names neither
// still reduces.
func TestGitLabWebhook_GivesTheRepositoryAndSenderTheBodyNames(t *testing.T) {
	for _, tc := range []struct {
		name               string
		event              string
		body               []byte
		repository, sender string
	}{
		{"an issue body naming both", "Issue Hook", editedBody(t, webhookFixture(t, "gitlab_issue_open.json"), func(m map[string]any) {
			object(t, m, "project")["path_with_namespace"] = "g/sub/p"
		}), "g/sub/p", "ada"},
		{"a push body naming its sender by user_username", "Push Hook", webhookFixture(t, "gitlab_push.json"), "g/p", "ada"},
		{"a push body without project and user", "Push Hook", editedBody(t, webhookFixture(t, "gitlab_push.json"), func(m map[string]any) {
			delete(m, "project")
			delete(m, "user_username")
		}), "", ""},
		{"a merge request body whose project and user are of another type", "Merge Request Hook", editedBody(t, webhookFixture(t, "gitlab_merge_request_open.json"), func(m map[string]any) {
			m["project"] = "g/p"
			object(t, m, "user")["username"] = 1
		}), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := reduceGitLab(t, tc.event, tc.body)
			if r.Repository != tc.repository || r.Sender != tc.sender {
				t.Errorf("Reduce gave repository %q, sender %q; want %q, %q", r.Repository, r.Sender, tc.repository, tc.sender)
			}
		})
	}
}

// An event, or an event's action or note's thread, that GitLab's mapping
// does not name reduces to no events, with the repository and the sender of
// the body.
func TestGitLabWebhook_ReducesAnUnmappedEventOrActionToNoEvents(t *testing.T) {
	edit := func(fixture string, f func(map[string]any)) []byte {
		return editedBody(t, webhookFixture(t, fixture), f)
	}
	attributes := func(member string, v any) func(map[string]any) {
		return func(m map[string]any) { object(t, m, "object_attributes")[member] = v }
	}
	const named = `"project":{"path_with_namespace":"g/p"},"user":{"username":"ada"}`
	for _, tc := range []struct {
		name  string
		event string
		body  []byte
	}{
		{"Pipeline Hook", "Pipeline Hook", []byte(`{"object_kind":"pipeline","object_attributes":{"id":31,"status":"success"},` + named + `}`)},
		{"Confidential Issue Hook", "Confidential Issue Hook", webhookFixture(t, "gitlab_issue_open.json")},
		{"Note Hook on a commit", "Note Hook", edit("gitlab_note_issue.json", attributes("noteable_type", "Commit"))},
		{"Note Hook on a snippet", "Note Hook", edit("gitlab_note_issue.json", attributes("noteable_type", "Snippet"))},
		{"Note Hook without a noteable type", "Note Hook", edit("gitlab_note_issue.json", func(m map[string]any) {
			delete(object(t, m, "object_attributes"), "noteable_type")
		})},
		{"Merge Request Hook update without oldrev", "Merge Request Hook", edit("gitlab_merge_request_update.json", func(m map[string]any) {
			delete(object(t, m, "object_attributes"), "oldrev")
		})},
		{"Merge Request Hook update with a null oldrev", "Merge Request Hook", edit("gitlab_merge_request_update.json", attributes("oldrev", nil))},
		{"Merge Request Hook approved", "Merge Request Hook", edit("gitlab_merge_request_open.json", attributes("action", "approved"))},
		{"Issue Hook with no action", "Issue Hook", edit("gitlab_issue_open.json", func(m map[string]any) {
			delete(object(t, m, "object_attributes"), "action")
		})},
		{"Issue Hook with another action", "Issue Hook", edit("gitlab_issue_open.json", attributes("action", "move"))},
		{"an empty event name", "", webhookFixture(t, "gitlab_issue_open.json")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := webhookOf(t, ForgeTypeGitLab).Reduce(tc.event, tc.body)
			if err != nil || len(r.Events) != 0 {
				t.Fatalf("Reduce(%q) = %+v, %v; want no events and no error", tc.event, r, err)
			}
			if r.Repository != "g/p" || r.Sender != "ada" {
				t.Errorf("Reduce(%q) gave repository %q, sender %q; want g/p, ada", tc.event, r.Repository, r.Sender)
			}
		})
	}
}

// A mapped body without a field its mapping requires, or with that field of
// another JSON type, is refused, naming the field.
func TestGitLabWebhook_RefusesABodyWithoutARequiredField(t *testing.T) {
	edit := func(fixture string, f func(map[string]any)) []byte {
		return editedBody(t, webhookFixture(t, fixture), f)
	}
	setIID := func(v any) func(map[string]any) {
		return func(m map[string]any) { object(t, m, "object_attributes")["iid"] = v }
	}
	for _, tc := range []struct {
		name  string
		event string
		body  []byte
		field string
	}{
		{"Issue Hook open without iid", "Issue Hook", edit("gitlab_issue_open.json", func(m map[string]any) {
			delete(object(t, m, "object_attributes"), "iid")
		}), "object_attributes.iid"},
		{"Issue Hook close with a fractional iid", "Issue Hook", edit("gitlab_issue_close.json", setIID(json.RawMessage("23.5"))), "object_attributes.iid"},
		{"Issue Hook update with a string iid", "Issue Hook", edit("gitlab_issue_update.json", setIID("23")), "object_attributes.iid"},
		{"Note Hook on an issue without issue.iid", "Note Hook", edit("gitlab_note_issue.json", func(m map[string]any) {
			delete(object(t, m, "issue"), "iid")
		}), "issue.iid"},
		{"Note Hook on a merge request without merge_request.iid", "Note Hook", edit("gitlab_note_merge_request.json", func(m map[string]any) {
			delete(m, "merge_request")
		}), "merge_request.iid"},
		{"Merge Request Hook merge with iid five", "Merge Request Hook", edit("gitlab_merge_request_merge.json", setIID("five")), "object_attributes.iid"},
		{"Merge Request Hook update with a null iid", "Merge Request Hook", edit("gitlab_merge_request_update.json", setIID(nil)), "object_attributes.iid"},
		{"Push Hook without ref", "Push Hook", edit("gitlab_push.json", func(m map[string]any) { delete(m, "ref") }), "ref"},
		{"Tag Push Hook with a numeric ref", "Tag Push Hook", edit("gitlab_tag_push.json", func(m map[string]any) { m["ref"] = 1 }), "ref"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := webhookOf(t, ForgeTypeGitLab).Reduce(tc.event, tc.body)
			assertMalformed(t, r, err, tc.field)
		})
	}
}

// A field the mapping does not require that is absent, or of another JSON
// type, leaves its event field empty.
func TestGitLabWebhook_LeavesAFieldTheMappingDoesNotRequireEmpty(t *testing.T) {
	edit := func(fixture string, f func(map[string]any)) []byte {
		return editedBody(t, webhookFixture(t, fixture), f)
	}
	for _, tc := range []struct {
		name  string
		event string
		body  []byte
		want  Event
	}{
		{"an issue without title, URL or labels", "Issue Hook", edit("gitlab_issue_open.json", func(m map[string]any) {
			attrs := object(t, m, "object_attributes")
			delete(attrs, "title")
			delete(attrs, "url")
			delete(m, "labels")
		}), Event{Kind: EventIssue, Action: "opened", Number: 23}},
		{"an issue whose title is a number and labels an object", "Issue Hook", edit("gitlab_issue_reopen.json", func(m map[string]any) {
			object(t, m, "object_attributes")["title"] = 1
			m["labels"] = map[string]any{"title": "bug"}
		}), Event{Kind: EventIssue, Action: "reopened", Number: 23, URL: "https://gitlab.com/g/p/-/issues/23"}},
		{"a note without its URL", "Note Hook", edit("gitlab_note_issue.json", func(m map[string]any) {
			delete(object(t, m, "object_attributes"), "url")
		}), Event{Kind: EventComment, Action: "created", Number: 23}},
		{"a merge request without URL or branches", "Merge Request Hook", edit("gitlab_merge_request_open.json", func(m map[string]any) {
			attrs := object(t, m, "object_attributes")
			delete(attrs, "url")
			delete(attrs, "source_branch")
			attrs["target_branch"] = 1
		}), Event{Kind: EventPullRequest, Action: "opened", Number: 5}},
		{"a push without before or after", "Push Hook", edit("gitlab_push.json", func(m map[string]any) {
			delete(m, "before")
			m["after"] = nil
		}), Event{Kind: EventPush, Ref: "refs/heads/main"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e := reduceGitLab(t, tc.event, tc.body)
			if !eventsEqual(e, tc.want) {
				t.Errorf("Reduce(%s) = %+v, want %+v", tc.event, e, tc.want)
			}
		})
	}
}

// No text is cut and no label event dropped: an update adding 150 labels
// gives 150 labeled events, in name order, each with the whole title.
func TestGitLabWebhook_PassesEveryTextAndLabelEventThroughWhole(t *testing.T) {
	added := make([]string, 150)
	for i := range added {
		added[i] = fmt.Sprintf("label-%03d", 149-i) // the body's order is the reverse of name order
	}
	title := strings.Repeat("é", 150)
	body := editedBody(t, webhookFixture(t, "gitlab_issue_update.json"), func(m map[string]any) {
		object(t, m, "object_attributes")["title"] = title
		m["labels"] = gitlabLabels(added...)
		m["changes"] = map[string]any{"labels": map[string]any{"previous": gitlabLabels(), "current": gitlabLabels(added...)}}
	})
	r, err := webhookOf(t, ForgeTypeGitLab).Reduce("Issue Hook", body)
	if err != nil {
		t.Fatalf("Reduce(Issue Hook update) error = %v, want nil", err)
	}
	if len(r.Events) != 150 {
		t.Fatalf("Reduce gave %d events, want 150 labeled events", len(r.Events))
	}
	for i, e := range r.Events {
		if want := fmt.Sprintf("label-%03d", i); e.Action != "labeled" || e.Label != want {
			t.Errorf("event %d is %s %q, want labeled %q", i, e.Action, e.Label, want)
		}
		if len(e.Title) != 300 || e.Title != title || len(e.Labels) != 150 {
			t.Errorf("event %d has a title of %d bytes and %d labels, want the body's 300 bytes and 150", i, len(e.Title), len(e.Labels))
		}
	}
}
