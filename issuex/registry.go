package issuex

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// Forge is the registration of one forge: every rule that differs between
// forges, given once by the forge's own package through Register.
type Forge struct {
	// Name is the forge's name, as Config.Forge names it: lower-case letters
	// a to z, digits and hyphens.
	Name ForgeType
	// RecognisesHost reports whether a web host, normalised (lower-case,
	// without port and "www."), is one of the forge's. A host that no
	// registered forge, or more than one, recognises is no forge's: the order
	// of registration never decides. Nil recognises no host.
	RecognisesHost func(host string) bool
	// RecognisesAPIURL reports whether an API URL, the whole of it, is the
	// forge's. Like a host, an API URL more than one forge recognises is
	// ambiguous. Nil recognises no API URL.
	RecognisesAPIURL func(apiURL string) bool
	// DefaultAPIURL is the API URL of a normalised web host of the forge; an
	// empty host is the forge's public host. New sends to it when the Config
	// gives no API URL.
	DefaultAPIURL func(host string) string
	// MaxBodyLength is the longest text, in code points, the forge takes as
	// the body of an issue or pull request, or as a comment. The client New
	// returns refuses a longer one with a *BodyLimitError before the adapter
	// sees it, and MaxBodyLength(c) reports it; zero or less is GitHub's
	// limit, the smallest known.
	MaxBodyLength int
	// AssigneesByName reports whether the forge takes the assignees of an
	// issue by their names. When it does not, the client New returns leaves
	// them out of a new issue and an update, and refuses an update that sets
	// nothing else with ErrUnsupportedForge.
	AssigneesByName bool
	// Operations are the operations of Client the forge supports. The client
	// New returns refuses any other with ErrUnsupportedForge, sending nothing.
	Operations []Operation
	// IssueURL is the https web URL of an issue or pull request of the
	// forge, as IssueRef.URL returns it; its Repo.Host is set, without a
	// scheme. IssueRef.URL puts http in place of https for a host given with
	// http://.
	IssueURL func(ref IssueRef) string
	// ParseIssueURL reads the web URL of an issue or pull request of the
	// forge, whose host the forge already recognises, as ParseIssueURL
	// returns it; ParseIssueURL sets the reference's Repo.Host to the URL's
	// normalised host. False when the URL is not of the forge's shape.
	ParseIssueURL func(u *url.URL) (IssueRef, bool)
	// New builds the forge's client from a resolved Config: its forge
	// decided and every empty setting filled with its default.
	New func(cfg Config) (Client, error)
	// Webhook is the scheme of the forge's webhook deliveries: how they are
	// recognised, verified and reduced to forge-neutral events. Nil when the
	// forge has none; DeliveryForge passes over such a forge.
	Webhook *WebhookScheme
}

// Operation is one operation of Client that sends a request to the forge,
// named as the Client method is. Authenticated and Close send nothing and are
// not operations: every client has them.
type Operation string

// The operations of Client.
const (
	OperationGetRepository     Operation = "GetRepository"
	OperationCreateIssue       Operation = "CreateIssue"
	OperationReadIssue         Operation = "ReadIssue"
	OperationUpdateIssue       Operation = "UpdateIssue"
	OperationCloseIssue        Operation = "CloseIssue"
	OperationListIssues        Operation = "ListIssues"
	OperationAddComment        Operation = "AddComment"
	OperationListComments      Operation = "ListComments"
	OperationAddLabels         Operation = "AddLabels"
	OperationRemoveLabel       Operation = "RemoveLabel"
	OperationEnsureLabel       Operation = "EnsureLabel"
	OperationCreatePullRequest Operation = "CreatePullRequest"
	OperationReadPullRequest   Operation = "ReadPullRequest"
	OperationListChangedFiles  Operation = "ListChangedFiles"
	OperationGetPRState        Operation = "GetPRState"
	OperationListCheckRuns     Operation = "ListCheckRuns"
	OperationListReviews       Operation = "ListReviews"
	OperationPostReviewComment Operation = "PostReviewComment"
	OperationMergePullRequest  Operation = "MergePullRequest"
	OperationClosePullRequest  Operation = "ClosePullRequest"
)

// allOperations is every operation of Client, in the order Client declares
// them: a forge that supports them all lists these.
func allOperations() []Operation {
	return []Operation{
		OperationGetRepository, OperationCreateIssue, OperationReadIssue,
		OperationUpdateIssue, OperationCloseIssue, OperationListIssues,
		OperationAddComment, OperationListComments, OperationAddLabels,
		OperationRemoveLabel, OperationEnsureLabel, OperationCreatePullRequest,
		OperationReadPullRequest, OperationListChangedFiles, OperationGetPRState,
		OperationListCheckRuns, OperationListReviews, OperationPostReviewComment,
		OperationMergePullRequest, OperationClosePullRequest,
	}
}

