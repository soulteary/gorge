package mailer

import (
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestDeliveryRequiresDurableAttemptBeforeCallingProvider(t *testing.T) {
	failure := errors.New("attempt journal unavailable")
	for _, test := range []struct {
		name  string
		saved bool
	}{
		{"attempt insert failed", false},
		{"commit failed", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, mock, adapter := mailDeliveryStore(t)
			req := newDeliveryRequest()
			expectPreparedDelivery(t, mock, req)
			attempt := mock.ExpectExec("INSERT INTO gorge_mail_attempt").WithArgs(req.DeliveryID, 1, sqlmock.AnyArg())
			if test.saved {
				attempt.WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit().WillReturnError(failure)
			} else {
				attempt.WillReturnError(failure)
				mock.ExpectRollback()
			}
			got, err := service.Deliver(t.Context(), req)
			if got != nil || !errors.Is(err, failure) || adapter.calls.Load() != 0 || len(service.Slots) != 0 {
				t.Fatalf("deliver = %+v, %v, provider calls=%d, slots=%d", got, err, adapter.calls.Load(), len(service.Slots))
			}
		})
	}
}

func expectPreparedDelivery(t *testing.T, mock sqlmock.Sqlmock, req contracts.MailDeliveryRequest) {
	t.Helper()
	expectDeliveryLock(t, mock, req, contracts.MailDeliveryResult{DeliveryID: req.DeliveryID, State: "prepared", Revision: 2}, 0, false)
	mock.ExpectExec("UPDATE gorge_mail_delivery SET state='submitting'").
		WithArgs(1, 3, sqlmock.AnyArg(), sqlmock.AnyArg(), req.DeliveryID).
		WillReturnResult(sqlmock.NewResult(0, 1))
}

func TestDeliveryRefusesUnavailableRequestedMailerBeforeClaim(t *testing.T) {
	service, mock, adapter := mailDeliveryStore(t)
	req := newDeliveryRequest()
	req.MailerKeys = []string{"unconfigured"}
	expectDeliveryLock(t, mock, req, contracts.MailDeliveryResult{DeliveryID: req.DeliveryID, State: "prepared"}, 0, false)
	mock.ExpectRollback()
	result, err := service.Deliver(t.Context(), req)
	if result != nil || err == nil || !strings.Contains(err.Error(), "unconfigured") || adapter.calls.Load() != 0 || len(service.Slots) != 0 {
		t.Fatalf("deliver = %+v, %v, provider calls=%d, slots=%d", result, err, adapter.calls.Load(), len(service.Slots))
	}
}
