package mailer

import (
	"context"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func mailDeliveryStore(t *testing.T) (*DeliveryService, sqlmock.Sqlmock, *countingAdapter) {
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
	adapter := &countingAdapter{}
	return &DeliveryService{DB: db, Slots: make(chan struct{}, 1), Dispatcher: &Dispatcher{
		adapters: []namedAdapter{{key: "primary", adapter: adapter}},
	}}, mock, adapter
}

func newDeliveryRequest() contracts.MailDeliveryRequest {
	return contracts.MailDeliveryRequest{
		SchemaVersion: 1, DeliveryID: "mail/unit-7", MailID: 7, Deadline: time.Now().Add(time.Hour).Unix(),
		Message: *testMessage(), MailerKeys: []string{"primary"},
	}
}

func expectDeliveryLock(t *testing.T, db sqlmock.Sqlmock, req contracts.MailDeliveryRequest, prior contracts.MailDeliveryResult, started int64, conflict bool) {
	t.Helper()
	req.AllowSend = nil
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	body, err := json.Marshal(prior)
	if err != nil {
		t.Fatal(err)
	}
	db.ExpectBegin()
	db.ExpectExec("INSERT INTO gorge_mail_delivery").WithArgs(req.DeliveryID, hash, raw, req.Deadline).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if conflict {
		hash = "different-message"
	}
	db.ExpectQuery("SELECT payloadHash,state,revision,attempt,nextAttempt,startedEpoch,result FROM gorge_mail_delivery WHERE deliveryID=.*FOR UPDATE").
		WithArgs(req.DeliveryID).
		WillReturnRows(sqlmock.NewRows([]string{"payloadHash", "state", "revision", "attempt", "nextAttempt", "startedEpoch", "result"}).
			AddRow(hash, prior.State, prior.Revision, prior.Attempt, prior.NextAttempt, started, string(body)))
}

func expectDeliveryUpdate(db sqlmock.Sqlmock, out contracts.MailDeliveryResult, previous string, next driver.Value, pending bool) *sqlmock.ExpectedExec {
	return db.ExpectExec("UPDATE gorge_mail_delivery SET state=.*,projectionPending=.*,projectionNextAttempt=0").
		WithArgs(out.State, out.Revision, next, sqlmock.AnyArg(), pending, out.DeliveryID, previous, out.Attempt)
}

func TestDeliveryStoreReplaysAndFencesNoSendStates(t *testing.T) {
	for _, tc := range []struct {
		name, prior, wanted string
		change              func(*contracts.MailDeliveryRequest, *contracts.MailDeliveryResult)
		startOffset         time.Duration
		wantOffset          time.Duration
		conflict            bool
	}{
		{"replay", "accepted", "accepted", nil, 0, 0, false},
		{"identity conflict", "prepared", "", nil, 0, 0, true},
		{"submission in progress", "submitting", "submitting", nil, 0, 5 * time.Second, false},
		{"stale submission is unknown", "submitting", "unknown", nil, -3 * time.Minute, 0, false},
		{"expired", "prepared", "expired", func(r *contracts.MailDeliveryRequest, _ *contracts.MailDeliveryResult) { r.Deadline = 1 }, 0, 0, false},
		{"retry later", "retry_wait", "retry_wait", func(_ *contracts.MailDeliveryRequest, p *contracts.MailDeliveryResult) {
			p.NextAttempt = time.Now().Add(time.Hour).Unix()
		}, 0, 0, false},
		{"prepare without sending", "prepared", "prepared", func(r *contracts.MailDeliveryRequest, _ *contracts.MailDeliveryResult) { r.AllowSend = new(bool) }, 0, time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, db, adapter := mailDeliveryStore(t)
			req := newDeliveryRequest()
			prior := contracts.MailDeliveryResult{DeliveryID: req.DeliveryID, State: tc.prior, Attempt: 3, Revision: 5}
			if tc.change != nil {
				tc.change(&req, &prior)
			}
			expectDeliveryLock(t, db, req, prior, time.Now().Add(tc.startOffset).Unix(), tc.conflict)
			if tc.conflict {
				db.ExpectRollback()
			} else {
				if tc.wanted != tc.prior {
					out := contracts.MailDeliveryResult{DeliveryID: req.DeliveryID, State: tc.wanted, Revision: 6, Attempt: 3}
					expectDeliveryUpdate(db, out, tc.prior, int64(0), true).WillReturnResult(sqlmock.NewResult(0, 1))
				}
				if tc.wanted == "unknown" {
					db.ExpectExec("UPDATE gorge_mail_attempt SET outcome='unknown'").
						WithArgs(sqlmock.AnyArg(), req.DeliveryID, 3).WillReturnResult(sqlmock.NewResult(0, 1))
				}
				db.ExpectCommit()
			}
			before := time.Now()
			got, err := service.Deliver(t.Context(), req)
			if calls := adapter.calls.Load(); calls != 0 || len(service.Slots) != 0 {
				t.Fatalf("provider called %d times; remaining slots in use: %d", calls, len(service.Slots))
			}
			if tc.conflict {
				if got != nil || !errors.Is(err, ErrDeliveryConflict) {
					t.Fatalf("conflicting delivery = %+v, %v", got, err)
				}
				return
			}
			checkNoSendDelivery(t, got, err, tc.wanted, prior.Attempt, before, tc.wantOffset)
		})
	}
}

