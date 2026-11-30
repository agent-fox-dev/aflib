package issuex

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// webhookOf is the webhook scheme of a registered forge.
func webhookOf(t *testing.T, name ForgeType) *WebhookScheme {
	t.Helper()
	f, ok := registered(name)
	if !ok {
		t.Fatalf("%s is not registered", name)
	}
	return f.Webhook
}

// headers builds headers from name and value pairs, adding each as given, so
// a name may repeat and keep a value per occurrence.
func headers(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i+1 < len(kv); i += 2 {
		h.Add(kv[i], kv[i+1])
	}
	return h
}

// assertUnverified fails the test unless Verify refused the delivery as
// unverified: the zero Delivery and ErrDeliveryUnverified, under the one
// message every refusal shares, which holds neither the secret nor the value
// the delivery gave.
func assertUnverified(t *testing.T, d Delivery, err error, secret, value string) {
	t.Helper()
	if d != (Delivery{}) {
		t.Errorf("Verify gave %+v, want the zero Delivery", d)
	}
	if !errors.Is(err, ErrDeliveryUnverified) {
		t.Fatalf("Verify error = %v, want ErrDeliveryUnverified", err)
	}
	if msg := err.Error(); msg != ErrDeliveryUnverified.Error() {
		t.Errorf("Verify error = %q, want the one message of every refusal, %q", msg, ErrDeliveryUnverified.Error())
	}
	for _, s := range []string{secret, value} {
		if s != "" && strings.Contains(err.Error(), s) {
			t.Errorf("Verify error %q holds %q", err.Error(), s)
		}
	}
}

// assertIdentityRefused fails the test unless Verify refused a verified
// delivery for its identity: the zero Delivery and a *DeliveryError of
// ErrDeliveryIdentity naming field.
func assertIdentityRefused(t *testing.T, d Delivery, err error, field string) {
	t.Helper()
	if d != (Delivery{}) {
		t.Errorf("Verify gave %+v, want the zero Delivery", d)
	}
	var e *DeliveryError
	if !errors.As(err, &e) || !errors.Is(err, ErrDeliveryIdentity) {
		t.Fatalf("Verify error = %v, want a *DeliveryError of ErrDeliveryIdentity", err)
	}
	if e.Field != field {
		t.Errorf("DeliveryError.Field = %q, want %q", e.Field, field)
	}
}

