package issuex

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

// registryTestForge is a forge the tests register once for the process; its
// name and rules match nothing another test uses, since a registration
// cannot be removed.
const registryTestForge ForgeType = "zz-registry-test"

var (
	registerTestForgeOnce sync.Once
	testForgeClient       = NewNoOp()
	testForgeMu           sync.Mutex
	testForgeConfig       Config
)

func registerTestForge() {
	registerTestForgeOnce.Do(func() {
		Register(Forge{
			Name:             registryTestForge,
			RecognisesHost:   func(h string) bool { return h == string(registryTestForge) },
			RecognisesAPIURL: func(u string) bool { return strings.Contains(u, string(registryTestForge)) },
			Operations:       []Operation{OperationGetRepository},
			New: func(cfg Config) (Client, error) {
				testForgeMu.Lock()
				defer testForgeMu.Unlock()
				testForgeConfig = cfg
				return testForgeClient, nil
			},
		})
	})
}

// New builds the client through the registration of the forge it resolves,
// so the registry is what decides, not a branch in New.
func TestNew_BuildsThroughTheRegisteredAdapter(t *testing.T) {
	registerTestForge()

	client, err := New(Config{Forge: registryTestForge, APIURL: "https://zz-registry-test.example.com/api", Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if adapterOf(client) != testForgeClient {
		t.Errorf("New returned %T, want the registration's client", client)
	}
	testForgeMu.Lock()
	got := testForgeConfig
	testForgeMu.Unlock()
	if got.Forge != registryTestForge || got.APIURL != "https://zz-registry-test.example.com/api" || got.Token != "t" || got.Transport == nil {
		t.Errorf("the registration received %+v, want the resolved Config", got)
	}
}

// registeredNames are the names of the registered forges, in order.
func registeredNames() []ForgeType {
	var names []ForgeType
	for _, f := range Forges() {
		names = append(names, f.Name)
	}
	return names
}

// Register refuses, at the call, what it cannot hold, and the registry stays
// as it was.
func TestRegister_PanicsAndLeavesTheRegistryAsItWas(t *testing.T) {
	build := func(Config) (Client, error) { return NewNoOp(), nil }
	for _, tc := range []struct {
		name  string
		forge Forge
	}{
		{"a name already registered", Forge{Name: ForgeTypeGitHub, New: build}},
		{"an empty name", Forge{Name: "", New: build}},
		{"an upper-case name", Forge{Name: "GitHub", New: build}},
		{"a name with a space", Forge{Name: "my forge", New: build}},
		{"a name with a slash", Forge{Name: "forge/x", New: build}},
		{"no constructor", Forge{Name: "zz-no-constructor"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := registeredNames()
			v := func() (v any) {
				defer func() { v = recover() }()
				Register(tc.forge)
				return nil
			}()
			if v == nil {
				t.Fatalf("Register(%q) did not panic", tc.forge.Name)
			}
			if !strings.Contains(fmt.Sprint(v), fmt.Sprintf("%q", tc.forge.Name)) {
				t.Errorf("the panic %q does not name the forge %q", fmt.Sprint(v), tc.forge.Name)
			}
			if after := registeredNames(); !slices.Equal(after, before) {
				t.Errorf("the registry holds %v after the panic, want %v", after, before)
			}
		})
	}
}

func TestNew_TellsTheForgeFromTheAPIURLThenTheRemoteURL(t *testing.T) {
	for _, tc := range []struct {
		name, apiURL, remoteURL string
		want                    ForgeType
	}{
		{"an API URL naming github", "https://api.github.com", "", ForgeTypeGitHub},
		{"an API URL naming gitlab", "https://gitlab.example.com/api/v4", "", ForgeTypeGitLab},
		{"a remote host naming gitlab", "https://code.example.com/api/v4", "https://gitlab.example.com/g/p.git", ForgeTypeGitLab},
		{"the API URL before the remote", "https://github.example.com/api/v3", "git@gitlab.com:g/p.git", ForgeTypeGitHub},
		// A name that also contains another forge's name (a repository
		// called bitbucket-mirror) does not make it ambiguous: only github
		// together with gitlab does.
		{"an API URL naming github and bitbucket", "https://github.com/bitbucket-mirror", "", ForgeTypeGitHub},
		{"an API URL naming github with a bitbucket path", "https://api.github.com/repos/bitbucket", "", ForgeTypeGitHub},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &RecordingTransport{}
			c, err := New(Config{APIURL: tc.apiURL, RemoteURL: tc.remoteURL, Transport: rec})
			if err != nil || c == nil {
				t.Fatalf("New() = %v, %v; want a client", c, err)
			}
			if _, err := c.GetRepository(context.Background(), Repo{Owner: "o", Name: "r"}); err != nil {
				t.Fatalf("GetRepository: %v", err)
			}
			req := rec.Last()
			if req == nil {
				t.Fatal("the transport received no request")
			}
			version, accept := req.Header.Get("X-GitHub-Api-Version"), req.Header.Get("Accept")
			switch tc.want {
			case ForgeTypeGitHub:
				if version == "" {
					t.Errorf("headers %v, want GitHub's X-GitHub-Api-Version", req.Header)
				}
			case ForgeTypeGitLab:
				if version != "" || accept != "application/json" {
					t.Errorf("headers %v, want GitLab's Accept: application/json and no X-GitHub-Api-Version", req.Header)
				}
			}
		})
	}
}
