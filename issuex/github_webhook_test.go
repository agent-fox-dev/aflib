package issuex

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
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