// webhookFixture is the payload fixture name under testdata/webhook.
func webhookFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "webhook", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// editedBody is body, one JSON object, after edit has changed it; an edit
// may set a member to any value, a json.RawMessage included, or delete it.
func editedBody(t *testing.T, body []byte, edit func(map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// object is the member name of m, which must be an object.
func object(t *testing.T, m map[string]any, name string) map[string]any {
	t.Helper()
	o, ok := m[name].(map[string]any)
	if !ok {
		t.Fatalf("member %q is %T, want an object", name, m[name])
	}
	return o
}

// assertMalformed fails the test unless Reduce refused the body as
// malformed: the zero Reduction and a *DeliveryError of ErrDeliveryMalformed
// naming field.
func assertMalformed(t *testing.T, r Reduction, err error, field string) {
	t.Helper()
	var e *DeliveryError
	if !errors.As(err, &e) || !errors.Is(err, ErrDeliveryMalformed) {
		t.Fatalf("Reduce error = %v, want a *DeliveryError of ErrDeliveryMalformed", err)
	}
	if e.Field != field {
		t.Errorf("DeliveryError.Field = %q, want %q", e.Field, field)
	}
	if r.Repository != "" || r.Sender != "" || r.Events != nil {
		t.Errorf("Reduce gave %+v, want the zero Reduction", r)
	}
}

func TestWebhookScheme_RecognisesTheForgesHeaderInAnyLetterCase(t *testing.T) {
	github, gitlab := webhookOf(t, ForgeTypeGitHub), webhookOf(t, ForgeTypeGitLab)
	setLower := http.Header{}
	setLower.Set("x-hub-signature-256", "sha256=00")
	for _, tc := range []struct {
		name           string
		h              http.Header
		github, gitlab bool
	}{
		{"GitHub's signature header", headers("X-Hub-Signature-256", "sha256=00"), true, false},
		{"GitHub's header set in lower case", setLower, true, false},
		{"GitHub's header under a lower-case key", http.Header{"x-hub-signature-256": {"sha256=00"}}, true, false},
		{"GitLab's token header", headers("X-Gitlab-Token", "s"), false, true},
		{"GitLab's header under an upper-case key", http.Header{"X-GITLAB-TOKEN": {"s"}}, false, true},
		{"GitLab's header with an empty value", headers("X-Gitlab-Token", ""), false, true},
		{"only GitHub's SHA-1 signature header", headers("X-Hub-Signature", "sha1=00"), false, false},
		{"GitHub's event header without a signature", headers("X-GitHub-Event", "issues"), false, false},
		{"no headers", http.Header{}, false, false},
		{"a header name with no values", http.Header{"X-Hub-Signature-256": {}}, false, false},
		{"both forges' headers", headers("X-Hub-Signature-256", "sha256=00", "X-Gitlab-Token", "s"), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := github.Recognises(tc.h); got != tc.github {
				t.Errorf("GitHub's scheme Recognises(%v) = %v, want %v", tc.h, got, tc.github)
			}
			if got := gitlab.Recognises(tc.h); got != tc.gitlab {
				t.Errorf("GitLab's scheme Recognises(%v) = %v, want %v", tc.h, got, tc.gitlab)
			}
		})
	}
}

// A header-only scheme verifies a delivery with no body at all, so a server
// may refuse one before reading its body.
func TestWebhookScheme_SaysWhetherHeadersAloneAuthenticate(t *testing.T) {
	github, gitlab := webhookOf(t, ForgeTypeGitHub), webhookOf(t, ForgeTypeGitLab)
	if !gitlab.HeaderOnly() {
		t.Error("GitLab's scheme HeaderOnly() = false, want true: its token alone authenticates a delivery")
	}
	if github.HeaderOnly() {
		t.Error("GitHub's scheme HeaderOnly() = true, want false: its signature covers the body")
	}
	h := headers("X-Gitlab-Token", "s3cret", "X-Gitlab-Event", "Issue Hook", "X-Gitlab-Event-UUID", "u1")
	d, err := gitlab.Verify(h, nil, "s3cret")
	if err != nil || d.ID == "" {
		t.Errorf("GitLab's scheme Verify(valid headers, nil body) = %+v, %v; want a delivery with an id", d, err)
	}
}

// Whatever the event name, and whether or not the forge maps it, a body that
// is not exactly one JSON object is refused before anything is read from it.
func TestWebhookScheme_RefusesABodyThatIsNotOneJSONObject(t *testing.T) {
	github, gitlab := webhookOf(t, ForgeTypeGitHub), webhookOf(t, ForgeTypeGitLab)
	events := []struct {
		forge  string
		scheme *WebhookScheme
		event  string
	}{
		{"GitHub", github, "issues"},
		{"GitLab", gitlab, "Issue Hook"},
		{"GitHub", github, "ping"},
	}
	for _, body := range []struct{ name, body string }{
		{"an empty body", ""},
		{"only whitespace", " \n"},
		{"an array", "[]"},
		{"a string", `"x"`},
		{"null", "null"},
		{"a cut object", `{"action":`},
		{"two objects", "{} {}"},
		{"an object and a letter", "{}x"},
	} {
		for _, ev := range events {
			t.Run(body.name+", "+ev.forge+" "+ev.event, func(t *testing.T) {
				r, err := ev.scheme.Reduce(ev.event, []byte(body.body))
				assertMalformed(t, r, err, "body")
			})
		}
	}
	for _, body := range []string{"{}", " {}\n"} {
		r, err := github.Reduce("ping", []byte(body))
		if err != nil || len(r.Events) != 0 {
			t.Errorf("Reduce(ping, %q) = %+v, %v; want no events and no error", body, r, err)
		}
	}
}

// A DeliveryError a forge builds without a sentinel still names its field
// rather than failing whoever prints it.
func TestDeliveryError_NamesTheFieldWithoutASentinel(t *testing.T) {
	for _, tc := range []struct {
		err  *DeliveryError
		want string
	}{
		{&DeliveryError{Field: "ticket.number", Err: ErrDeliveryMalformed}, "malformed webhook delivery body: ticket.number"},
		{&DeliveryError{Field: "ticket.number"}, "webhook delivery refused: ticket.number"},
	} {
		if got := tc.err.Error(); got != tc.want {
			t.Errorf("Error() = %q, want %q", got, tc.want)
		}
	}
}
