package issuex

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// withAdapter replaces the adapter registered for a forge for the test's
// duration (nil removes it) and restores what was there.
func withAdapter(t *testing.T, forge ForgeType, factory func(Config) (Client, error)) {
	t.Helper()
	adaptersMu.Lock()
	old, had := adapters[forge]
	if factory == nil {
		delete(adapters, forge)
	} else {
		adapters[forge] = factory
	}
	adaptersMu.Unlock()
	t.Cleanup(func() {
		adaptersMu.Lock()
		defer adaptersMu.Unlock()
		if had {
			adapters[forge] = old
		} else {
			delete(adapters, forge)
		}
	})
}

// NewWithOptions builds the client through the adapter registered for the
// forge it resolves, so the registry is what decides, not a branch in the
// factory.
func TestNewWithOptions_BuildsThroughTheRegisteredAdapter(t *testing.T) {
	ClearForgeEnv(t)
	spy := NewNoOp()
	var got Config
	withAdapter(t, ForgeTypeGitHub, func(cfg Config) (Client, error) {
		got = cfg
		return spy, nil
	})

	client, err := NewWithOptions(Options{BaseURL: "https://api.github.com", Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if client != spy {
		t.Errorf("NewWithOptions returned %T, want the registered adapter's client", client)
	}
	if got.APIURL != "https://api.github.com" || got.Token != "t" {
		t.Errorf("the adapter received %+v, want the resolved options", got)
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

func TestNew_RefusesAForgeWithoutAnAdapter(t *testing.T) {
	for _, tc := range []struct {
		name       string
		forge      ForgeType
		apiURL     string
		unregister bool
	}{
		{"a forge issuex does not know", "bitbucket", "https://api.bitbucket.org", false},
		{"a forge whose adapter is not registered", ForgeTypeGitHub, "https://api.github.com", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unregister {
				withAdapter(t, tc.forge, nil)
			}
			rec := &RecordingTransport{}
			c, err := New(Config{Forge: tc.forge, APIURL: tc.apiURL, Transport: rec})
			if c != nil {
				t.Errorf("New() returned a client %T, want nil", c)
			}
			if !errors.Is(err, ErrUnsupportedForge) {
				t.Fatalf("New() error = %v, want ErrUnsupportedForge", err)
			}
			if !strings.Contains(err.Error(), string(tc.forge)) {
				t.Errorf("the error %q does not name the forge %q", err, tc.forge)
			}
			if n := rec.Count(); n != 0 {
				t.Errorf("the transport received %d requests, want 0", n)
			}
		})
	}
}
