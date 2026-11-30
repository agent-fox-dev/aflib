package issuex

import "testing"

// A client New did not build reports no limit of its own, and gets the
// smallest known one, GitHub's, so a body measured against it fits every
// forge. A client New built reports its registration's limit, and its writes
// are held to it: TestClient_HoldsEveryWriteToTheRegisteredBodyLimit.
func TestMaxBodyLengthPerForge(t *testing.T) {
	for name, c := range map[string]Client{
		"unknown": &NoOpClient{},
		"nil":     nil,
	} {
		if got := MaxBodyLength(c); got != GitHubMaxBodyLength {
			t.Errorf("%s: MaxBodyLength = %d, want %d", name, got, GitHubMaxBodyLength)
		}
	}
	if GitHubMaxBodyLength != 65536 || GitLabMaxBodyLength != 1000000 {
		t.Errorf("limits = %d, %d", GitHubMaxBodyLength, GitLabMaxBodyLength)
	}
}
