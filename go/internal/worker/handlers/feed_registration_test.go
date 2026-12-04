package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soulteary/gorge/go/internal/contracts"
	"github.com/soulteary/gorge/go/internal/worker"
)

func TestRegisteredFeedPolicyUsesNativeSnapshotAndKeepsLegacyDelegate(t *testing.T) {
	calls := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/worker.execute" {
			http.NotFound(w, req)
			return
		}
		if err := req.ParseForm(); err != nil {
			http.Error(w, "invalid form", http.StatusBadRequest)
			return
		}
		var p struct{ Phase string }
		if err := json.Unmarshal([]byte(req.Form.Get("params")), &p); err != nil {
			http.Error(w, "invalid parameters", http.StatusBadRequest)
			return
		}
		calls <- p.Phase
		replies := map[string]string{"capabilities": "capabilities", "prepare": "prepared", "execute": "success"}
		_, _ = io.WriteString(w, `{"result":{"executionVersion":1,"result":"`+replies[p.Phase]+`"}}`)
	}))
	defer server.Close()
	policy := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(policy, []byte(`{"silent":true,"uris":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	registry := worker.NewRegistry()
	RegisterWithFeedPolicy(registry, server.URL, "local-fixture", policy)
	handler, found := registry.Get("FeedPublisherHTTPWorker")
	if !found || !registry.HasFallback() || !registry.Has("HeraldWebhookWorker") {
		t.Fatal("Conduit fallback or native feed registration missing")
	}
	expires := time.Now().Add(time.Minute).Unix()
	task := &contracts.Task{ID: 12, TaskClass: "FeedPublisherHTTPWorker", LeaseOwner: "local-worker", LeaseExpires: &expires}
	if err := handler(t.Context(), task, json.RawMessage(`{"deliveryVersion":1,"body":"story"}`)); err != nil || len(calls) != 0 {
		t.Fatalf("silent native policy reached Conduit: %v, calls=%d", err, len(calls))
	}
	var result *worker.Completion
	if err := handler(t.Context(), task, json.RawMessage(`{"object":"legacy-story"}`)); !errors.As(err, &result) {
		t.Fatalf("legacy delivery result = %v", err)
	}
	observed := make([]string, 0, len(calls))
	for len(calls) > 0 {
		observed = append(observed, <-calls)
	}
	if !slices.Equal(observed, []string{"capabilities", "prepare", "execute"}) {
		t.Fatalf("unexpected Conduit call sequence %v", observed)
	}
}

func TestDelegateStopsWhenPreparationDoesNotPermitExecution(t *testing.T) {
	for _, tc := range []struct{ name, reply, want string }{
		{"unsupported version", `{"executionVersion":0,"result":"prepared"}`, "does not support execution protocol"},
		{"unexpected policy", `{"executionVersion":1,"result":"waiting"}`, "unexpected preparation result"},
		{"renewal unavailable", `{"executionVersion":1,"result":"prepared","leaseDuration":90}`, "queue renewal client unavailable"},
		{"invalid preparation JSON", `"unexpected"`, "cannot unmarshal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					http.Error(w, "invalid form", http.StatusBadRequest)
					return
				}
				raw := r.Form.Get("params")
				switch readPreparationPhase(raw) {
				case "capabilities":
					_, _ = io.WriteString(w, `{"result":{"executionVersion":1,"result":"capabilities"}}`)
				case "prepare":
					_, _ = io.WriteString(w, `{"result":`+tc.reply+`}`)
				default:
					t.Error("unapproved task reached execution")
					http.Error(w, "unexpected execution", http.StatusBadRequest)
				}
			}))
			defer server.Close()
			handler := NewConduitDelegateHandler(NewConduitClient(server.URL, "fixture"))
			expiry := time.Now().Add(time.Minute).Unix()
			task := &contracts.Task{ID: 17, TaskClass: "RecordedWorker", LeaseOwner: "fixture", LeaseExpires: &expiry}
			err := handler(t.Context(), task, json.RawMessage(`{}`))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("handler returned %v, want %q", err, tc.want)
			}
		})
	}
}

func readPreparationPhase(raw string) string {
	var parameters struct{ Phase string }
	_ = json.Unmarshal([]byte(raw), &parameters)
	return parameters.Phase
}
