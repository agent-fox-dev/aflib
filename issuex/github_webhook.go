package issuex

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// githubWebhook is GitHub's webhook scheme: a delivery is GitHub's when it
// carries X-Hub-Signature-256, which signs the body, so the scheme is not
// header-only. Its id is X-GitHub-Delivery and its event name X-GitHub-Event.
func githubWebhook() *WebhookScheme {
	return &WebhookScheme{
		Header:          "X-Hub-Signature-256",
		ByHeader:        false,
		Authenticates:   githubSignatureAuthenticates,
		IDHeaders:       []string{"X-GitHub-Delivery"},
		EventHeader:     "X-GitHub-Event",
		RepositoryField: "repository.full_name",
		SenderFields:    []string{"sender.login"},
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
