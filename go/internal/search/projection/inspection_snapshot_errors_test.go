package projection

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestEventStatusReturnsNoPartialSnapshotOnDatabaseFailure(t *testing.T) {
	const id = "event-fixture"
	cause := errors.New("fixture storage unavailable")
	for _, tc := range []struct {
		failAt, message string
	}{
		{"clock", cause.Error()},
		{"head", "projection head unavailable"},
		{"delivery", "delivery state unavailable"},
		{"commit", cause.Error()},
	} {
		t.Run(tc.failAt, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			expectInspectionFailure(mock, id, tc.failAt, cause)
			result, err := store.EventStatus(t.Context(), rebuildNamespace, id)
			if result != nil || err == nil || err.Error() != tc.message {
				t.Fatalf("inspection = %+v, %v; want %q", result, err, tc.message)
			}
		})
	}
}

func expectInspectionFailure(mock sqlmock.Sqlmock, id, stop string, cause error) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT response FROM search_projection_inbox").WithArgs(rebuildNamespace, id).
		WillReturnRows(sqlmock.NewRows([]string{"response"}).AddRow(`{"eventID":"event-fixture","phid":"PHID-TASK-a","revision":"4","targets":[{"backendID":"es","generationID":"blue"}]}`))
	clock := mock.ExpectQuery("SELECT UNIX_TIMESTAMP")
	if stop == "clock" {
		clock.WillReturnError(cause)
		mock.ExpectRollback()
		return
	}
	clock.WillReturnRows(sqlmock.NewRows([]string{"observed"}).AddRow(100))
	head := mock.ExpectQuery("SELECT revision FROM search_projection_head").WithArgs(rebuildNamespace, "PHID-TASK-a")
	if stop == "head" {
		head.WillReturnError(cause)
		mock.ExpectRollback()
		return
	}
	head.WillReturnRows(sqlmock.NewRows([]string{"revision"}).AddRow("4"))
	delivery := mock.ExpectQuery("SELECT status,attempts,leaseExpires").WithArgs(rebuildNamespace, "es", "blue", "PHID-TASK-a", "4")
	if stop == "delivery" {
		delivery.WillReturnError(cause)
		mock.ExpectRollback()
		return
	}
	delivery.WillReturnRows(sqlmock.NewRows([]string{"status", "attempts", "leaseExpires", "nextAttempt", "createdEpoch", "appliedEpoch", "lastError"}).
		AddRow("pending", 0, 0, 0, 0, nil, ""))
	mock.ExpectCommit().WillReturnError(cause)
}
