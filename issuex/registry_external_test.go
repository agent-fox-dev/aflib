package issuex_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/agent-fox-dev/aflib/internal/testforge"
	"github.com/agent-fox-dev/aflib/issuex"
)

func TestForges_ListsInRegistrationOrder(t *testing.T) {
	fs := issuex.Forges()
	names := issuex.ForgeNames()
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
	if fs[0].Webhook == nil || len(fs[0].Webhook.IDHeaders) == 0 {
		t.Fatalf("Forges()[0] has webhook scheme %v, want github's with its id headers", fs[0].Webhook)
	}
	fs[0].Name = "changed"
	fs[0].Operations[0] = "Changed"
	fs[0].Webhook.Header = "X-Changed"
	fs[0].Webhook.IDHeaders[0] = "X-Changed"
	again := issuex.Forges()
	if again[0].Name != issuex.ForgeTypeGitHub || again[0].Operations[0] == "Changed" {
		t.Errorf("Forges()[0] = %s with operations %v after a change to an earlier copy, want github's own", again[0].Name, again[0].Operations)
	}
	if w := again[0].Webhook; w.Header == "X-Changed" || w.IDHeaders[0] == "X-Changed" {
		t.Errorf("Forges()[0] has webhook header %s and id headers %v after a change to an earlier copy, want github's own", w.Header, w.IDHeaders)
	}
}

// The first forge in registration order whose scheme recognises the headers
// is the delivery's, so a delivery carrying GitHub's and GitLab's headers is
// GitHub's; a forge registered without a scheme is passed over.
func TestDeliveryForge_AnswersTheFirstForgeWhoseSchemeRecognisesTheHeaders(t *testing.T) {
	for _, tc := range []struct {
		name string
		h    http.Header
		want issuex.ForgeType // empty for none
	}{
		{"GitHub's signature header", http.Header{"X-Hub-Signature-256": {"sha256=00"}}, issuex.ForgeTypeGitHub},
		{"GitLab's token header", http.Header{"X-Gitlab-Token": {"s"}}, issuex.ForgeTypeGitLab},
		{"the test forge's token header", http.Header{testforge.TokenHeader: {"s"}}, testforge.Name},
		{"GitHub's and GitLab's headers", http.Header{"X-Hub-Signature-256": {"sha256=00"}, "X-Gitlab-Token": {"s"}}, issuex.ForgeTypeGitHub},
		{"only an Authorization header", http.Header{"Authorization": {"Bearer t"}}, ""},
		{"no headers", http.Header{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, ok := issuex.DeliveryForge(tc.h)
			if ok != (tc.want != "") || f.Name != tc.want {
				t.Fatalf("DeliveryForge(%v) = %q, %v; want %q, %v", tc.h, f.Name, ok, tc.want, tc.want != "")
			}
			if !ok {
				if f.Webhook != nil || f.New != nil {
					t.Errorf("DeliveryForge(%v) = %+v, want the zero Forge", tc.h, f)
				}
				return
			}
			// The answer is a copy: changing its scheme changes no registration.
			ids := slices.Clone(f.Webhook.IDHeaders)
			f.Webhook.Header = "X-Changed"
			f.Webhook.IDHeaders[0] = "X-Changed"
			again, _ := issuex.DeliveryForge(tc.h)
			if again.Name != tc.want || !slices.Equal(again.Webhook.IDHeaders, ids) {
				t.Errorf("DeliveryForge(%v) = %q with id headers %v after a change to an earlier answer, want %q with %v", tc.h, again.Name, again.Webhook.IDHeaders, tc.want, ids)
			}
		})
	}
}

