package issuex

import "crypto/subtle"

// gitlabWebhook is GitLab's webhook scheme: a delivery is GitLab's when it
// carries X-Gitlab-Token, which is the secret itself, so the headers alone
// authenticate it. Its id is Idempotency-Key, else X-Gitlab-Event-UUID, and
// its event name X-Gitlab-Event.
func gitlabWebhook() *WebhookScheme {
	return &WebhookScheme{
		Header:          "X-Gitlab-Token",
		ByHeader:        true,
		Authenticates:   gitlabTokenAuthenticates,
		IDHeaders:       []string{"Idempotency-Key", "X-Gitlab-Event-UUID"},
		EventHeader:     "X-Gitlab-Event",
		RepositoryField: "project.path_with_namespace",
		SenderFields:    []string{"user.username", "user_username"},
	}
}

// gitlabTokenAuthenticates reports whether the token equals the secret,
// compared in constant time; the body plays no part.
func gitlabTokenAuthenticates(token string, _ []byte, secret string) bool {
	return subtle.ConstantTimeCompare([]byte(token), []byte(secret)) == 1
}
