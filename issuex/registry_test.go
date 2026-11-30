package issuex

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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

// Forges the tests register once whose registration cannot give a client:
// a constructor that fails, one that builds nothing, and no default API URL.
// No rule of theirs recognises any host.
const (
	failingForge    ForgeType = "zz-failing-constructor"
	clientlessForge ForgeType = "zz-no-client"
	urllessForge    ForgeType = "zz-no-default-api-url"
)

var (
	registerFaultyForgesOnce sync.Once
	errConstructor           = errors.New("the constructor failed")
)

func registerFaultyForges() {
	registerFaultyForgesOnce.Do(func() {
		Register(Forge{Name: failingForge, New: func(Config) (Client, error) { return NewNoOp(), errConstructor }})
		Register(Forge{Name: clientlessForge, New: func(Config) (Client, error) { return nil, nil }})
		Register(Forge{Name: urllessForge, New: func(Config) (Client, error) { return NewNoOp(), nil }})
	})
}

// New returns a client only when the registration built one it can hold to
// the registration's rules: a failing constructor's error, a constructor that
// builds nothing and a forge with no API URL to send to are refused, naming
// the forge, and the caller never gets the adapter outside the shared client.
func TestNew_RefusesWhatARegistrationCannotBuild(t *testing.T) {
	registerFaultyForges()
	for _, tc := range []struct {
		name   string
		forge  ForgeType
		apiURL string
		want   error
	}{
		{"a constructor that fails", failingForge, "https://forge.example.com/api", errConstructor},
		{"a constructor that builds no client", clientlessForge, "https://forge.example.com/api", ErrUnsupportedForge},
		{"no API URL named and no default registered", urllessForge, "", ErrInvalidConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := New(Config{Forge: tc.forge, APIURL: tc.apiURL})
			if c != nil {
				t.Errorf("New() returned a client %T, want nil", c)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("New() error = %v, want %v", err, tc.want)
			}
			if !strings.Contains(err.Error(), string(tc.forge)) {
				t.Errorf("the error %q does not name the forge %q", err, tc.forge)
			}
		})
	}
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
			before := ForgeNames()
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
			if after := ForgeNames(); !slices.Equal(after, before) {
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

// Register keeps its own copy of a scheme, so changing the scheme after
// registration changes nothing; and a forge registered without a scheme is
// passed over when the forge of a delivery is asked for.
func TestRegister_KeepsItsOwnCopyOfTheWebhookScheme(t *testing.T) {
	registerTestForge()
	scheme := &WebhookScheme{Header: "X-Copy-Test-Token", IDHeaders: []string{"X-Copy-Test-Delivery"}, EventHeader: "X-Copy-Test-Event"}
	Register(Forge{Name: "webhook-copy-test", New: func(Config) (Client, error) { return NewNoOp(), nil }, Webhook: scheme})
	scheme.Header = "X-Changed"
	scheme.IDHeaders[0] = "X-Changed"

	f, ok := DeliveryForge(http.Header{"X-Copy-Test-Token": {"s"}})
	if !ok || f.Name != "webhook-copy-test" || !slices.Equal(f.Webhook.IDHeaders, []string{"X-Copy-Test-Delivery"}) {
		t.Errorf("DeliveryForge(the registered header) = %q, %v with id headers %v; want webhook-copy-test with its id headers as registered", f.Name, ok, f.Webhook)
	}
	if f, ok := DeliveryForge(http.Header{"X-Changed": {"s"}}); ok {
		t.Errorf("DeliveryForge(the header set after registration) = %q, want none", f.Name)
	}
	if f, ok := DeliveryForge(http.Header{"Authorization": {"Bearer t"}}); ok {
		t.Errorf("DeliveryForge(no forge's header) = %q, want none: a forge without a scheme recognises nothing", f.Name)
	}
}