// A forge registered outside issuex reduces its own payload by the rules
// every forge shares: the body is read as one JSON object, the repository and
// the sender come from the fields its scheme names, and a body its mapping
// cannot read is refused naming the field.
func TestWebhookScheme_ReducesTheTestForgesOwnPayloadByTheSharedRules(t *testing.T) {
	f, ok := issuex.DeliveryForge(http.Header{testforge.TokenHeader: {"s"}})
	if !ok || f.Name != testforge.Name {
		t.Fatalf("DeliveryForge(the test forge's token header) = %q, %v; want testforge", f.Name, ok)
	}
	const ticket = `"ticket":{"number":1,"url":"https://testforge.example.com/o/r/tickets/1","title":"A bug"}`
	const named = `"repository":{"path":"o/r"},"sender":{"login":"ada"}`
	opened := issuex.Event{Kind: issuex.EventIssue, Action: "opened", Number: 1, URL: "https://testforge.example.com/o/r/tickets/1", Title: "A bug"}
	for _, tc := range []struct {
		name               string
		event, body        string
		events             []issuex.Event
		repository, sender string
		field              string // the field a refusal names; empty when the body reduces
	}{
		{"an opened ticket", "ticket", `{"action":"opened",` + ticket + `,` + named + `}`, []issuex.Event{opened}, "o/r", "ada", ""},
		{"an opened ticket naming no repository or sender", "ticket", `{"action":"opened",` + ticket + `}`, []issuex.Event{opened}, "", "", ""},
		{"a closed ticket", "ticket", `{"action":"closed",` + ticket + `,` + named + `}`, nil, "o/r", "ada", ""},
		{"another event", "build", `{"action":"opened",` + ticket + `,` + named + `}`, nil, "o/r", "ada", ""},
		{"an opened ticket without its number", "ticket", `{"action":"opened","ticket":{"title":"A bug"},` + named + `}`, nil, "", "", "ticket.number"},
		{"an opened ticket whose number is a string", "ticket", `{"action":"opened","ticket":{"number":"1"},` + named + `}`, nil, "", "", "ticket.number"},
		{"an opened ticket whose number is null", "ticket", `{"action":"opened","ticket":{"number":null},` + named + `}`, nil, "", "", "ticket.number"},
		{"a closed ticket whose title is a number", "ticket", `{"action":"closed","ticket":{"number":1,"title":5},` + named + `}`, nil, "o/r", "ada", ""},
		{"an action that is a number", "ticket", `{"action":5,` + ticket + `,` + named + `}`, nil, "o/r", "ada", ""},
		{"an opened ticket in upper-case names", "ticket", `{"ACTION":"opened","TICKET":{"NUMBER":1},` + named + `}`, nil, "o/r", "ada", ""},
		{"an opened ticket whose title and url are numbers", "ticket", `{"action":"opened","ticket":{"number":1,"url":2,"title":3},` + named + `}`,
			[]issuex.Event{{Kind: issuex.EventIssue, Action: "opened", Number: 1}}, "o/r", "ada", ""},
		{"an array", "ticket", `[]`, nil, "", "", "body"},
		{"two objects", "ticket", `{} {}`, nil, "", "", "body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := f.Webhook.Reduce(tc.event, []byte(tc.body))
			if tc.field != "" {
				var e *issuex.DeliveryError
				if !errors.As(err, &e) || !errors.Is(err, issuex.ErrDeliveryMalformed) || e.Field != tc.field {
					t.Fatalf("Reduce(%s) error = %v, want a *DeliveryError of ErrDeliveryMalformed naming %s", tc.name, err, tc.field)
				}
				if r.Repository != "" || r.Sender != "" || r.Events != nil {
					t.Errorf("Reduce(%s) = %+v, want the zero Reduction", tc.name, r)
				}
				return
			}
			if err != nil {
				t.Fatalf("Reduce(%s) error = %v, want nil", tc.name, err)
			}
			if r.Repository != tc.repository || r.Sender != tc.sender {
				t.Errorf("Reduce(%s) gave repository %q, sender %q; want %q, %q", tc.name, r.Repository, r.Sender, tc.repository, tc.sender)
			}
			if len(r.Events) != len(tc.events) || (len(tc.events) == 1 && !reflect.DeepEqual(r.Events[0], tc.events[0])) {
				t.Errorf("Reduce(%s) gave events %+v, want %+v", tc.name, r.Events, tc.events)
			}
		})
	}
}

