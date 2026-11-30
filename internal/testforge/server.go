package testforge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// Request is one request a Server received: its method, its path, its query
// and its JSON body decoded (nil when it had none).
type Request struct {
	Method string
	Path   string
	Query  url.Values
	Body   map[string]any
}

// Server is an httptest server standing for the test forge. It answers every
// path that holds the adapter's prefix with a canned JSON value and records
// each request it receives.
type Server struct {
	*httptest.Server

	mu         sync.Mutex
	requests   []Request
	lastUpdate map[string]any
}

// NewServer starts a Server, closed when the test ends.
func NewServer(t testing.TB) *Server {
	t.Helper()
	s := &Server{}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Requests returns the requests received so far, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Count is the number of requests received so far.
func (s *Server) Count() int {
	return len(s.Requests())
}

// LastUpdate is the body of the last issue update received, as sent; nil
// when there was none.
func (s *Server) LastUpdate() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastUpdate
}

// Transport sends every request to the server, whatever its scheme and host,
// so that a Config whose API URL names another host reaches it.
func (s *Server) Transport() http.RoundTripper {
	target, _ := url.Parse(s.URL)
	next := s.Client().Transport
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host, r.Host = target.Scheme, target.Host, target.Host
		return next.RoundTrip(r)
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// cannedObject decodes into every value an operation reads, its unknown
// fields ignored.
const cannedObject = `{"number":1,"title":"canned","state":"open","full_name":"o/r","default_branch":"main",` +
	`"id":1,"name":"canned","label":{"name":"canned"},"created":true,"merged":true,"sha":"abc","head_sha":"abc"}`

// secondPage is the position of the second page of tickets.
const secondPage = "2"

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	q := Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query()}
	var body map[string]any
	if json.NewDecoder(r.Body).Decode(&body) == nil {
		q.Body = body
	}
	_, path, ok := strings.Cut(r.URL.Path, prefix+"/")
	s.mu.Lock()
	s.requests = append(s.requests, q)
	if ok && r.Method == http.MethodPatch && strings.Contains(path, "/tickets/") {
		s.lastUpdate = body
	}
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"not found"}`))
		return
	}
	_, _ = w.Write([]byte(answer(r.Method, path, q.Query)))
}

// answer is the canned answer to a request for a path under the prefix: a
// page for a list, the canned object for anything else. The tickets of a
// repository come in two pages.
func answer(method, path string, query url.Values) string {
	if method != http.MethodGet {
		return cannedObject
	}
	switch path[strings.LastIndexByte(path, '/')+1:] {
	case "tickets":
		if query.Get("position") == secondPage {
			return `{"items":[{"number":2,"title":"second","state":"open"}],"next":""}`
		}
		return `{"items":[{"number":1,"title":"first","state":"open"}],"next":"` + secondPage + `"}`
	case "comments", "files", "checks", "reviews":
		return `{"items":[],"next":""}`
	}
	return cannedObject
}
