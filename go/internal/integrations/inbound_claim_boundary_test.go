package integrations

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestInboundRelayRequiresDurableClaimBeforeCallingConduit(t *testing.T) {
	storageFailure := errors.New("inbox storage unavailable")
	for _, tc := range []struct {
		stage string
		want  error
	}{
		{"no work", sql.ErrNoRows},
		{"update", storageFailure},
		{"commit", storageFailure},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			store, mock := mockIntegrationStore(t)
			expectInboundClaimBoundary(mock, tc.stage, storageFailure)
			// No transport is installed: a call before the durable claim would panic.
			if err := store.Relay(t.Context(), nil); !errors.Is(err, tc.want) {
				t.Fatalf("inbound relay returned %v; want %v", err, tc.want)
			}
		})
	}
}

func expectInboundClaimBoundary(mock sqlmock.Sqlmock, stage string, failure error) {
	mock.ExpectBegin()
	check := mock.ExpectQuery("SELECT id,payload,attempts FROM gorge_integration_inbox").WithArgs(sqlmock.AnyArg())
	if stage == "no work" {
		check.WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()
		return
	}
	check.WillReturnRows(sqlmock.NewRows([]string{"id", "payload", "attempts"}).AddRow("inbound-fixture", []byte("{}"), 0))
	update := mock.ExpectExec("UPDATE gorge_integration_inbox SET state='processing'").WithArgs(sqlmock.AnyArg(), "inbound-fixture")
	if stage == "update" {
		update.WillReturnError(failure)
		mock.ExpectRollback()
		return
	}
	update.WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit().WillReturnError(failure)
}
