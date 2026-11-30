package issuex_test

import (
	"context"
	"errors"
	"net/http"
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

// A Config that names no forge gets the forge whose registration recognises
// its API URL, else the host of its remote URL: the API URL decides first.
func TestNew_TellsAnUnnamedForgeFromTheRegistry(t *testing.T) {
	for _, tc := range []struct {
		name, apiURL, remoteURL string
		want                    issuex.ForgeType
	}{
		{"an API URL the test forge recognises", "https://api.testforge.example.com", "", testforge.Name},
		{"a remote the test forge recognises behind an API URL no forge recognises", "https://code.example.com/api", "git@testforge.example.com:o/r.git", testforge.Name},
		{"the API URL before a remote github recognises", "https://api.testforge.example.com", "git@github.com:o/r.git", testforge.Name},
		{"an API URL github recognises", "https://api.github.com", "", issuex.ForgeTypeGitHub},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := testforge.NewServer(t)
			toServer := srv.Transport()
			rec := &issuex.RecordingTransport{Respond: func(r *http.Request) *http.Response {
				resp, err := toServer.RoundTrip(r)
				if err != nil {
					return issuex.Answer(r, http.StatusBadGateway, `{"message":"`+err.Error()+`"}`)
				}
				return resp
			}}
			c, err := issuex.New(issuex.Config{APIURL: tc.apiURL, RemoteURL: tc.remoteURL, Transport: rec})
			if err != nil || c == nil {
				t.Fatalf("New() = %v, %v; want a client", c, err)
			}
			_, err = c.GetRepository(context.Background(), issuex.Repo{Owner: "o", Name: "r"})
			req := rec.Last()
			if req == nil || srv.Count() != 1 {
				t.Fatalf("the test forge's server received %d requests, want 1", srv.Count())
			}
			// The test forge's prefix follows the API URL's own path.
			isTestForge := strings.Contains(req.URL.Path, "/tf/repos/")
			isGitHub := req.Header.Get("X-GitHub-Api-Version") != ""
			switch tc.want {
			case testforge.Name:
				if err != nil {
					t.Errorf("GetRepository: %v", err)
				}
				if !isTestForge || isGitHub {
					t.Errorf("request %s %s with headers %v, want the test forge's path prefix /tf/ after the API URL's path", req.Method, req.URL, req.Header)
				}
			case issuex.ForgeTypeGitHub:
				if isTestForge || !isGitHub {
					t.Errorf("request %s %s with headers %v, want GitHub's X-GitHub-Api-Version", req.Method, req.URL, req.Header)
				}
			}
		})
	}
}

// A value two registered forges recognise is ambiguous whatever the order
// they were registered in, and so is one no forge recognises: nothing is
// built and nothing sent.
func TestNew_RefusesWhatNoForgeOrTwoForgesRecognise(t *testing.T) {
	for _, tc := range []struct {
		name, apiURL, remoteURL, host string
	}{
		{"an API URL github and the test forge recognise", "https://github-testforge.example.com/api", "", "github-testforge.example.com"},
		{"a remote gitlab and the test forge recognise", "", "git@gitlab-testforge.example.com:o/r.git", "gitlab-testforge.example.com"},
		{"an API URL no forge recognises", "https://code.example.com/api", "", "code.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &issuex.RecordingTransport{}
			c, err := issuex.New(issuex.Config{APIURL: tc.apiURL, RemoteURL: tc.remoteURL, Transport: rec})
			if c != nil {
				t.Errorf("New() returned a client %T, want nil", c)
			}
			if !errors.Is(err, issuex.ErrAmbiguousForge) {
				t.Fatalf("New() error = %v, want ErrAmbiguousForge", err)
			}
			if !strings.Contains(err.Error(), tc.host) {
				t.Errorf("the error %q does not name the host %q", err, tc.host)
			}
			if n := rec.Count(); n != 0 {
				t.Errorf("the transport received %d requests, want 0", n)
			}
		})
	}
}

