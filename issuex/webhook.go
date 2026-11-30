package issuex

import (
	"errors"
	"net/http"
	"slices"
	"strings"
)

// Sentinel errors of a webhook delivery.
var (
	// ErrDeliveryUnverified indicates a delivery whose signature or token
	// does not authenticate it under the secret, or a secret that is empty.
	// Its message is the same whatever the cause.
	ErrDeliveryUnverified = errors.New("webhook delivery not verified")

	// ErrDeliveryIdentity indicates a verified delivery without a valid id or
	// event name.
	ErrDeliveryIdentity = errors.New("webhook delivery has no valid id or event name")

	// ErrDeliveryMalformed indicates a delivery body that is not one JSON
	// object, or lacks a field its event requires.
	ErrDeliveryMalformed = errors.New("malformed webhook delivery body")
)

// DeliveryError is a delivery refused for one field: the id or the event
// name of a verified delivery (ErrDeliveryIdentity), or a field of its body
// (ErrDeliveryMalformed).
type DeliveryError struct {
	// Field names what is wrong: "id", "event", "body" when the body is not
	// one JSON object, or the dotted path of a body's field ("issue.number").
	Field string
	// Err is ErrDeliveryIdentity or ErrDeliveryMalformed.
	Err error
}

func (e *DeliveryError) Error() string { return e.Err.Error() + ": " + e.Field }

// Unwrap returns Err, so errors.Is finds the sentinel.
func (e *DeliveryError) Unwrap() error { return e.Err }

// Delivery is the identity of a verified delivery.
type Delivery struct {
	// ID is the delivery's id, unique per delivery: 1 to 255 characters from
	// the space to the tilde.
	ID string
	// Event is the forge's name of the delivery's event ("issues",
	// "Issue Hook").
	Event string
}

// Reduction is what a delivery's body says, in no forge's terms.
type Reduction struct {
	// Repository is the path of the repository the delivery is about
	// ("owner/name"); empty when the body gives none.
	Repository string
	// Sender is the login of the user who caused the delivery; empty when
	// the body gives none.
	Sender string
	// Events are the forge-neutral events of the delivery, possibly none.
	Events []Event
}

// EventKind is the kind of a forge-neutral event.
type EventKind string

// The kinds of a forge-neutral event.
const (
	EventIssue       EventKind = "issue"
	EventComment     EventKind = "comment"
	EventPullRequest EventKind = "pull_request"
	EventPush        EventKind = "push"
)

// Event is one forge-neutral event of a delivery. A field the event's kind
// does not carry, or the body does not give, is empty.
type Event struct {
	// Kind is the event's kind.
	Kind EventKind
	// Action is what happened ("opened", "labeled", "merged"); empty for a
	// push.
	Action string
	// Number is the issue's or pull request's number.
	Number int
	// URL is the web URL of the issue, pull request or comment.
	URL string
	// Title is the issue's title.
	Title string
	// Labels are the names of the issue's labels.
	Labels []string
	// Label is the name of the label a labeled or unlabeled event adds or
	// removes.
	Label string
	// OnPullRequest reports whether a comment is on a pull request.
	OnPullRequest bool
	// HeadBranch and BaseBranch are a pull request's branches.
	HeadBranch string
	BaseBranch string
	// Ref, Before and After are a push's ref and the commits before and
	// after it.
	Ref    string
	Before string
	After  string
}

// WebhookScheme is how a forge marks, signs and names its webhook
// deliveries: what a registration's Webhook holds. The forge gives what
// differs between forges in the fields; the methods apply the rules every
// forge shares, so a forge registered by any package gets them (ADR 05).
type WebhookScheme struct {
	// Header marks a delivery as the forge's and carries what authenticates
	// it: a signature of the body, or a token.
	Header string
	// ByHeader reports whether Header's value alone authenticates a delivery,
	// with no need of its body.
	ByHeader bool
	// Authenticates reports whether Header's single value authenticates body
	// under secret, comparing in constant time. It is called only with a
	// non-empty secret. Nil authenticates nothing.
	Authenticates func(value string, body []byte, secret string) bool
	// IDHeaders are the headers that carry the delivery's id, in order of
	// preference.
	IDHeaders []string
	// EventHeader is the header that carries the event name.
	EventHeader string
	// RepositoryField is the dotted path of the repository's path in a body.
	RepositoryField string
	// SenderFields are the dotted paths of the sender's login in a body; the
	// first that is a string is the sender.
	SenderFields []string
	// Events reduces a body, already known to be one JSON object, to events.
	// Nil reduces every body to no events.
	Events func(event string, body []byte) ([]Event, error)
}