// A server that holds a signed GitHub delivery finds its forge from the
// headers, sees that the body has to be read, verifies the signature and
// reduces the body to the event it relays; one changed byte undoes the
// signature.
func TestDeliveryForge_VerifiesAndReducesASignedGitHubDelivery(t *testing.T) {
	const secret = "a webhook secret"
	body, err := os.ReadFile(filepath.Join("testdata", "webhook", "github_issues_labeled.json"))
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	h := http.Header{}
	h.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	h.Set("X-GitHub-Delivery", "72d3162e-cc78-11e3-81ab-4c9367dc0958")
	h.Set("X-GitHub-Event", "issues")

	f, ok := issuex.DeliveryForge(h)
	if !ok || f.Name != issuex.ForgeTypeGitHub || f.Webhook.HeaderOnly() {
		t.Fatalf("DeliveryForge = %q, %v; want github, whose scheme needs the body", f.Name, ok)
	}
	d, err := f.Webhook.Verify(h, body, secret)
	if err != nil || d.ID != "72d3162e-cc78-11e3-81ab-4c9367dc0958" || d.Event != "issues" {
		t.Fatalf("Verify = %+v, %v; want the header's delivery id and the event issues", d, err)
	}
	r, err := f.Webhook.Reduce(d.Event, body)
	if err != nil || r.Repository != "o/r" || r.Sender != "ada" || len(r.Events) != 1 {
		t.Fatalf("Reduce = %+v, %v; want o/r, ada and one event", r, err)
	}
	if e := r.Events[0]; e.Kind != issuex.EventIssue || e.Action != "labeled" || e.Number != 42 || e.Label != "p1" {
		t.Errorf("Reduce gave %+v, want issue labeled, number 42, label p1", e)
	}

	tampered := slices.Clone(body)
	tampered[len(tampered)/2] ^= 1
	if _, err := f.Webhook.Verify(h, tampered, secret); !errors.Is(err, issuex.ErrDeliveryUnverified) {
		t.Errorf("Verify(one body byte changed) error = %v, want ErrDeliveryUnverified", err)
	}
}

// A forge registered outside issuex has its deliveries found, verified and
// reduced through the same calls as GitHub's and GitLab's.
func TestDeliveryForge_VerifiesAndReducesATestForgeDelivery(t *testing.T) {
	const secret = "a webhook secret"
	h := http.Header{}
	h.Set(testforge.TokenHeader, secret)
	h.Set(testforge.DeliveryHeader, "d1")
	h.Set(testforge.EventHeader, "ticket")
	body := []byte(`{"action":"opened","ticket":{"number":1,"title":"A bug"},"repository":{"path":"o/r"},"sender":{"login":"ada"}}`)

	f, ok := issuex.DeliveryForge(h)
	if !ok || f.Name != testforge.Name {
		t.Fatalf("DeliveryForge(the test forge's headers) = %q, %v; want testforge", f.Name, ok)
	}
	for _, other := range []string{"X-Hub-Signature-256", "X-Gitlab-Token"} {
		if g, _ := issuex.DeliveryForge(http.Header{other: {secret}}); g.Name == testforge.Name {
			t.Errorf("DeliveryForge(%s) = testforge, want GitHub's or GitLab's", other)
		}
	}
	d, err := f.Webhook.Verify(h, body, secret)
	if err != nil || d.ID != "d1" || d.Event != "ticket" {
		t.Fatalf("Verify = %+v, %v; want delivery d1 of event ticket", d, err)
	}
	if _, err := f.Webhook.Verify(h, body, "another secret"); !errors.Is(err, issuex.ErrDeliveryUnverified) {
		t.Errorf("Verify(another secret) error = %v, want ErrDeliveryUnverified", err)
	}
	r, err := f.Webhook.Reduce(d.Event, body)
	if err != nil || len(r.Events) != 1 || r.Events[0].Kind != issuex.EventIssue || r.Events[0].Action != "opened" {
		t.Errorf("Reduce = %+v, %v; want one issue opened event", r, err)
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
// GitHub's and GitLab's cases are TestNew_TellsTheForgeFromTheAPIURLThenTheRemoteURL's.
func TestNew_TellsAnUnnamedForgeFromTheRegistry(t *testing.T) {
	for _, tc := range []struct {
		name, apiURL, remoteURL string
	}{
		{"an API URL the test forge recognises", "https://api.testforge.example.com", ""},
		{"a remote the test forge recognises behind an API URL no forge recognises", "https://code.example.com/api", "git@testforge.example.com:o/r.git"},
		{"the API URL before a remote github recognises", "https://api.testforge.example.com", "git@github.com:o/r.git"},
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
			if err != nil {
				t.Errorf("GetRepository: %v", err)
			}
			if !isTestForge || isGitHub {
				t.Errorf("request %s %s with headers %v, want the test forge's path prefix /tf/ after the API URL's path", req.Method, req.URL, req.Header)
			}
		})
	}
}

