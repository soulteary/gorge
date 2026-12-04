package publisher

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublishPreservesRequestAndInterpretsResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		err    error
	}{
		{"accepted", http.StatusAccepted, nil},
		{"unauthorized", http.StatusUnauthorized, ErrCredentials},
		{"forbidden", http.StatusForbidden, ErrCredentials},
		{"redirect", http.StatusTemporaryRedirect, errors.New("notification endpoint failed")},
		{"upstream failure", http.StatusServiceUnavailable, errors.New("notification endpoint failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const payload = `{"event":"saved"}`
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/publish" {
					t.Errorf("unexpected request path %s", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				checkNotificationPost(t, r, payload)
				w.Header().Set("Location", "/unexpected")
				w.WriteHeader(tc.status)
			}))
			defer endpoint.Close()
			err := New().Publish(t.Context(), endpoint.URL+"/publish?source=worker&instance=old", "mail queue", []byte(payload))
			if tc.err == ErrCredentials && !errors.Is(err, ErrCredentials) {
				t.Fatalf("publish error = %v, want credentials rejection", err)
			}
			if tc.err == nil && err != nil || tc.err != nil && (err == nil || err.Error() != tc.err.Error()) {
				t.Fatalf("publish error = %v, want %v", err, tc.err)
			}
		})
	}
}

func checkNotificationPost(t *testing.T, r *http.Request, payload string) {
	t.Helper()
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
		t.Errorf("request method=%s content type=%q", r.Method, r.Header.Get("Content-Type"))
	}
	if source, instance := r.URL.Query().Get("source"), r.URL.Query()["instance"]; source != "worker" || len(instance) != 1 || instance[0] != "mail queue" {
		t.Errorf("request query = %v", r.URL.Query())
	}
	if body, err := io.ReadAll(r.Body); err != nil || string(body) != payload {
		t.Errorf("request body = %q, %v", body, err)
	}
}

func TestPublishRejectsInvalidRequestOrInterruptedResponse(t *testing.T) {
	for _, tc := range []struct{ name, path, want string }{
		{"invalid URL", "http://%", "invalid notification endpoint"},
		{"invalid request", "http://", "notification transport failed"},
		{"unsupported transport", "unsupported://localhost", "notification transport failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := New().Publish(t.Context(), tc.path, "mail", nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("publish error = %v, want %q", err, tc.want)
			}
		})
	}

	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "32")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "partial")
	}))
	defer endpoint.Close()
	err := New().Publish(t.Context(), endpoint.URL, "mail", nil)
	if err == nil || err.Error() != "notification endpoint failed" {
		t.Fatalf("interrupted response = %v", err)
	}
}
