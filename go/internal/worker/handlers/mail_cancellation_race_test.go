package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/soulteary/gorge/go/internal/contracts"
	"github.com/soulteary/gorge/go/internal/worker"
)

func TestChangedMailRecipientsNeverAuthorizeSendingDuringCancellationRace(t *testing.T) {
	for _, tc := range []struct {
		name, terminal string
		conflict       bool
	}{
		{"cancel prepared delivery", "cancelled", false},
		{"reconcile accepted delivery", "accepted", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var applied atomic.Int32
			conduit := startChangedRecipientsConduit(t, tc.terminal, &applied)
			var executes, cancels atomic.Int32
			mailer := startCancellationRaceMailer(t, tc.conflict, &executes, &cancels)
			policy := filepath.Join(t.TempDir(), "policy.json")
			if err := os.WriteFile(policy, []byte(`{"silent":false,"uris":[]}`), 0600); err != nil {
				t.Fatal(err)
			}
			submit := NewMailSubmitHandler(conduit, mailer.URL, "fixture-token", policy)
			err := submit(t.Context(), &contracts.Task{}, json.RawMessage(`{"mailID":7,"deliveryID":"mail/7","allowSend":true}`))
			if err != nil {
				t.Fatal(err)
			}
			wantExecutions := int32(1)
			if tc.conflict {
				wantExecutions++
			}
			if executes.Load() != wantExecutions || cancels.Load() != 1 || applied.Load() != 1 {
				t.Fatalf("execution=%d cancellation=%d projection=%d", executes.Load(), cancels.Load(), applied.Load())
			}
		})
	}
}

func startChangedRecipientsConduit(t *testing.T, terminal string, applied *atomic.Int32) *ConduitClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params struct {
			Phase  string `json:"phase"`
			MailID int    `json:"mailID"`
			Result string `json:"result"`
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			return
		}
		if err := json.Unmarshal([]byte(r.PostForm.Get("params")), &params); err != nil || params.MailID != 7 {
			t.Errorf("Conduit params = %+v, %v", params, err)
			return
		}
		switch params.Phase {
		case "authorize":
			_, _ = io.WriteString(w, `{"result":{"changed":true}}`)
		case "apply":
			applied.Add(1)
			var result contracts.MailDeliveryResult
			if err := json.Unmarshal([]byte(params.Result), &result); err != nil || result.State != terminal || result.DeliveryID != "mail/7" {
				t.Errorf("projected result = %+v, %v", result, err)
			}
			_, _ = io.WriteString(w, `{"result":{"applied":true}}`)
		default:
			t.Errorf("unexpected Conduit phase %s", params.Phase)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	return NewConduitClient(server.URL, "fixture-token")
}

func startCancellationRaceMailer(t *testing.T, conflict bool, executes, cancels *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ref mailRef
		if err := json.NewDecoder(r.Body).Decode(&ref); err != nil || ref.AllowSend || ref.MailID != 7 || ref.DeliveryID != "mail/7" {
			t.Errorf("native mail request = %+v, %v", ref, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/api/mailer/execute":
			if executes.Add(1) == 1 {
				_, _ = io.WriteString(w, `{"data":{"deliveryID":"mail/7","state":"prepared"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"data":{"deliveryID":"mail/7","state":"accepted"}}`)
		case "/api/mailer/cancel":
			cancels.Add(1)
			if conflict {
				w.WriteHeader(http.StatusConflict)
				return
			}
			_, _ = io.WriteString(w, `{"data":{"deliveryID":"mail/7","state":"cancelled"}}`)
		default:
			t.Errorf("unexpected native mail route %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestMailHandlersRejectInvalidIdentityWithoutDependencies(t *testing.T) {
	for _, h := range []worker.TaskHandler{NewMailPreparationHandler(nil, "", ""), NewMailSubmitHandler(nil, "", "", "")} {
		for _, input := range []json.RawMessage{json.RawMessage(`-1`), json.RawMessage(`{"mailID":0}`), json.RawMessage(`{"mailID":1}`)} {
			var permanent *worker.PermanentError
			if err := h(t.Context(), &contracts.Task{}, input); !errors.As(err, &permanent) {
				t.Fatalf("invalid identity %s returned %v", input, err)
			}
		}
	}
}