// A value two registered forges recognise is ambiguous whatever the order
// they were registered in: nothing is built and nothing sent. A value no
// forge recognises is TestNew_RefusesWhenNoForgeCanBeTold's.
func TestNew_RefusesWhatNoForgeOrTwoForgesRecognise(t *testing.T) {
	for _, tc := range []struct {
		name, apiURL, remoteURL, host string
	}{
		{"an API URL github and the test forge recognise", "https://github-testforge.example.com/api", "", "github-testforge.example.com"},
		{"a remote gitlab and the test forge recognise", "", "git@gitlab-testforge.example.com:o/r.git", "gitlab-testforge.example.com"},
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
}

// newTestForgeClient is a client of the test forge with a token, sending to
// srv.
func newTestForgeClient(t *testing.T, srv *testforge.Server) issuex.Client {
	t.Helper()
	c, err := issuex.New(issuex.Config{Forge: testforge.Name, APIURL: srv.URL, Token: "tok"})
	if err != nil || c == nil {
		t.Fatalf("New(testforge) = %v, %v; want a client", c, err)
	}
	return c
}

// testForgeCalls calls each operation of Client with a valid argument, by
// the operation's name.
var testForgeCalls = func() map[issuex.Operation]func(issuex.Client) error {
	ctx := context.Background()
	repo := issuex.Repo{Owner: "o", Name: "r"}
	issue := issuex.IssueRef{Repo: repo, Number: 1}
	pull := issuex.IssueRef{Repo: repo, Number: 2, IsPullRequest: true}
	page := issuex.Page{Size: 10}
	return map[issuex.Operation]func(issuex.Client) error{
		issuex.OperationGetRepository: func(c issuex.Client) error { _, err := c.GetRepository(ctx, repo); return err },
		issuex.OperationCreateIssue: func(c issuex.Client) error {
			_, err := c.CreateIssue(ctx, repo, issuex.CreateIssueRequest{Title: "t"})
			return err
		},
		issuex.OperationReadIssue: func(c issuex.Client) error { _, err := c.ReadIssue(ctx, issue); return err },
		issuex.OperationUpdateIssue: func(c issuex.Client) error {
			_, err := c.UpdateIssue(ctx, issue, issuex.UpdateIssueRequest{Title: new("t")})
			return err
		},
		issuex.OperationCloseIssue: func(c issuex.Client) error { return c.CloseIssue(ctx, issue, "done") },
		issuex.OperationListIssues: func(c issuex.Client) error {
			_, err := c.ListIssues(ctx, repo, issuex.IssueFilter{}, page)
			return err
		},
		issuex.OperationAddComment:   func(c issuex.Client) error { _, err := c.AddComment(ctx, issue, "hi"); return err },
		issuex.OperationListComments: func(c issuex.Client) error { _, err := c.ListComments(ctx, issue, page); return err },
		issuex.OperationAddLabels:    func(c issuex.Client) error { return c.AddLabels(ctx, issue, []string{"bug"}) },
		issuex.OperationRemoveLabel:  func(c issuex.Client) error { return c.RemoveLabel(ctx, issue, "bug") },
		issuex.OperationEnsureLabel: func(c issuex.Client) error {
			_, _, err := c.EnsureLabel(ctx, repo, issuex.Label{Name: "bug"})
			return err
		},
		issuex.OperationCreatePullRequest: func(c issuex.Client) error {
			_, err := c.CreatePullRequest(ctx, repo, issuex.CreatePullRequestRequest{Title: "t", Head: "h", Base: "b"})
			return err
		},
		issuex.OperationReadPullRequest:  func(c issuex.Client) error { _, err := c.ReadPullRequest(ctx, pull); return err },
		issuex.OperationListChangedFiles: func(c issuex.Client) error { _, err := c.ListChangedFiles(ctx, pull, page); return err },
		issuex.OperationGetPRState:       func(c issuex.Client) error { _, err := c.GetPRState(ctx, pull); return err },
		issuex.OperationListCheckRuns:    func(c issuex.Client) error { _, err := c.ListCheckRuns(ctx, pull, page); return err },
		issuex.OperationListReviews:      func(c issuex.Client) error { _, err := c.ListReviews(ctx, pull, page); return err },
		issuex.OperationPostReviewComment: func(c issuex.Client) error {
			return c.PostReviewComment(ctx, pull, "looks good")
		},
		issuex.OperationMergePullRequest: func(c issuex.Client) error {
			_, err := c.MergePullRequest(ctx, pull, issuex.MergeOptions{})
			return err
		},
		issuex.OperationClosePullRequest: func(c issuex.Client) error { return c.ClosePullRequest(ctx, pull) },
	}
}()

// testForgeRegistration is the test forge's registration.
func testForgeRegistration(t *testing.T) issuex.Forge {
	t.Helper()
	for _, f := range issuex.Forges() {
		if f.Name == testforge.Name {
			return f
		}
	}
	t.Fatal("testforge is not registered")
	return issuex.Forge{}
}

// The client reports the limit of its forge's registration, sends a body or
// comment of exactly that many code points, and refuses a longer one before
// the forge's adapter sees it, whatever the adapter itself would take: on
// GitHub, on GitLab and on a forge registered outside issuex alike.
func TestClient_HoldsEveryWriteToTheRegisteredBodyLimit(t *testing.T) {
	ctx := context.Background()
	repo := issuex.Repo{Owner: "o", Name: "r"}
	issue := issuex.IssueRef{Repo: repo, Number: 1}
	pull := issuex.IssueRef{Repo: repo, Number: 2, IsPullRequest: true}
	// Each forge's client with a token, and the count of the requests sent.
	forges := []struct {
		name  issuex.ForgeType
		limit int
		open  func(t *testing.T) (issuex.Client, func() int)
	}{
		{issuex.ForgeTypeGitHub, issuex.GitHubMaxBodyLength, recordedClient(issuex.ForgeTypeGitHub)},
		{issuex.ForgeTypeGitLab, issuex.GitLabMaxBodyLength, recordedClient(issuex.ForgeTypeGitLab)},
		{testforge.Name, testforge.MaxBodyLength, func(t *testing.T) (issuex.Client, func() int) {
			srv := testforge.NewServer(t)
			return newTestForgeClient(t, srv), srv.Count
		}},
	}
	for _, w := range []struct {
		name, field string
		write       func(issuex.Client, string) error
	}{
		{"AddComment", "comment", func(c issuex.Client, s string) error { _, err := c.AddComment(ctx, issue, s); return err }},
		{"CreateIssue", "body", func(c issuex.Client, s string) error {
			_, err := c.CreateIssue(ctx, repo, issuex.CreateIssueRequest{Title: "t", Body: s})
			return err
		}},
		{"UpdateIssue", "body", func(c issuex.Client, s string) error {
			_, err := c.UpdateIssue(ctx, issue, issuex.UpdateIssueRequest{Body: &s})
			return err
		}},
		{"CloseIssue", "comment", func(c issuex.Client, s string) error { return c.CloseIssue(ctx, issue, s) }},
		{"CreatePullRequest", "body", func(c issuex.Client, s string) error {
			_, err := c.CreatePullRequest(ctx, repo, issuex.CreatePullRequestRequest{Title: "t", Body: s, Head: "h", Base: "b"})
			return err
		}},
		{"PostReviewComment", "comment", func(c issuex.Client, s string) error { return c.PostReviewComment(ctx, pull, s) }},
	} {
		t.Run(w.name, func(t *testing.T) {
			for _, f := range forges {
				c, count := f.open(t)
				if got := issuex.MaxBodyLength(c); got != f.limit {
					t.Errorf("%s: MaxBodyLength = %d, want the registered %d", f.name, got, f.limit)
				}
				// 'é' is two bytes: the limit counts code points, not bytes.
				atLimit := strings.Repeat("é", f.limit)
				if err := w.write(c, atLimit); err != nil || count() == 0 {
					t.Fatalf("%s: a %s of %d code points: err %v, %d requests; want it sent", f.name, w.field, f.limit, err, count())
				}
				before := count()
				err := w.write(c, atLimit+"é")
				var e *issuex.BodyLimitError
				if !errors.As(err, &e) || e.Field != w.field || e.Length != f.limit+1 || e.Limit != f.limit {
					t.Errorf("%s: err %#v; want a BodyLimitError of %s, %d, %d", f.name, err, w.field, f.limit+1, f.limit)
				}
				if n := count(); n != before {
					t.Errorf("%s: %d requests after the refusal, want still %d", f.name, n, before)
				}
			}
		})
	}
}

// recordedClient opens a client of a forge with a token, its requests
// answered from memory.
func recordedClient(forge issuex.ForgeType) func(t *testing.T) (issuex.Client, func() int) {
	return func(t *testing.T) (issuex.Client, func() int) {
		rec := &issuex.RecordingTransport{}
		c, err := issuex.New(issuex.Config{Forge: forge, Token: "t", Transport: rec})
		if err != nil {
			t.Fatal(err)
		}
		return c, rec.Count
	}
}

// A forge registered as not taking assignees by name gets an update or a new
// issue without them, and an update that sets nothing but assignees is
// refused, naming the forge, before its adapter sees it.
func TestClient_LeavesOutAssigneesAForgeDoesNotTakeByName(t *testing.T) {
	ctx := context.Background()
	repo := issuex.Repo{Owner: "o", Name: "r"}
	ref := issuex.IssueRef{Repo: repo, Number: 1}
	srv := testforge.NewServer(t)
	c := newTestForgeClient(t, srv)

	if _, err := c.UpdateIssue(ctx, ref, issuex.UpdateIssueRequest{Title: new("t"), Assignees: new([]string{"ada"})}); err != nil {
		t.Fatalf("UpdateIssue(title and assignees): %v", err)
	}
	got := srv.LastUpdate()
	if _, has := got["assignees"]; got["title"] != "t" || has {
		t.Errorf("the forge received the update %v, want the title t and no assignees", got)
	}

	before := srv.Count()
	iss, err := c.UpdateIssue(ctx, ref, issuex.UpdateIssueRequest{Assignees: new([]string{"ada"})})
	if !errors.Is(err, issuex.ErrUnsupportedForge) || !strings.Contains(err.Error(), string(testforge.Name)) {
		t.Errorf("UpdateIssue(only assignees) error = %v, want ErrUnsupportedForge naming testforge", err)
	}
	if iss.Number != 0 || iss.Title != "" {
		t.Errorf("UpdateIssue(only assignees) = %+v, want the zero Issue", iss)
	}
	if n := srv.Count(); n != before {
		t.Errorf("the server received %d requests after the refusal, want still %d", n, before)
	}

	if _, err := c.CreateIssue(ctx, repo, issuex.CreateIssueRequest{Title: "t", Assignees: []string{"ada"}}); err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}
	reqs := srv.Requests()
	created := reqs[len(reqs)-1].Body
	if _, has := created["assignees"]; created["title"] != "t" || has {
		t.Errorf("the forge received the new issue %v, want the title t and no assignees", created)
	}
}

