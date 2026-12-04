package integrations

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/platform/conduitclient"
)

type relayProcessingEpoch struct{ due int64 }

func (e *relayProcessingEpoch) Match(value driver.Value) bool {
	n, ok := value.(int64)
	if !ok || n <= 0 {
		return false
	}
	e.due = n
	return true
}

type relayDueAfterClaim struct {
	claimed *relayProcessingEpoch
	delta   int64
}

func (e relayDueAfterClaim) Match(value driver.Value) bool {
	n, ok := value.(int64)
	return ok && e.claimed.due > 0 && n == e.claimed.due-120+e.delta
}

func fixtureInboundRelay(t *testing.T, event string, status int, body string) *conduitclient.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var params struct {
			EventID string  `json:"eventID"`
			Message Inbound `json:"message"`
		}
		if r.URL.Path != "/api/integration.inbound" || r.Method != http.MethodPost || json.Unmarshal([]byte(r.FormValue("params")), &params) != nil || params.EventID != event || params.Message.Text != "relay fixture" {
			t.Error("incorrect relay request")
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	return conduitclient.NewBounded(server.URL, "fixture-token", 1024*1024)
}

func TestInboundRelayPersistsOnlyTheCurrentAttemptOutcome(t *testing.T) {
	for _, tc := range []struct {
		name, body, state, problem string
		status, attempts           int
		retryIn                    int64
	}{
		{name: "accepted", body: `{"result":{"state":"done"}}`, state: "done", status: 200, attempts: 2},
		{name: "uncertain", body: `{"result":{"state":"unknown"}}`, state: "unknown", status: 200, attempts: 2},
		{name: "transport failed", body: `{}`, state: "retry", status: 503, attempts: 2, retryIn: 120},
		{name: "retry backoff capped", body: `{}`, state: "retry", status: 503, attempts: 20, retryIn: 1920},
		{name: "invalid reply", body: `{"result":"accepted"}`, problem: "invalid inbound result", status: 200},
		{name: "unrecognized state", body: `{"result":{"state":"other"}}`, problem: "unexpected inbound state", status: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := mockIntegrationStore(t)
			const event = "incoming-fixture"
			client := fixtureInboundRelay(t, event, tc.status, tc.body)
			stamp := &relayProcessingEpoch{}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT id,payload,attempts FROM gorge_integration_inbox.*FOR UPDATE SKIP LOCKED").WithArgs(sqlmock.AnyArg()).
				WillReturnRows(sqlmock.NewRows([]string{"id", "payload", "attempts"}).AddRow(event, []byte(`{"provider":"postmark","text":"relay fixture"}`), tc.attempts))
			mock.ExpectExec("UPDATE gorge_integration_inbox SET state='processing'").WithArgs(stamp, event).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			if tc.problem == "" {
				mock.ExpectExec("UPDATE gorge_integration_inbox SET state=.*state='processing' AND attempts=").
					WithArgs(tc.state, relayDueAfterClaim{claimed: stamp, delta: tc.retryIn}, event, tc.attempts+1).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			err := store.Relay(t.Context(), client)
			if tc.problem == "" && err != nil || tc.problem != "" && (err == nil || !strings.Contains(err.Error(), tc.problem)) {
				t.Fatalf("delivery returned %v, want %q", err, tc.problem)
			}
		})
	}
}
