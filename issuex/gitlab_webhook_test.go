package issuex

import (
	"net/http"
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
