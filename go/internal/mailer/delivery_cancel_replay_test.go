package mailer

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCancelReplaysStoredResultWithoutChangingRevision(t *testing.T) {
	service, db, adapter := mailDeliveryStore(t)
	const id = "mail/one"
	const body = `{"deliveryID":"mail/one","state":"cancelled","revision":7,"attempt":2}`
	expectCanceledDeliveryRead(db, id, body)
	db.ExpectCommit()
	result, err := service.Cancel(t.Context(), id)
	if err != nil || result == nil || result.DeliveryID != id || result.Revision != 7 || result.Attempt != 2 || result.State != "cancelled" || adapter.calls.Load() != 0 {
		t.Fatalf("repeated cancellation returned %+v, %v", result, err)
	}
}

func TestCancelRejectsMissingAndCorruptStoredState(t *testing.T) {
	service, db, adapter := mailDeliveryStore(t)
	const id = "mail/one"
	db.ExpectBegin()
	db.ExpectQuery("SELECT state,revision,attempt,result FROM gorge_mail_delivery.*FOR UPDATE").WithArgs(id).WillReturnError(sql.ErrNoRows)
	db.ExpectRollback()
	if result, err := service.Cancel(t.Context(), id); result != nil || !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing delivery returned %+v, %v", result, err)
	}
	expectCanceledDeliveryRead(db, id, "{")
	db.ExpectRollback()
	if result, err := service.Cancel(t.Context(), id); result != nil || err == nil || adapter.calls.Load() != 0 {
		t.Fatalf("malformed delivery returned %+v, %v", result, err)
	}
}

func expectCanceledDeliveryRead(db sqlmock.Sqlmock, id, body string) {
	db.ExpectBegin()
	db.ExpectQuery("SELECT state,revision,attempt,result FROM gorge_mail_delivery.*FOR UPDATE").WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"state", "revision", "attempt", "result"}).AddRow("cancelled", 7, 2, body))
}
