package integrations

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestProviderFormEncodesScalarAndIndexedArrayValues(t *testing.T) {
	got, err := form(map[string]any{
		"name": "two words", "enabled": true, "disabled": false,
		"limit": 1.25, "omitted": nil,
		"items":    []any{"name", false, map[string]any{"id": "value"}},
		"metadata": map[string]any{"scope": "fixture"},
	})
	want := url.Values{
		"name": {"two words"}, "enabled": {"true"}, "disabled": {"false"}, "limit": {"1.25"},
		"items[0]": {"name"}, "items[1]": {"false"}, "items[2]": {`{"id":"value"}`},
		"metadata": {`{"scope":"fixture"}`},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("provider form = %v, error = %v, want %v", got, err, want)
	}
	for _, value := range []any{make(chan int), []any{make(chan int)}} {
		if _, err := form(map[string]any{"invalid": value}); err == nil {
			t.Fatalf("encoded unsupported value %T", value)
		}
	}
}

func TestGitHubProviderForwardsQueryAndConditionalHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/events" || req.URL.Query().Get("limit") != "25" {
			t.Errorf("GitHub fixture received %s %s", req.Method, req.URL)
		}
		if req.Header.Get("If-None-Match") != `"version-1"` || req.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("GitHub request did not preserve authentication and conditional headers")
		}
		w.Header().Set("ETag", `"version-1"`)
		w.Header().Set("X-Poll-Interval", "30")
		w.Header().Set("Retry-After", strings.Repeat("1", 1025))
		w.WriteHeader(http.StatusNotModified)
	}))
	defer server.Close()
	headers := make(map[string]string)
	body, code, err := send(t.Context(), server.Client(), Target{Type: "github", URL: server.URL}, Request{
		Method: http.MethodGet, Path: "events", Secret: "fixture-token", ETag: `"version-1"`,
		Params: map[string]any{"limit": float64(25)},
	}, headers)
	if err != nil || code != http.StatusNotModified || string(body) != "{}" {
		t.Fatalf("conditional provider response = %s, %d, %v", body, code, err)
	}
	if headers["etag"] != `"version-1"` || headers["x-poll-interval"] != "30" || headers["retry-after"] != "" {
		t.Fatalf("unexpected provider metadata: %v", headers)
	}
}

func TestAsanaProviderValidatesJSONAndBoundsResponses(t *testing.T) {
	for _, tc := range []struct {
		name, payload, wantBody, wantError string
	}{
		{"nested data", `{"data":{"id":"fixture"}}`, `{"id":"fixture"}`, ""},
		{"empty body", "", "{}", ""},
		{"missing data", `{"status":"ok"}`, "", "invalid Asana response"},
		{"invalid JSON", `{"data"`, "", "invalid provider response"},
		{"oversized reply", strings.Repeat("x", (1<<20)+1), "", "provider response unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodPost || req.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
					t.Errorf("unexpected configured request: %s %v", req.Method, req.Header)
				}
				if err := req.ParseForm(); err != nil || req.PostForm.Get("name") != "name & more" {
					t.Errorf("provider form = %v, error = %v", req.PostForm, err)
				}
				if _, err := io.WriteString(w, tc.payload); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			body, code, err := send(t.Context(), server.Client(), Target{Type: "asana", URL: server.URL}, Request{
				Method: http.MethodPost, Path: "tasks", Params: map[string]any{"name": "name & more"}, Secret: "fixture-token",
			}, nil)
			if code != http.StatusOK {
				t.Fatalf("unexpected provider status %d: %v", code, err)
			}
			if tc.wantError == "" {
				if err != nil || string(body) != tc.wantBody {
					t.Fatalf("provider response = %q, %v, want %q", body, err, tc.wantBody)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("provider error = %v, want %q", err, tc.wantError)
			}
		})
	}
}
