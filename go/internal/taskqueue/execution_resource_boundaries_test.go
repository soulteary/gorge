package taskqueue

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/soulteary/gorge/go/internal/contracts"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestLegacyQueueRejectsVersionedExecutionWithoutStoreSupport(t *testing.T) {
	app := newTestServer(t, newMemStore(100))
	for _, tc := range []struct{ route, body string }{
		{"finalize", `{"taskID":1,"leaseOwner":"owner","leaseExpires":200,"duration":1}`},
		{"resolve", `{"taskID":1,"leaseOwner":"owner","leaseExpires":200,"outcome":"failure","duration":1}`},
		{"renew", `{"taskID":1,"leaseOwner":"owner","leaseExpires":200,"duration":10}`},
	} {
		resp, body := post(t, app, "/api/queue/"+tc.route, tc.body)
		assertErrorCode(t, resp, body, http.StatusServiceUnavailable, httpx.CodeInternal)
	}
}

func TestExecutionRoutesRejectMalformedOrIncompletePayloads(t *testing.T) {
	store := &executionHTTPStore{}
	app := newTestServer(t, store)
	for _, tc := range []struct{ name, route, body string }{
		{"malformed finalize", "finalize", "{"},
		{"missing finalize owner", "finalize", `{"taskID":1,"leaseExpires":200,"duration":1}`},
		{"empty followup class", "finalize", `{"taskID":1,"leaseOwner":"owner","leaseExpires":200,"duration":1,"followups":[{"data":"{}"}]}`},
		{"malformed resolution", "resolve", "{"},
		{"malformed renewal", "renew", "{"},
		{"negative renewal duration", "renew", `{"taskID":1,"leaseOwner":"owner","leaseExpires":200,"duration":-1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := post(t, app, "/api/queue/"+tc.route, tc.body)
			assertErrorCode(t, resp, body, http.StatusBadRequest, httpx.CodeBadRequest)
		})
	}
	if store.finalized != nil {
		t.Fatalf("rejected request reached finalization: %#v", store.finalized)
	}
}

func TestVersionedRenewalReturnsCurrentTaskLease(t *testing.T) {
	app := newTestServer(t, &executionHTTPStore{})
	resp, body := post(t, app, "/api/queue/renew", `{"taskID":47,"leaseOwner":"fixture","leaseExpires":200,"duration":20}`)
	var task contracts.Task
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("renew status = %d: %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(envelope(t, body).Data, &task); err != nil {
		t.Fatal(err)
	}
	if task.ID != 47 || task.LeaseOwner != "fixture" || task.LeaseExpires == nil || *task.LeaseExpires != 200 {
		t.Fatalf("renewed lease = %+v", task)
	}
}

func TestQueueCancelArchivesTaskAndRetainsCancellationOutcome(t *testing.T) {
	store := newMemStore(100)
	app := newTestServer(t, store)
	task, err := store.Enqueue(t.Context(), &contracts.EnqueueRequest{TaskClass: "test-worker", Data: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"{", `{"taskID":0}`} {
		resp, body := post(t, app, "/api/queue/cancel", invalid)
		assertErrorCode(t, resp, body, http.StatusBadRequest, httpx.CodeBadRequest)
	}
	req := fmt.Sprintf(`{"taskID":%d}`, task.ID)
	resp, body := post(t, app, "/api/queue/cancel", req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cancel response = %d: %s", resp.StatusCode, body)
	}
	var archived contracts.ArchivedTask
	if err := json.Unmarshal(envelope(t, body).Data, &archived); err != nil {
		t.Fatal(err)
	}
	if archived.ID != task.ID || archived.Result != contracts.ResultCancelled || store.activeTask(task.ID) != nil || store.archivedCount() != 1 {
		t.Fatalf("archive after cancellation = %+v", archived)
	}
}
