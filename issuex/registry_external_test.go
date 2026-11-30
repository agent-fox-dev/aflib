package issuex_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/agent-fox-dev/aflib/internal/testforge"
	"github.com/agent-fox-dev/aflib/issuex"
)

// forgeNames are the names of the registered forges, in registration order.
func forgeNames() []issuex.ForgeType {
	var names []issuex.ForgeType
	for _, f := range issuex.Forges() {
		names = append(names, f.Name)
	}
	return names
}

func TestForges_ListsInRegistrationOrder(t *testing.T) {
	fs := issuex.Forges()
	names := forgeNames()
	if len(names) < 3 || names[0] != issuex.ForgeTypeGitHub || names[1] != issuex.ForgeTypeGitLab {
		t.Fatalf("Forges() names %v, want github, gitlab and then the forges other packages registered", names)
	}
	if i := slices.Index(names, testforge.Name); i < 2 {
		t.Errorf("Forges() names %v, want testforge after github and gitlab", names)
	}
	for _, tc := range []struct {
		forge           issuex.Forge
		maxBodyLength   int
		assigneesByName bool
		operations      int
	}{
		{fs[0], issuex.GitHubMaxBodyLength, true, 20},
		{fs[1], issuex.GitLabMaxBodyLength, false, 20},
		{fs[slices.Index(names, testforge.Name)], testforge.MaxBodyLength, false, 19},
	} {
		f := tc.forge
		if f.MaxBodyLength != tc.maxBodyLength || f.AssigneesByName != tc.assigneesByName || len(f.Operations) != tc.operations {
			t.Errorf("%s: MaxBodyLength %d, AssigneesByName %v, %d operations; want %d, %v, %d",
				f.Name, f.MaxBodyLength, f.AssigneesByName, len(f.Operations), tc.maxBodyLength, tc.assigneesByName, tc.operations)
		}
		if f.Name == testforge.Name && slices.Contains(f.Operations, issuex.OperationMergePullRequest) {
			t.Errorf("testforge lists %s, which it does not support", issuex.OperationMergePullRequest)
		}
	}
}

// Forges returns copies: changing what it returned changes no registration.
func TestForges_ReturnsCopies(t *testing.T) {
	fs := issuex.Forges()
	if len(fs) == 0 || len(fs[0].Operations) == 0 {
		t.Fatalf("Forges() = %v, want github first with its operations", fs)
	}
	fs[0].Name = "changed"
	fs[0].Operations[0] = "Changed"
	again := issuex.Forges()
	if again[0].Name != issuex.ForgeTypeGitHub || again[0].Operations[0] == "Changed" {
		t.Errorf("Forges()[0] = %s with operations %v after a change to an earlier copy, want github's own", again[0].Name, again[0].Operations)
	}
}

func TestNew_BuildsTheClientOfARegisteredForge(t *testing.T) {
	srv := testforge.NewServer(t)
	c, err := issuex.New(issuex.Config{Forge: testforge.Name, APIURL: srv.URL})
	if err != nil || c == nil {
		t.Fatalf("New(testforge) = %v, %v; want a client", c, err)
	}
	if _, err := c.GetRepository(context.Background(), issuex.Repo{Owner: "o", Name: "r"}); err != nil {
		t.Fatalf("GetRepository: %v", err)
	}
	if n := srv.Count(); n != 1 {
		t.Fatalf("the test forge's server received %d requests, want 1", n)
	}

	c, err = issuex.New(issuex.Config{Forge: "nosuchforge", APIURL: srv.URL})
	if c != nil {
		t.Errorf("New(nosuchforge) returned a client %T, want nil", c)
	}
	if !errors.Is(err, issuex.ErrUnsupportedForge) || !strings.Contains(err.Error(), "nosuchforge") {
		t.Errorf("New(nosuchforge) error = %v, want ErrUnsupportedForge naming nosuchforge", err)
	}
	if n := srv.Count(); n != 1 {
		t.Errorf("the server received %d requests after the refusal, want still 1", n)
	}
}
