package meilisearch

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMeiliIndexInitializationStopsOnExplicitDeleteFailure(t *testing.T) {
	for _, test := range []struct {
		name, outcome string
		status        int
	}{
		{"delete request rejected", "", http.StatusForbidden},
		{"delete task failed", `{"uid":1,"status":"failed","error":{"code":"permission_denied"}}`, http.StatusAccepted},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodDelete:
					w.WriteHeader(test.status)
					_, _ = io.WriteString(w, `{"taskUid":1}`)
				case r.Method == http.MethodGet && r.URL.Path == "/tasks/1":
					_, _ = io.WriteString(w, test.outcome)
				default:
					t.Errorf("initialization continued after deletion failed: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			backend := newBackend(hostFor(server.URL))
			if err := backend.InitIndex(nil); err == nil {
				t.Fatal("initialization ignored deletion failure")
			}
		})
	}
}

func TestMeiliIndexInitializationToleratesAsyncNotFoundAndChecksCreateReceipt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete:
			_, _ = io.WriteString(w, `{"taskUid":1}`)
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/1":
			_, _ = io.WriteString(w, `{"uid":1,"status":"failed","error":{"code":"index_not_found"}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/indexes":
			_, _ = io.WriteString(w, `{"taskUid":2}`)
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/2":
			_, _ = io.WriteString(w, `{"uid":2,"status":"failed","error":{"code":"invalid_index_uid"}}`)
		default:
			t.Errorf("unexpected initialization request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	backend := newBackend(hostFor(server.URL))
	if err := backend.InitIndex(nil); err == nil || !strings.Contains(err.Error(), "invalid_index_uid") {
		t.Fatalf("async create returned %v, want failed create receipt", err)
	}
}
