package issuex

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Each forge reports the largest body it accepts, and a client that reports
// none gets the smallest known limit, GitHub's. A write whose body or comment
// holds more code points than its forge's limit is refused before anything
// is sent; one of exactly the limit is sent.
func TestMaxBodyLengthPerForge(t *testing.T) {
	gh, err := New(Config{Forge: ForgeTypeGitHub, Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	gl, err := New(Config{Forge: ForgeTypeGitLab, Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		client Client
		want   int
	}{
		"github":  {gh, GitHubMaxBodyLength},
		"gitlab":  {gl, GitLabMaxBodyLength},
		"unknown": {&NoOpClient{}, GitHubMaxBodyLength},
		"nil":     {nil, GitHubMaxBodyLength},
	} {
		if got := MaxBodyLength(c.client); got != c.want {
			t.Errorf("%s: MaxBodyLength = %d, want %d", name, got, c.want)
		}
	}
	if GitHubMaxBodyLength != 65536 || GitLabMaxBodyLength != 1000000 {
		t.Errorf("limits = %d, %d", GitHubMaxBodyLength, GitLabMaxBodyLength)
	}

	ctx := context.Background()
	repo := Repo{Owner: "o", Name: "r"}
	issue := IssueRef{Repo: repo, Number: 1}
	pull := IssueRef{Repo: repo, Number: 2, IsPullRequest: true}
	writes := []struct {
		name, field string
		write       func(Client, string) error
	}{
		{"CreateIssue", "body", func(c Client, s string) error {
			_, err := c.CreateIssue(ctx, repo, CreateIssueRequest{Title: "t", Body: s})
			return err
		}},
		{"UpdateIssue", "body", func(c Client, s string) error {
			_, err := c.UpdateIssue(ctx, issue, UpdateIssueRequest{Body: &s})
			return err
		}},
		{"CreatePullRequest", "body", func(c Client, s string) error {
			_, err := c.CreatePullRequest(ctx, repo, CreatePullRequestRequest{Title: "t", Body: s, Head: "h", Base: "b"})
			return err
		}},
		{"AddComment", "comment", func(c Client, s string) error {
			_, err := c.AddComment(ctx, issue, s)
			return err
		}},
		{"CloseIssue", "comment", func(c Client, s string) error { return c.CloseIssue(ctx, issue, s) }},
		{"PostReviewComment", "comment", func(c Client, s string) error { return c.PostReviewComment(ctx, pull, s) }},
	}
	for _, forge := range []struct {
		name  string
		forge ForgeType
		limit int
	}{
		{"github", ForgeTypeGitHub, 65536},
		{"gitlab", ForgeTypeGitLab, 1000000},
	} {
		// 'é' is two bytes: the limit counts code points, not bytes.
		atLimit := strings.Repeat("é", forge.limit)
		for _, w := range writes {
			t.Run(forge.name+"/"+w.name+"/at_the_limit", func(t *testing.T) {
				rt := &RecordingTransport{}
				c, err := New(Config{Forge: forge.forge, Token: "t", Transport: rt})
				if err != nil {
					t.Fatal(err)
				}
				if err := w.write(c, atLimit); err != nil || rt.Count() == 0 {
					t.Errorf("err %v, %d requests; want it sent", err, rt.Count())
				}
			})
			t.Run(forge.name+"/"+w.name+"/over_the_limit", func(t *testing.T) {
				rt := &RecordingTransport{}
				c, err := New(Config{Forge: forge.forge, Token: "t", Transport: rt})
				if err != nil {
					t.Fatal(err)
				}
				err = w.write(c, atLimit+"é")
				var e *BodyLimitError
				if !errors.As(err, &e) || e.Field != w.field || e.Length != forge.limit+1 || e.Limit != forge.limit {
					t.Errorf("err %#v; want a BodyLimitError of %s, %d, %d", err, w.field, forge.limit+1, forge.limit)
				}
				if rt.Count() != 0 {
					t.Errorf("%d requests sent, want none", rt.Count())
				}
			})
		}
	}
}
