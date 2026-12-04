package integrations

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type providerRoundTrip func(*http.Request) (*http.Response, error)

func (f providerRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProviderRejectsMalformedHTTPBeforeSending(t *testing.T) {
	client := &http.Client{Transport: providerRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("transport received an invalid request")
		return nil, errors.New("invalid request sent")
	})}
	for _, test := range []struct {
		name string
		req  Request
		want string
	}{
		{"unsupported form value", Request{Method: http.MethodPatch, Params: map[string]any{"invalid": make(chan int)}}, "unsupported type"},
		{"invalid HTTP method", Request{Method: "GET PUT"}, "invalid provider request"},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, status, err := send(t.Context(), client, Target{Type: "github", URL: "https://provider.example"}, test.req, nil)
			if raw != nil || status != 0 || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("provider request = %q, %d, %v, want %q", raw, status, err, test.want)
			}
		})
	}
}

type providerInterruptedBody struct{}

func (providerInterruptedBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func (providerInterruptedBody) Close() error             { return nil }

func TestProviderPreservesStatusWhenResponseBodyReadFails(t *testing.T) {
	client := &http.Client{Transport: providerRoundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusAccepted, Body: providerInterruptedBody{}}, nil
	})}
	raw, status, err := send(t.Context(), client, Target{Type: "github", URL: "https://provider.example"}, Request{Method: http.MethodGet}, nil)
	if raw != nil || status != http.StatusAccepted || err == nil || err.Error() != "provider response unavailable" {
		t.Fatalf("provider response = %q, %d, %v", raw, status, err)
	}
}