// An empty API URL is the default the forge's registration gives for the
// host of the repository or the remote.
func TestNew_SendsToTheDefaultAPIURLOfTheRegistration(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  issuex.Config
		want string
	}{
		{"the test forge named on a host of its own", issuex.Config{Forge: testforge.Name, Repo: issuex.Repo{Owner: "o", Name: "r", Host: "testforge.example.com"}},
			"https://testforge.example.com/tf-api/"},
		{"a remote on a host of the test forge and no forge named", issuex.Config{RemoteURL: "https://testforge.example.com/o/r.git"},
			"https://testforge.example.com/tf-api/"},
		{"github named on another GitHub host", issuex.Config{Forge: issuex.ForgeTypeGitHub, Repo: issuex.Repo{Owner: "o", Name: "r", Host: "github.example.com"}},
			"https://github.example.com/api/v3/"},
		{"gitlab named and no host", issuex.Config{Forge: issuex.ForgeTypeGitLab}, "https://gitlab.com/api/v4/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &issuex.RecordingTransport{}
			tc.cfg.Transport = rec
			c, err := issuex.New(tc.cfg)
			if err != nil || c == nil {
				t.Fatalf("New() = %v, %v; want a client", c, err)
			}
			if _, err := c.GetRepository(context.Background(), issuex.Repo{Owner: "o", Name: "r"}); err != nil {
				t.Fatalf("GetRepository: %v", err)
			}
			req := rec.Last()
			if req == nil {
				t.Fatal("the transport received no request")
			}
			if got := req.URL.String(); !strings.HasPrefix(got, tc.want) {
				t.Errorf("request URL %q, want the prefix %q", got, tc.want)
			}
		})
	}
}

// Every registered forge builds the web URL of an issue and of a pull request
// on a host it recognises in a shape it reads back, and recognises a remote on
// that host.
func TestIssueURLs_RoundTripOnEveryRegisteredForge(t *testing.T) {
	hosts := []string{"github.com", "github.example.com", "gitlab.com", "gitlab.example.com", "testforge.example.com"}
	nestedOwners := map[issuex.ForgeType]bool{issuex.ForgeTypeGitLab: true, testforge.Name: true}
	covered := map[issuex.ForgeType]bool{}
	for _, f := range issuex.Forges() {
		if f.RecognisesHost == nil {
			continue
		}
		for _, host := range hosts {
			if !f.RecognisesHost(host) {
				continue
			}
			covered[f.Name] = true
			owners := []string{"o"}
			if nestedOwners[f.Name] {
				owners = append(owners, "g/sub")
			}
			t.Run(string(f.Name)+" on "+host, func(t *testing.T) {
				for _, owner := range owners {
					for _, number := range []int{1, 42, 100000} {
						for _, isPR := range []bool{false, true} {
							ref := issuex.IssueRef{Repo: issuex.Repo{Owner: owner, Name: "r", Host: host}, Number: number, IsPullRequest: isPR}
							if got, ok := issuex.ParseIssueURL(ref.URL()); !ok || got != ref {
								t.Errorf("ParseIssueURL(%q) = %+v, %v; want %+v, true", ref.URL(), got, ok, ref)
							}
						}
					}
					remote := "git@" + host + ":" + owner + "/r.git"
					if r, ok := issuex.ParseRemote(remote); !ok || r != (issuex.Repo{Owner: owner, Name: "r", Host: host}) {
						t.Errorf("ParseRemote(%q) = %+v, %v; want the repository on %s", remote, r, ok, host)
					}
				}
			})
		}
	}
	for _, name := range []issuex.ForgeType{issuex.ForgeTypeGitHub, issuex.ForgeTypeGitLab, testforge.Name} {
		if !covered[name] {
			t.Errorf("no host of %v is recognised by %s", hosts, name)
		}
	}

	t.Run("a host no forge recognises", func(t *testing.T) {
		if ref, ok := issuex.ParseIssueURL("https://code.example.com/o/r/issues/1"); ok {
			t.Errorf("ParseIssueURL on code.example.com = %+v, true; want false", ref)
		}
		if r, ok := issuex.ParseRemote("git@code.example.com:o/r.git"); ok {
			t.Errorf("ParseRemote on code.example.com = %+v, true; want false", r)
		}
	})
	t.Run("an empty host", func(t *testing.T) {
		ref := issuex.IssueRef{Repo: issuex.Repo{Owner: "o", Name: "r"}, Number: 7}
		if got := ref.URL(); got != "https://github.com/o/r/issues/7" {
			t.Errorf("URL() = %q, want https://github.com/o/r/issues/7", got)
		}
	})
}
