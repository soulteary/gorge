package integrations

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestOAuthResponseBoundsAndRejectionPrivacy(t *testing.T) {
	request := AuthRequest{Operation: "token", Params: map[string]string{
		"client_id": "fixture-client", "client_secret": "fixture-secret",
		"grant_type": "authorization_code", "code": "fixture-code",
	}}
	target := Target{Type: "asana", URL: "https://fixture.example.test/api/1.0"}
	for _, tc := range []struct {
		name, body, want string
		status           int
	}{
		{"missing token", `{"token_type":"bearer"}`, "invalid token response", http.StatusOK},
		{"invalid JSON", "{", "invalid token response", http.StatusOK},
		{"oversized response", strings.Repeat(" ", 65537), "authentication response unavailable", http.StatusOK},
		{"rejected exchange", `{"private":"fixture-internal"}`, "", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/-/oauth_token" || req.Method != http.MethodPost {
					t.Errorf("token request = %s %s", req.Method, req.URL)
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			out, err := Authenticate(t.Context(), client, target, request)
			if tc.want == "" {
				if err != nil || out.Status != tc.status || string(out.Result) != "{}" {
					t.Fatalf("token rejection = %+v, %v", out, err)
				}
				return
			}
			if err == nil || err.Error() != tc.want || len(out.Result) != 0 {
				t.Fatalf("invalid token response = %+v, %v, want %s", out, err, tc.want)
			}
		})
	}
}

func TestOAuthRejectsIncompleteGrantsBeforeCallingProvider(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("incomplete grant reached the provider")
		return nil, errors.New("unexpected request")
	})}
	for _, tc := range []struct {
		kind, action, grant, want string
	}{
		{"asana", "token", "authorization_code", "missing code"},
		{"asana", "token", "refresh_token", "missing refresh token"},
		{"jira", "access-token", "", "missing verifier"},
		{"jira", "other", "", "invalid OAuth1 operation"},
		{"twilio", "token", "", "unsupported authentication target"},
	} {
		t.Run(tc.kind+"/"+tc.grant+"/"+tc.action, func(t *testing.T) {
			req := AuthRequest{Operation: tc.action, Params: map[string]string{
				"client_id": "fixture", "client_secret": "fixture", "grant_type": tc.grant,
			}}
			out, err := Authenticate(t.Context(), client, Target{Type: tc.kind}, req)
			if err == nil || err.Error() != tc.want || len(out.Result) != 0 {
				t.Fatalf("incomplete OAuth grant = %+v, %v, want %q", out, err, tc.want)
			}
		})
	}
}
