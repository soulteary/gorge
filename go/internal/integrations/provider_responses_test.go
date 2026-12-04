package integrations

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestGitHubProviderReturnsOnlyBoundedPollingHeaders(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/repos/org/project/events" ||
			req.URL.Query().Get("page") != "2" || req.URL.Query().Get("per_page") != "10" {
			t.Fatalf("unexpected polling request: %s %s", req.Method, req.URL)
		}
		if req.Header.Get("Authorization") != "Bearer fixture" || req.Header.Get("If-None-Match") != `"current"` {
			t.Fatalf("unexpected polling request headers: %v", req.Header)
		}
		return &http.Response{
			StatusCode: http.StatusNotModified,
			Header: http.Header{
				"Etag": {`"current"`}, "X-Poll-Interval": {"30"},
				"X-Ratelimit-Remaining": {strings.Repeat("9", 1025)},
				"Set-Cookie":            {"internal=fixture"},
			},
			Body: io.NopCloser(strings.NewReader("")),
		}, nil
	})}
	headers := map[string]string{}
	response, status, err := send(t.Context(), client, Target{Type: "github", URL: "https://api.github.com"}, Request{
		Method: http.MethodGet, Path: "repos/org/project/events", Secret: "fixture", ETag: `"current"`,
		Params: map[string]any{"page": "2", "per_page": float64(10)},
	}, headers)
	if err != nil || status != http.StatusNotModified || string(response) != "{}" {
		t.Fatalf("poll returned %d, %s, %v", status, response, err)
	}
	if len(headers) != 2 || headers["etag"] != `"current"` || headers["x-poll-interval"] != "30" {
		t.Fatalf("poll leaked or discarded a response header: %v", headers)
	}
}

func TestProviderResponseErrorsPreserveHTTPStatus(t *testing.T) {
	for _, tc := range []struct {
		name, provider, body, want string
		status                     int
	}{
		{"empty success", "github", "", "{}", http.StatusNoContent},
		{"unwrapped Asana", "asana", `{"data":{"id":"115"}}`, `{"id":"115"}`, http.StatusOK},
		{"missing Asana data", "asana", `{"extra":"value"}`, "invalid Asana response", http.StatusOK},
		{"invalid GitHub JSON", "github", "unavailable", "invalid provider response", http.StatusOK},
		{"large GitHub response", "github", strings.Repeat(" ", 1024*1024+1), "provider response unavailable", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			body, status, err := Send(t.Context(), client, Target{Type: tc.provider, URL: "https://provider.example.test"}, Request{Method: http.MethodGet, Path: "user"})
			if status != tc.status {
				t.Fatalf("status = %d, want %d", status, tc.status)
			}
			if err != nil {
				if err.Error() != tc.want || len(body) != 0 {
					t.Fatalf("response = %s, %v", body, err)
				}
			} else if string(body) != tc.want {
				t.Fatalf("response = %s, want %s", body, tc.want)
			}
		})
	}
}

func TestProviderDoesNotReturnTransportErrorDetails(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("upstream connection hint contains fixture credential")
	})}
	body, status, err := Send(t.Context(), client, Target{Type: "github", URL: "https://api.github.com"}, Request{Method: http.MethodGet, Path: "user", Secret: "fixture"})
	if err == nil || err.Error() != "provider outcome unavailable" || status != 0 || body != nil {
		t.Fatalf("transport returns %s, %d, %v", body, status, err)
	}
}
