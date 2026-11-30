package issuex_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agent-fox-dev/aflib/issuex"
)

// The exported read helpers stop at 8 MiB, and ReadResponse closes the body.
func TestReadResponseBody_StopsAt8MiB(t *testing.T) {
	largeBody := make([]byte, 10<<20) // 10 MB
	for i := range largeBody {
		largeBody[i] = byte(i % 256)
	}

	readBytes, err := issuex.ReadResponseBody(bytes.NewReader(largeBody))
	if err != nil {
		t.Fatalf("unexpected error reading response body: %v", err)
	}
	if len(readBytes) != 8388608 {
		t.Fatalf("expected response body capped at 8388608 bytes, got %d", len(readBytes))
	}

	// Verify LimitResponseBody directly
	r := issuex.LimitResponseBody(bytes.NewReader(largeBody))
	limitRead, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("unexpected error from LimitResponseBody: %v", err)
	}
	if len(limitRead) != 8388608 {
		t.Fatalf("expected LimitResponseBody capped at 8388608 bytes, got %d", len(limitRead))
	}

	// Small body reads completely
	smallBody := []byte("hello world")
	smallRead, err := issuex.ReadResponseBody(bytes.NewReader(smallBody))
	if err != nil {
		t.Fatalf("unexpected error reading small body: %v", err)
	}
	if string(smallRead) != "hello world" {
		t.Fatalf("expected 'hello world', got %q", string(smallRead))
	}

	// Nil reader returns nil, nil
	nilRead, err := issuex.ReadResponseBody(nil)
	if err != nil || nilRead != nil {
		t.Fatalf("expected nil, nil for nil reader, got %v, %v", nilRead, err)
	}

	// ReadResponse closes body
	resp := &http.Response{
		StatusCode: 200,
		Body:       io.NopCloser(bytes.NewReader(smallBody)),
	}
	respRead, err := issuex.ReadResponse(resp)
	if err != nil {
		t.Fatalf("unexpected error reading response: %v", err)
	}
	if string(respRead) != "hello world" {
		t.Fatalf("expected 'hello world', got %q", string(respRead))
	}
}

func TestUnreadableAnswer_FailsWithoutAResult(t *testing.T) {
	body33 := `{"full_name":"o/r","x":"abcdefg"}`
	for _, tc := range []struct {
		name    string
		limit   int64
		handler http.HandlerFunc
	}{
		{"a body over the body limit", 32, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body33))
		}},
		{"a body that ends before its declared length", 0, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte(`{"full_nam`))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			c, err := issuex.New(issuex.Config{Forge: issuex.ForgeTypeGitHub, APIURL: srv.URL, Token: "tok", MaxResponseBytes: tc.limit})
			if err != nil {
				t.Fatal(err)
			}
			repo, err := c.GetRepository(context.Background(), issuex.Repo{Owner: "o", Name: "r"})
			var e *issuex.Error
			if !errors.As(err, &e) || e.Kind != issuex.KindUnreadable {
				t.Fatalf("err = %v, want an *Error of kind unreadable", err)
			}
			if e.Status != http.StatusOK || e.Header.Get("Content-Type") != "application/json" {
				t.Errorf("Status %d, Content-Type %q: want the answer's", e.Status, e.Header.Get("Content-Type"))
			}
			if errors.Unwrap(e) == nil {
				t.Error("no cause")
			}
			if repo != (issuex.Repository{}) {
				t.Errorf("a partial result came back: %+v", repo)
			}
		})
	}
}

func TestUnreachableForge_FailsAsUnreachable(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refusedURL := "http://" + closed.Addr().String()
	_ = closed.Close()
	untrusted := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer untrusted.Close()

	for _, tc := range []struct {
		name      string
		apiURL    string
		transport http.RoundTripper
	}{
		{"the host name does not resolve", "https://forge.example.com",
			roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, &net.DNSError{Err: "no such host", Name: "forge.example.com", IsNotFound: true}
			})},
		{"the connection is refused", refusedURL, nil},
		{"the TLS handshake fails", untrusted.URL, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := issuex.New(issuex.Config{Forge: issuex.ForgeTypeGitHub, APIURL: tc.apiURL, Token: "tok", Transport: tc.transport})
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.GetRepository(context.Background(), issuex.Repo{Owner: "o", Name: "r"})
			var e *issuex.Error
			if !errors.As(err, &e) || e.Kind != issuex.KindUnreachable {
				t.Fatalf("err = %v, want an *Error of kind unreachable", err)
			}
			if e.Status != 0 {
				t.Errorf("Status = %d, want 0", e.Status)
			}
			if errors.Unwrap(e) == nil {
				t.Error("no cause")
			}
		})
	}
}