func checkNoSendDelivery(t *testing.T, got *contracts.MailDeliveryResult, err error, state string, attempt int, before time.Time, delay time.Duration) {
	t.Helper()
	if err != nil || got.State != state || got.Attempt != attempt {
		t.Fatalf("deliver = %+v, %v; want %s", got, err, state)
	}
	if delay > 0 && (got.NextAttempt < before.Add(delay).Unix() || got.NextAttempt > time.Now().Add(delay).Unix()) {
		t.Fatalf("next attempt = %d, want a delay of %v", got.NextAttempt, delay)
	}
}

func TestDeliveryStorePersistsProviderOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		err         error
		attempt     int
		authorize   bool
	}{
		{"accepted", "accepted", nil, 1, false},
		{"authorized", "accepted", nil, 1, true},
		{"permanent", "failed", permanentf("invalid address"), 1, false},
		{"known retryable", "retry_wait", &SafeRetryError{Err: errors.New("provider explicitly refused")}, 1, false},
		{"exhausted retry", "failed", &SafeRetryError{Err: errors.New("provider explicitly refused")}, 12, false},
		{"uncertain", "unknown", errors.New("connection closed before receipt"), 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, db, adapter := mailDeliveryStore(t)
			adapter.err = tc.err
			req := newDeliveryRequest()
			authorizationCalls := 0
			if tc.authorize {
				req.Authorization = &contracts.MailAuthorization{}
				service.AuthorizeAttempt = func(_ context.Context, got contracts.MailDeliveryRequest) error {
					authorizationCalls++
					if got.DeliveryID != req.DeliveryID {
						t.Errorf("authorized identity = %s", got.DeliveryID)
					}
					return nil
				}
			}
			expectDeliveryLock(t, db, req, contracts.MailDeliveryResult{DeliveryID: req.DeliveryID, State: "prepared", Revision: 2, Attempt: tc.attempt - 1}, 0, false)
			db.ExpectExec("UPDATE gorge_mail_delivery SET state='submitting'").
				WithArgs(tc.attempt, 3, sqlmock.AnyArg(), sqlmock.AnyArg(), req.DeliveryID).WillReturnResult(sqlmock.NewResult(0, 1))
			db.ExpectExec("INSERT INTO gorge_mail_attempt").
				WithArgs(req.DeliveryID, tc.attempt, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
			db.ExpectCommit()
			db.ExpectBegin()
			out := contracts.MailDeliveryResult{DeliveryID: req.DeliveryID, State: tc.state, Revision: 4, Attempt: tc.attempt}
			next := driver.Value(int64(0))
			if tc.state == "retry_wait" {
				next = sqlmock.AnyArg()
			}
			expectDeliveryUpdate(db, out, "submitting", next, tc.state != "retry_wait").WillReturnResult(sqlmock.NewResult(0, 1))
			db.ExpectExec("UPDATE gorge_mail_attempt SET outcome=").
				WithArgs(tc.state, sqlmock.AnyArg(), req.DeliveryID, tc.attempt).WillReturnResult(sqlmock.NewResult(0, 1))
			db.ExpectCommit()

			before := time.Now()
			got, err := service.Deliver(t.Context(), req)
			checkProviderOutcome(t, got, err, tc.state, tc.attempt, before)
			if adapter.calls.Load() != 1 || (tc.authorize && authorizationCalls != 1) {
				t.Fatalf("provider calls = %d, authorization calls = %d", adapter.calls.Load(), authorizationCalls)
			}
		})
	}
}