// maxDeliveryID is the longest delivery id, in bytes, Verify accepts.
const maxDeliveryID = 255

// Recognises reports whether a delivery's headers are in the scheme: whether
// its Header is present with at least one value, whatever the letter case of
// its name and whatever the value. It reads no body and needs no secret. A
// nil scheme recognises nothing.
func (s *WebhookScheme) Recognises(h http.Header) bool {
	return s != nil && s.Header != "" && len(headerValues(h, s.Header)) > 0
}

// HeaderOnly reports whether the scheme authenticates a delivery by its
// headers alone, so a caller may verify it, with a nil body, before reading
// the body.
func (s *WebhookScheme) HeaderOnly() bool { return s != nil && s.ByHeader }

// Verify authenticates a delivery under secret and gives its id and event
// name.
//
// A delivery is refused with ErrDeliveryUnverified, itself, when the secret
// is empty (an empty secret verifies nothing), when the scheme's Header does
// not appear exactly once, or when its value does not authenticate the body.
// The message is the same for every cause and holds neither the secret nor
// a header's value, and the refusal comes before the id and the event name
// are looked at, so a sender that cannot authenticate learns nothing else
// (ADR 05). A verified delivery is then refused with a *DeliveryError of
// ErrDeliveryIdentity when its id, the first value of the first IDHeaders
// header present, is empty, longer than 255 bytes or holds a byte outside the
// space to the tilde (Field "id"), or when its event name is absent or empty
// (Field "event"). Every refusal gives the zero Delivery.
func (s *WebhookScheme) Verify(h http.Header, body []byte, secret string) (Delivery, error) {
	if !s.authenticates(h, body, secret) {
		return Delivery{}, ErrDeliveryUnverified
	}
	return s.identity(h)
}

// authenticates reports whether a delivery verifies under secret: a
// non-empty secret, the scheme's Header exactly once, and its value
// authenticating the body.
func (s *WebhookScheme) authenticates(h http.Header, body []byte, secret string) bool {
	if s == nil || secret == "" || s.Header == "" || s.Authenticates == nil {
		return false
	}
	values := headerValues(h, s.Header)
	return len(values) == 1 && s.Authenticates(values[0], body, secret)
}

// identity is the id and event name of a verified delivery, the id checked
// first.
func (s *WebhookScheme) identity(h http.Header) (Delivery, error) {
	var id string
	for _, name := range s.IDHeaders {
		if values := headerValues(h, name); len(values) > 0 {
			id = values[0]
			break
		}
	}
	if !validDeliveryID(id) {
		return Delivery{}, &DeliveryError{Field: "id", Err: ErrDeliveryIdentity}
	}
	var event string
	if values := headerValues(h, s.EventHeader); len(values) > 0 {
		event = values[0]
	}
	if event == "" {
		return Delivery{}, &DeliveryError{Field: "event", Err: ErrDeliveryIdentity}
	}
	return Delivery{ID: id, Event: event}, nil
}

// validDeliveryID reports whether id is 1 to 255 bytes, each from the space
// to the tilde.
func validDeliveryID(id string) bool {
	if id == "" || len(id) > maxDeliveryID {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x20 || id[i] > 0x7E {
			return false
		}
	}
	return true
}

// Reduce reduces a delivery's body to the repository, the sender and
// forge-neutral events. Until the forges' events are mapped, every body
// reduces to no events.
func (s *WebhookScheme) Reduce(event string, body []byte) (Reduction, error) {
	return Reduction{}, nil
}

// clone is a copy of the scheme that shares no slice with it, so changing
// the copy changes no registration; nil for nil.
func (s *WebhookScheme) clone() *WebhookScheme {
	if s == nil {
		return nil
	}
	c := *s
	c.IDHeaders = slices.Clone(s.IDHeaders)
	c.SenderFields = slices.Clone(s.SenderFields)
	return &c
}

// headerValues is every value of the header name in h, under every key that
// equals name in any letter case, so headers built without canonical keys are
// read too. The canonical key's values come first, then the other keys' in
// the order of their names.
func headerValues(h http.Header, name string) []string {
	if name == "" {
		return nil
	}
	canonical := http.CanonicalHeaderKey(name)
	values := slices.Clone(h[canonical])
	var others []string
	for k := range h {
		if k != canonical && strings.EqualFold(k, name) {
			others = append(others, k)
		}
	}
	slices.Sort(others)
	for _, k := range others {
		values = append(values, h[k]...)
	}
	return values
}