var (
	registryMu sync.RWMutex
	registry   []Forge
)

// Register adds a forge to the registry, after every forge registered before
// it; an adapter package calls it from init. The registration lasts for the
// process: it can be neither removed nor replaced.
//
// Register panics, naming the forge and leaving the registry as it was, when
// the name is empty, holds a character other than a to z, 0 to 9 and the
// hyphen, or is already registered, and when the registration has no New:
// each is a programming error of the adapter package, found at start-up.
func Register(f Forge) {
	if err := checkForgeName(f.Name); err != nil {
		panic(fmt.Sprintf("issuex: cannot register forge %q: %v", string(f.Name), err))
	}
	if f.New == nil {
		panic(fmt.Sprintf("issuex: cannot register forge %q: the registration has no New", string(f.Name)))
	}
	f.Operations = slices.Clone(f.Operations)
	f.Webhook = f.Webhook.clone()

	registryMu.Lock()
	defer registryMu.Unlock()
	if slices.ContainsFunc(registry, func(r Forge) bool { return r.Name == f.Name }) {
		panic(fmt.Sprintf("issuex: cannot register forge %q: a forge of that name is already registered", string(f.Name)))
	}
	registry = append(registry, f)
}

// checkForgeName refuses a forge name that is empty or holds a character
// other than a to z, 0 to 9 and the hyphen.
func checkForgeName(name ForgeType) error {
	if name == "" {
		return errors.New("the name is empty")
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return fmt.Errorf("the name holds %q; a forge name holds only a to z, 0 to 9 and -", r)
		}
	}
	return nil
}

// Forges returns the registered forges in registration order: github and
// gitlab first, then the forges other packages registered. Each is a copy:
// changing one changes no registration.
func Forges() []Forge {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := slices.Clone(registry)
	for i := range out {
		out[i].Operations = slices.Clone(out[i].Operations)
		out[i].Webhook = out[i].Webhook.clone()
	}
	return out
}

// DeliveryForge is the registration of the forge whose webhook scheme
// recognises a delivery's headers: the first in registration order, so
// headers carrying both GitHub's and GitLab's header are GitHub's. A forge
// registered without a scheme is passed over. False, with the zero Forge,
// when no scheme recognises the headers. The delivery still has to verify.
//
// The answer is a copy, like those of Forges: changing it changes no
// registration. The schemes run outside the registry's lock, as the other
// rules of a registration do.
func DeliveryForge(h http.Header) (Forge, bool) {
	registryMu.RLock()
	all := slices.Clone(registry)
	registryMu.RUnlock()
	for _, f := range all {
		if f.Webhook != nil && f.Webhook.Recognises(h) {
			f.Operations = slices.Clone(f.Operations)
			f.Webhook = f.Webhook.clone()
			return f, true
		}
	}
	return Forge{}, false
}

// registered is the registration of the forge named name; false when no
// forge of that name is registered.
func registered(name ForgeType) (Forge, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	for _, f := range registry {
		if f.Name == name {
			return f, true
		}
	}
	return Forge{}, false
}

// recognising is the registered forges, in registration order, whose rule
// (rule picks it from a registration) holds for s. The rules run outside the
// registry's lock: they are the adapter packages' code.
func recognising(s string, rule func(Forge) func(string) bool) []Forge {
	registryMu.RLock()
	all := slices.Clone(registry)
	registryMu.RUnlock()
	var out []Forge
	for _, f := range all {
		if r := rule(f); r != nil && r(s) {
			out = append(out, f)
		}
	}
	return out
}

func hostRule(f Forge) func(string) bool   { return f.RecognisesHost }
func apiURLRule(f Forge) func(string) bool { return f.RecognisesAPIURL }

// forgeOfHost is the one registered forge that recognises a web host; false
// when none does, and when more than one does.
func forgeOfHost(host string) (Forge, bool) {
	h := normHost(host)
	if h == "" {
		return Forge{}, false
	}
	fs := recognising(h, hostRule)
	if len(fs) != 1 {
		return Forge{}, false
	}
	return fs[0], true
}

// recognisedHost reports whether exactly one registered forge recognises a
// web host.
func recognisedHost(host string) bool {
	_, ok := forgeOfHost(host)
	return ok
}

// forgeNames is the names of forges, for a message: "github and gitlab".
func forgeNames(fs []Forge) string {
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = string(f.Name)
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