func checkProviderOutcome(t *testing.T, got *contracts.MailDeliveryResult, err error, state string, attempt int, before time.Time) {
	t.Helper()
	if err != nil || got.State != state || got.Attempt != attempt || got.Revision != 4 {
		t.Fatalf("deliver = %+v, %v; want %s at attempt %d", got, err, state, attempt)
	}
	if state == "accepted" && (got.MessageID != "receipt" || got.MailerKey != "primary") {
		t.Fatalf("missing acceptance receipt: %+v", got)
	}
	if state == "retry_wait" && (got.NextAttempt < before.Add(30*time.Second).Unix() || got.NextAttempt > time.Now().Add(45*time.Second).Unix()) {
		t.Fatalf("retry time = %d", got.NextAttempt)
	}
}

func TestDeliveryStoreCancelAndRecoveryNeverSubmit(t *testing.T) {
	t.Run("cancellation before claim", func(t *testing.T) {
		service, db, adapter := mailDeliveryStore(t)
		out := contracts.MailDeliveryResult{DeliveryID: "mail/one", State: "cancelled", Revision: 5, Attempt: 1}
		db.ExpectBegin()
		db.ExpectQuery("SELECT state,revision,attempt,result FROM gorge_mail_delivery.*FOR UPDATE").WithArgs(out.DeliveryID).
			WillReturnRows(sqlmock.NewRows([]string{"state", "revision", "attempt", "result"}).AddRow("retry_wait", 4, 1, "{}"))
		expectDeliveryUpdate(db, out, "retry_wait", int64(0), true).WillReturnResult(sqlmock.NewResult(0, 1))
		db.ExpectCommit()
		got, err := service.Cancel(t.Context(), out.DeliveryID)
		if err != nil || *got != out || adapter.calls.Load() != 0 {
			t.Fatalf("cancel = %+v, %v", got, err)
		}
	})
	t.Run("cancellation after claim", func(t *testing.T) {
		service, db, _ := mailDeliveryStore(t)
		db.ExpectBegin()
		db.ExpectQuery("SELECT state,revision,attempt,result FROM gorge_mail_delivery.*FOR UPDATE").WithArgs("mail/one").
			WillReturnRows(sqlmock.NewRows([]string{"state", "revision", "attempt", "result"}).AddRow("submitting", 4, 1, "{}"))
		db.ExpectRollback()
		if _, err := service.Cancel(t.Context(), "mail/one"); !errors.Is(err, ErrDeliveryCancelConflict) {
			t.Fatalf("cancel after claim = %v", err)
		}
	})
	t.Run("recovery", func(t *testing.T) {
		service, db, adapter := mailDeliveryStore(t)
		for _, state := range []string{"submitting", "prepared", "retry_wait"} {
			out := contracts.MailDeliveryResult{DeliveryID: "mail/" + state, State: "expired", Revision: 7, Attempt: 3}
			field := "deadline"
			if state == "submitting" {
				out.State = "unknown"
				field = "startedEpoch"
			}
			db.ExpectBegin()
			db.ExpectQuery("SELECT deliveryID,revision,attempt FROM gorge_mail_delivery.*"+field+"<=.*LIMIT 32 FOR UPDATE SKIP LOCKED").
				WithArgs(state, sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"deliveryID", "revision", "attempt"}).
				AddRow(out.DeliveryID, 6, 3)).RowsWillBeClosed()
			expectDeliveryUpdate(db, out, state, int64(0), true).WillReturnResult(sqlmock.NewResult(0, 1))
			if state == "submitting" {
				db.ExpectExec("UPDATE gorge_mail_attempt SET outcome='unknown'").
					WithArgs(sqlmock.AnyArg(), out.DeliveryID, out.Attempt).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			db.ExpectCommit()
		}
		if err := service.Recover(t.Context()); err != nil || adapter.calls.Load() != 0 {
			t.Fatalf("recover = %v; submission calls = %d", err, adapter.calls.Load())
		}
	})
}
