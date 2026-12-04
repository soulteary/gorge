package worker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestExecutionClientPreservesFencingTokenAcrossOutcomes(t *testing.T) {
	expires := int64(1800000000)
	task := &contracts.Task{ID: 11, LeaseOwner: "worker-fixture", LeaseExpires: &expires}
	lease := contracts.ExecutionLease{TaskID: task.ID, LeaseOwner: task.LeaseOwner, LeaseExpires: expires}
	followups := []contracts.EnqueueRequest{{TaskClass: "Child", Data: "{}"}}
	wantFinalize := contracts.FinalizeRequest{ExecutionLease: lease, Duration: 12, Followups: followups}
	wait := 21
	wantResolve := contracts.ResolveRequest{ExecutionLease: lease, Outcome: "retry", RetryWait: &wait}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Service-Token") != "fixture-token" {
			http.Error(w, "missing service token", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/queue/meta":
			_, _ = w.Write([]byte(`{"data":{"executionVersion":1,"leaseOutcomes":true}}`))
		case "/api/queue/finalize":
			var request contracts.FinalizeRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !reflect.DeepEqual(request, wantFinalize) {
				t.Errorf("finalization request = %+v, %v", request, err)
			}
			_, _ = w.Write([]byte(`{"data":{}}`))
		case "/api/queue/resolve":
			var request contracts.ResolveRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !reflect.DeepEqual(request, wantResolve) {
				t.Errorf("resolution request = %+v, %v", request, err)
			}
			_, _ = w.Write([]byte(`{"data":{}}`))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL, "fixture-token")
	if err := client.RequireExecutionProtocol(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := client.Finalize(t.Context(), task, &Completion{Duration: 12, Followups: followups}); err != nil {
		t.Fatal(err)
	}
	if err := client.Resolve(t.Context(), task, "retry", &wait, 0); err != nil {
		t.Fatal(err)
	}
}

func TestExecutionClientRejectsInvalidMetadataAndQueueReceipts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/queue/meta":
			_, _ = w.Write([]byte(`{"data":{"executionVersion":1,"leaseOutcomes":false}}`))
		case "/api/queue/renew":
			_, _ = w.Write([]byte(`{"data":{"id":17,"leaseOwner":"other-owner","leaseExpires":1800000030}}`))
		case "/api/queue/enqueue-event":
			_, _ = w.Write([]byte(`{"data":{"id":0}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL, "fixture-token")
	if err := client.RequireExecutionProtocol(t.Context()); err == nil || !strings.Contains(err.Error(), "does not support execution protocol") {
		t.Fatalf("unsupported protocol returned %v", err)
	}
	expires := int64(1800000000)
	task := &contracts.Task{ID: 11, LeaseOwner: "worker-fixture", LeaseExpires: &expires}
	if err := client.Renew(t.Context(), task, 30); err == nil || !strings.Contains(err.Error(), "invalid renewed lease") || *task.LeaseExpires != expires {
		t.Fatalf("received invalid lease: %v, %+v", err, task)
	}
	if got, err := client.EnqueueEvent(t.Context(), &contracts.EnqueueEventRequest{EventID: "fixture-event"}); got != nil || err == nil || !strings.Contains(err.Error(), "omitted accepted event task") {
		t.Fatalf("invalid event receipt = %+v, %v", got, err)
	}
}