// Every operation the test forge's registration lists reaches its adapter,
// which sends it to the forge.
func TestClient_PassesEveryListedOperationToTheAdapter(t *testing.T) {
	if len(testForgeCalls) != 20 {
		t.Fatalf("the table calls %d operations, want every one of Client's 20", len(testForgeCalls))
	}
	srv := testforge.NewServer(t)
	c := newTestForgeClient(t, srv)
	for _, op := range testForgeRegistration(t).Operations {
		t.Run(string(op), func(t *testing.T) {
			call, ok := testForgeCalls[op]
			if !ok {
				t.Fatalf("no call for %s", op)
			}
			before := srv.Count()
			if err := call(c); err != nil {
				t.Errorf("%s: %v", op, err)
			}
			if n := srv.Count(); n <= before {
				t.Errorf("%s sent no request to the forge", op)
			}
		})
	}
}

// An operation the registration does not list is refused, naming the forge
// and the operation, with the operation's zero result, and nothing is sent.
func TestClient_RefusesAnOperationTheRegistrationDoesNotList(t *testing.T) {
	srv := testforge.NewServer(t)
	c := newTestForgeClient(t, srv)
	if slices.Contains(testForgeRegistration(t).Operations, issuex.OperationMergePullRequest) {
		t.Fatalf("testforge lists %s", issuex.OperationMergePullRequest)
	}
	before := srv.Count()
	ref := issuex.IssueRef{Repo: issuex.Repo{Owner: "o", Name: "r"}, Number: 2, IsPullRequest: true}
	res, err := c.MergePullRequest(context.Background(), ref, issuex.MergeOptions{})
	if !errors.Is(err, issuex.ErrUnsupportedForge) {
		t.Fatalf("MergePullRequest error = %v, want ErrUnsupportedForge", err)
	}
	if msg := err.Error(); !strings.Contains(msg, string(testforge.Name)) || !strings.Contains(msg, string(issuex.OperationMergePullRequest)) {
		t.Errorf("the error %q does not name testforge and %s", msg, issuex.OperationMergePullRequest)
	}
	if res != (issuex.MergeResult{}) {
		t.Errorf("MergePullRequest = %+v, want the zero MergeResult", res)
	}
	if n := srv.Count(); n != before {
		t.Errorf("the server received %d requests, want still %d", n, before)
	}
}

