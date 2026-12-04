package integrations

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestJiraTransportSignsReadAndCommentRequests(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	target := Target{Type: "jira", URL: "https://jira.example.test", PrivateKey: encodeOAuthPKCS8(t, key), ConsumerKey: "gorge-fixture"}
	for _, tc := range []struct {
		method, path string
		params       map[string]any
	}{
		{http.MethodGet, "rest/api/2/issue/DEV-1", map[string]any{"expand": "names"}},
		{http.MethodPost, "rest/api/2/issue/DEV-1/comment", map[string]any{"body": "fixture comment"}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			client := &http.Client{Transport: providerRoundTrip(func(req *http.Request) (*http.Response, error) {
				assertJiraProviderRequest(t, req, tc.method, tc.path)
				return providerFixtureResponse(`{"id":"jira-fixture"}`), nil
			})}
			result, status, err := Send(t.Context(), client, target, Request{
				Method: tc.method, Path: tc.path, Params: tc.params, Secret: "local-token",
			})
			if err != nil || status != http.StatusOK || string(result) != `{"id":"jira-fixture"}` {
				t.Fatalf("Jira response = %s, %d, %v", result, status, err)
			}
		})
	}
}

func assertJiraProviderRequest(t *testing.T, req *http.Request, method, path string) {
	t.Helper()
	if req.URL.Path != "/"+path || req.Method != method {
		t.Fatalf("provider received %s %s", req.Method, req.URL.Path)
	}
	header := req.Header.Get("Authorization")
	if !strings.HasPrefix(header, "OAuth ") || !strings.Contains(header, `oauth_signature="`) || !strings.Contains(header, `oauth_token="local-token"`) {
		t.Fatal("expected OAuth credentials and signature")
	}
	if method == http.MethodGet {
		if req.URL.Query().Get("expand") != "names" {
			t.Fatalf("Jira expansion removed: %q", req.URL.RawQuery)
		}
		return
	}
	var doc map[string]string
	if err := json.NewDecoder(req.Body).Decode(&doc); err != nil || doc["body"] != "fixture comment" {
		t.Fatalf("Jira comment = %v, %v", doc, err)
	}
}

func TestJiraTransportRejectsInvalidSerializationAndSigningBeforeHTTP(t *testing.T) {
	client := &http.Client{Transport: providerRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("invalid request reached HTTP transport")
		return nil, errors.New("unexpected provider call")
	})}
	target := Target{Type: "jira", URL: "https://jira.example.test", PrivateKey: "invalid test key"}
	for _, tc := range []struct {
		method string
		params map[string]any
		want   string
	}{
		{http.MethodGet, map[string]any{"bad": make(chan int)}, "unsupported type"},
		{http.MethodPost, map[string]any{"bad": make(chan int)}, "unsupported type"},
		{http.MethodGet, nil, "invalid OAuth signing key"},
	} {
		result, status, err := Send(t.Context(), client, target, Request{Method: tc.method, Path: "rest/api/2/issue/DEV-1", Params: tc.params})
		if result != nil || status != 0 || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("invalid Jira request = %s, %d, %v, want %q", result, status, err, tc.want)
		}
	}
}
