package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func mockIntegrationStore(t *testing.T) (Store, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return Store{DB: db}, mock
}

func TestEffectPersistsDecisiveAndUncertainProviderOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, state                 string
		status                      int
		providerErr, persistenceErr error
	}{
		{name: "accepted", state: "accepted", status: http.StatusCreated},
		{name: "rate limited", state: "retry", status: http.StatusTooManyRequests},
		{name: "rejected", state: "rejected", status: http.StatusUnprocessableEntity},
		{name: "server error", state: "unknown", status: http.StatusBadGateway},
		{name: "connection interrupted", state: "unknown", providerErr: errors.New("connection interrupted")},
		{name: "commit outcome failed", state: "accepted", status: http.StatusCreated, persistenceErr: errors.New("write failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := mockIntegrationStore(t)
			const id, hash, kind = "message-1", "stable-hash", "twilio"
			const retained = `{"sid":"provider-id"}`
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO gorge_integration_effect").WithArgs(id, hash, kind, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("SELECT digest,state,result,httpStatus").WithArgs(id).WillReturnRows(
				sqlmock.NewRows([]string{"digest", "state", "result", "httpStatus"}).AddRow(hash, "prepared", nil, 0))
			mock.ExpectExec("UPDATE gorge_integration_effect SET state='submitting'").WithArgs(sqlmock.AnyArg(), id).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			record := mock.ExpectExec("UPDATE gorge_integration_effect SET state=.*state='submitting'").
				WithArgs(tc.state, []byte(retained), tc.status, sqlmock.AnyArg(), id)
			if tc.persistenceErr == nil {
				record.WillReturnResult(sqlmock.NewResult(0, 1))
			} else {
				record.WillReturnError(tc.persistenceErr)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			got, err := store.Effect(ctx, id, hash, kind, func() (json.RawMessage, int, error) {
				calls++
				cancel()
				return json.RawMessage(`{"sid":"provider-id","content":"sample message"}`), tc.status, tc.providerErr
			})
			if calls != 1 {
				t.Fatalf("provider calls = %d", calls)
			}
			if tc.state == "unknown" || tc.persistenceErr != nil {
				if !errors.Is(err, ErrUnknown) || got.State != "" {
					t.Fatalf("uncertain outcome = %+v, %v", got, err)
				}
				return
			}
			if err != nil || got.Status != tc.status || got.State != tc.state || string(got.Result) != retained {
				t.Fatalf("effect = %+v, %v, want %s/%d with %s", got, err, tc.state, tc.status, retained)
			}
		})
	}
}

func TestInboundAcceptanceDeduplicatesMatchingMessageIdentity(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		name := "identical replay"
		if conflict {
			name = "changed payload"
		}
		t.Run(name, func(t *testing.T) {
			store, mock := mockIntegrationStore(t)
			mail := Inbound{Provider: "postmark", Headers: map[string]string{"message-id": "<only@example.test>", "to": "inbox@example.test"}}
			hash, data, err := digest(mail)
			if err != nil {
				t.Fatal(err)
			}
			key, _, err := digest([]string{mail.Provider, mail.Headers["message-id"], mail.Headers["to"]})
			if err != nil {
				t.Fatal(err)
			}
			stored := hash
			if conflict {
				stored = strings.Repeat("0", 64)
			}
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO gorge_integration_inbox").WithArgs(key, hash, mail.Provider, data, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("SELECT digest FROM gorge_integration_inbox.*FOR UPDATE").WithArgs(key).
				WillReturnRows(sqlmock.NewRows([]string{"digest"}).AddRow(stored))
			if conflict {
				mock.ExpectRollback()
			} else {
				mock.ExpectCommit()
			}
			got, err := store.Accept(t.Context(), mail)
			if conflict && (!errors.Is(err, ErrConflict) || got != "") || !conflict && (err != nil || got != key) {
				t.Fatalf("acceptance = %q, %v, digest key = %q", got, err, key)
			}
		})
	}
}

func TestResolutionCommitsEvidenceOnlyForVerifiedOutcome(t *testing.T) {
	for _, tc := range []struct {
		name, domain, state string
		fresh, reconciles   bool
		want                error
	}{
		{name: "effect accepted", domain: "effect", state: "submitting"},
		{name: "active effect", domain: "effect", state: "submitting", fresh: true, want: ErrConflict},
		{name: "verified inbound", domain: "inbound", state: "unknown", reconciles: true},
		{name: "inbound missing verification", domain: "inbound", state: "unknown", want: errors.New("source receipt verification required")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := mockIntegrationStore(t)
			r := Resolution{Domain: tc.domain, ID: strings.Repeat("a", 64), Digest: strings.Repeat("b", 64), Operator: "operator", Evidence: "receipt verified in control plane"}
			mock.ExpectBegin()
			const payload = `{"inbox":"original payload"}`
			if tc.domain == "effect" {
				r.State, r.Status, r.Result = "accepted", http.StatusCreated, json.RawMessage(`{"gid":"provider-id","message":"sample"}`)
				updated := time.Now().Add(-10 * time.Minute).Unix()
				if tc.fresh {
					updated = time.Now().Add(time.Hour).Unix()
				}
				mock.ExpectQuery("SELECT digest,state,updated,kind FROM gorge_integration_effect.*FOR UPDATE").WithArgs(r.ID).
					WillReturnRows(sqlmock.NewRows([]string{"digest", "state", "updated", "kind"}).AddRow(r.Digest, tc.state, updated, "asana"))
			} else {
				r.State = "done"
				mock.ExpectQuery("SELECT digest,state,payload FROM gorge_integration_inbox.*FOR UPDATE").WithArgs(r.ID).
					WillReturnRows(sqlmock.NewRows([]string{"digest", "state", "payload"}).AddRow(r.Digest, tc.state, []byte(payload)))
			}
			if !tc.fresh {
				mock.ExpectExec("INSERT INTO gorge_integration_resolution").
					WithArgs(r.Domain, r.ID, r.Digest, r.State, r.Operator, r.Evidence, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			var verify func(json.RawMessage) error
			switch {
			case tc.reconciles:
				verify = func(raw json.RawMessage) error {
					if string(raw) != payload {
						t.Fatalf("verified payload = %s", raw)
					}
					return nil
				}
				mock.ExpectExec("UPDATE gorge_integration_inbox SET state='done'").WithArgs(sqlmock.AnyArg(), r.ID).WillReturnResult(sqlmock.NewResult(0, 1))
			case tc.want == nil:
				mock.ExpectExec("UPDATE gorge_integration_effect SET state=").
					WithArgs(r.State, []byte(`{"gid":"provider-id"}`), r.Status, sqlmock.AnyArg(), r.ID).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			if tc.want == nil {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			err := store.Resolve(t.Context(), r, verify)
			if tc.want == nil && err != nil || tc.want != nil && (err == nil || err.Error() != tc.want.Error()) {
				t.Fatalf("Resolve returned %v, want %v", err, tc.want)
			}
		})
	}
}
