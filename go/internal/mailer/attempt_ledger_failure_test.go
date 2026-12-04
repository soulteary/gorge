package mailer

import (
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestDeliveryDoesNotSubmitWithoutDurableAttempt(t *testing.T) {
	for _, boundary := range []string{"claim write", "attempt write", "commit"} {
		t.Run(boundary, func(t *testing.T) {
			svc, db, adapter := mailDeliveryStore(t)
			req := newDeliveryRequest()
			expectDeliveryLock(t, db, req, contracts.MailDeliveryResult{DeliveryID: req.DeliveryID, State: "prepared"}, 0, false)
			rejected := errors.New("attempt is not durable")
			expectClaimedDeliveryAttempt(db, req, boundary, rejected)
			result, err := svc.Deliver(t.Context(), req)
			if result != nil || !errors.Is(err, rejected) || adapter.calls.Load() != 0 {
				t.Fatalf("uncommitted claim returned %+v, %v, provider calls=%d", result, err, adapter.calls.Load())
			}
		})
	}
}

func expectClaimedDeliveryAttempt(db sqlmock.Sqlmock, req contracts.MailDeliveryRequest, boundary string, failure error) {
	claim := db.ExpectExec("UPDATE gorge_mail_delivery SET state='submitting'").
		WithArgs(1, 1, sqlmock.AnyArg(), sqlmock.AnyArg(), req.DeliveryID)
	if boundary == "claim write" {
		claim.WillReturnError(failure)
		db.ExpectRollback()
		return
	}
	claim.WillReturnResult(sqlmock.NewResult(0, 1))
	attempt := db.ExpectExec("INSERT INTO gorge_mail_attempt").
		WithArgs(req.DeliveryID, 1, sqlmock.AnyArg())
	if boundary == "attempt write" {
		attempt.WillReturnError(failure)
		db.ExpectRollback()
		return
	}
	attempt.WillReturnResult(sqlmock.NewResult(0, 1))
	db.ExpectCommit().WillReturnError(failure)
}

func TestDeliveryDoesNotResubmitWhenAttemptOutcomeWriteFails(t *testing.T) {
	svc, db, adapter := mailDeliveryStore(t)
	req := newDeliveryRequest()
	expectDeliveryLock(t, db, req, contracts.MailDeliveryResult{DeliveryID: req.DeliveryID, State: "prepared"}, 0, false)
	expectClaimedDeliveryAttempt(db, req, "", nil)
	unavailable := errors.New("attempt outcome unavailable")
	db.ExpectBegin()
	accepted := contracts.MailDeliveryResult{DeliveryID: req.DeliveryID, State: "accepted", Attempt: 1, Revision: 2}
	expectDeliveryUpdate(db, accepted, "submitting", int64(0), true).WillReturnResult(sqlmock.NewResult(0, 1))
	db.ExpectExec("UPDATE gorge_mail_attempt SET outcome=").
		WithArgs("accepted", sqlmock.AnyArg(), req.DeliveryID, 1).WillReturnError(unavailable)
	db.ExpectRollback()
	if outcome, err := svc.Deliver(t.Context(), req); outcome != nil || !errors.Is(err, unavailable) {
		t.Fatalf("failed persistence reported delivery %+v, %v", outcome, err)
	}
	inFlight := contracts.MailDeliveryResult{DeliveryID: req.DeliveryID, State: "submitting", Attempt: 1, Revision: 1}
	expectDeliveryLock(t, db, req, inFlight, time.Now().Unix(), false)
	db.ExpectCommit()
	got, err := svc.Deliver(t.Context(), req)
	if err != nil || got.State != "submitting" || got.Attempt != 1 || adapter.calls.Load() != 1 {
		t.Fatalf("retry result %+v, %v, provider calls=%d", got, err, adapter.calls.Load())
	}
}
