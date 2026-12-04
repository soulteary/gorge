package mailer

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestDeliveryReadinessChecksBothRequiredTables(t *testing.T) {
	unavailable := errors.New("fixture delivery schema unavailable")
	for _, stage := range []string{"ready", "delivery query", "result close", "attempt query"} {
		t.Run(stage, func(t *testing.T) {
			service, mock, _ := mailDeliveryStore(t)
			delivery := mock.ExpectQuery("SELECT deliveryID,projectionPending,deadline,projectionNextAttempt FROM gorge_mail_delivery")
			switch stage {
			case "delivery query":
				delivery.WillReturnError(unavailable)
			case "result close":
				delivery.WillReturnRows(sqlmock.NewRows([]string{"deliveryID"}).CloseError(unavailable))
			default:
				delivery.WillReturnRows(sqlmock.NewRows([]string{"deliveryID"})).RowsWillBeClosed()
				attempts := mock.ExpectQuery("SELECT deliveryID FROM gorge_mail_attempt")
				if stage == "attempt query" {
					attempts.WillReturnError(unavailable)
				} else {
					attempts.WillReturnRows(sqlmock.NewRows([]string{"deliveryID"})).RowsWillBeClosed()
				}
			}
			var want error
			if stage != "ready" {
				want = unavailable
			}
			if err := service.Ready(t.Context()); !errors.Is(err, want) {
				t.Fatalf("readiness error = %v, want %v", err, want)
			}
		})
	}
}

func TestDeliveryRecoveryRollsBackIfAttemptsCannotBeSettled(t *testing.T) {
	service, mock, adapter := mailDeliveryStore(t)
	unavailable := errors.New("recovering attempt update failed")
	const id = "mail/fixture"
	out := contracts.MailDeliveryResult{DeliveryID: id, State: "unknown", Revision: 3, Attempt: 1}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT deliveryID,revision,attempt FROM gorge_mail_delivery.*startedEpoch<=").
		WithArgs("submitting", sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"deliveryID", "revision", "attempt"}).AddRow(id, 2, 1)).RowsWillBeClosed()
	expectDeliveryUpdate(mock, out, "submitting", int64(0), true).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE gorge_mail_attempt SET outcome='unknown'").
		WithArgs(sqlmock.AnyArg(), id, 1).WillReturnError(unavailable)
	mock.ExpectRollback()
	if err := service.Recover(t.Context()); !errors.Is(err, unavailable) || adapter.calls.Load() != 0 {
		t.Fatalf("recovery error = %v, submission calls = %d", err, adapter.calls.Load())
	}
}

func TestDeliveryRecoveryPreservesDatabaseReadErrors(t *testing.T) {
	unavailable := errors.New("delivery records unavailable")
	for _, stage := range []string{"begin", "query", "row iteration"} {
		t.Run(stage, func(t *testing.T) {
			service, mock, adapter := mailDeliveryStore(t)
			if stage == "begin" {
				mock.ExpectBegin().WillReturnError(unavailable)
			} else {
				mock.ExpectBegin()
				results := mock.ExpectQuery("SELECT deliveryID,revision,attempt FROM gorge_mail_delivery")
				if stage == "query" {
					results.WillReturnError(unavailable)
				} else {
					results.WillReturnRows(sqlmock.NewRows([]string{"deliveryID", "revision", "attempt"}).
						AddRow("mail/fixture", 3, 1).RowError(0, unavailable))
				}
				mock.ExpectRollback()
			}
			if err := service.Recover(t.Context()); !errors.Is(err, unavailable) || adapter.calls.Load() != 0 {
				t.Fatalf("recovery error = %v, submission calls = %d", err, adapter.calls.Load())
			}
		})
	}
}