// A server builds a client of a forge registered outside issuex from a
// Config that names no forge: the registry tells the forge from the API URL,
// and a read, two pages of a list and an update reach that forge's server
// and no other.
func TestNew_ServesAForgeRegisteredOutsideIssuexWithoutNamingIt(t *testing.T) {
	const apiHost = "api.testforge.example.com"
	srv := testforge.NewServer(t)
	toServer := srv.Transport()
	var strays []string
	toTestForge := roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != apiHost {
			strays = append(strays, r.URL.String())
			return nil, errors.New("no server but the test forge's answers")
		}
		return toServer.RoundTrip(r)
	})

	c, err := issuex.New(issuex.Config{APIURL: "https://" + apiHost, Token: "tok", Transport: toTestForge})
	if err != nil || c == nil {
		t.Fatalf("New() = %v, %v; want a client of the test forge", c, err)
	}
	ctx := context.Background()
	repo := issuex.Repo{Owner: "o", Name: "r"}

	if got, err := c.GetRepository(ctx, repo); err != nil || got.FullName != "o/r" {
		t.Fatalf("GetRepository = %+v, %v; want the test server's repository", got, err)
	}
	first, err := c.ListIssues(ctx, repo, issuex.IssueFilter{}, issuex.Page{Size: 2})
	if err != nil || len(first.Items) != 1 || first.Items[0].Title != "first" || first.Next == "" {
		t.Fatalf("ListIssues, first page = %+v, %v; want the test server's first page and a position", first, err)
	}
	second, err := c.ListIssues(ctx, repo, issuex.IssueFilter{}, issuex.Page{Size: 2, Position: first.Next})
	if err != nil || len(second.Items) != 1 || second.Items[0].Title != "second" || second.Next != "" {
		t.Fatalf("ListIssues, second page = %+v, %v; want the test server's last page", second, err)
	}
	updated, err := c.UpdateIssue(ctx, issuex.IssueRef{Repo: repo, Number: 1}, issuex.UpdateIssueRequest{Body: new("")})
	if err != nil || updated.Number != 1 {
		t.Fatalf("UpdateIssue = %+v, %v; want the test server's issue", updated, err)
	}
	if body, ok := srv.LastUpdate()["body"]; !ok || body != "" {
		t.Errorf("the test server received the update %v, want the body cleared", srv.LastUpdate())
	}

	if n := srv.Count(); n != 4 {
		t.Errorf("the test server received %d requests, want 4: %+v", n, srv.Requests())
	}
	if len(strays) != 0 {
		t.Errorf("requests went to other servers: %v", strays)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
