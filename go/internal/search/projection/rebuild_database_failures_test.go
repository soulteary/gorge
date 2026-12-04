package projection

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRebuildPageReleasesLeaseOnDatabaseFailure(t *testing.T) {
	failed := errors.New("rebuild database unavailable")
	for _, test := range []struct {
		name   string
		expect func(sqlmock.Sqlmock)
	}{
		{"read page", func(mock sqlmock.Sqlmock) {
			mock.ExpectQuery("SELECT phid,envelope FROM search_projection_head").WillReturnError(failed)
		}},
		{"read row", func(mock sqlmock.Sqlmock) {
			expectRebuildPage(mock, "scanning", sqlmock.NewRows([]string{"phid", "envelope"}).
				AddRow("PHID-TASK-first", "{}").AddRow("PHID-TASK-second", "{}").RowError(1, failed))
		}},
		{"save cursor", func(mock sqlmock.Sqlmock) {
			expectRebuildPage(mock, "scanning", sqlmock.NewRows([]string{"phid", "envelope"}))
			mock.ExpectExec("UPDATE search_projection_rebuild SET cursorPHID=").WillReturnError(failed)
		}},
		{"read cursor update result", func(mock sqlmock.Sqlmock) {
			expectRebuildPage(mock, "scanning", sqlmock.NewRows([]string{"phid", "envelope"}))
			mock.ExpectExec("UPDATE search_projection_rebuild SET cursorPHID=").WillReturnResult(sqlmock.NewErrorResult(failed))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			expectRebuildLease(mock, 1, "scanning")
			test.expect(mock)
			expectRebuildRelease(mock)
			if err := store.StepRebuild(t.Context(), rebuildNamespace, rebuildJobID, rebuildOwner); !errors.Is(err, failed) {
				t.Fatalf("rebuild = %v, want original database failure", err)
			}
		})
	}
}

func TestRebuildCheckReturnsNoSnapshotWhenReceiptFails(t *testing.T) {
	failed := errors.New("check failed")
	for _, test := range []struct {
		name   string
		expect func(sqlmock.Sqlmock)
	}{
		{"receipt count", func(mock sqlmock.Sqlmock) {
			mock.ExpectQuery("SELECT COUNT.*FROM search_projection_head").WillReturnError(failed)
		}},
		{"server clock", func(mock sqlmock.Sqlmock) {
			expectCheckReceiptCount(mock)
			mock.ExpectQuery("SELECT UNIX_TIMESTAMP").WillReturnError(failed)
		}},
		{"record receipt", func(mock sqlmock.Sqlmock) {
			expectCheckClock(mock)
			mock.ExpectExec("INSERT INTO search_projection_rebuild_check").WillReturnError(failed)
		}},
		{"commit receipt", func(mock sqlmock.Sqlmock) {
			expectCheckClock(mock)
			mock.ExpectExec("INSERT INTO search_projection_rebuild_check").
				WithArgs(rebuildNamespace, rebuildJobID, 6, 0, true, 1234).
				WillReturnResult(sqlmock.NewResult(9, 1))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			mock.ExpectBegin()
			expectRebuildRow(mock, Target{BackendID: "es", GenerationID: "blue"}, "awaiting-delivery")
			test.expect(mock)
			if test.name == "commit receipt" {
				mock.ExpectCommit().WillReturnError(failed)
			} else {
				mock.ExpectRollback()
			}
			check, err := store.CheckRebuild(t.Context(), rebuildNamespace, rebuildJobID)
			if check != nil || !errors.Is(err, failed) {
				t.Fatalf("check = %+v, %v; want no snapshot and database failure", check, err)
			}
		})
	}
}

func expectCheckReceiptCount(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("SELECT COUNT.*FROM search_projection_head").WithArgs("es", "blue", rebuildNamespace).
		WillReturnRows(sqlmock.NewRows([]string{"known", "unapplied"}).AddRow(6, 0))
}

func expectCheckClock(mock sqlmock.Sqlmock) {
	expectCheckReceiptCount(mock)
	mock.ExpectQuery("SELECT UNIX_TIMESTAMP").WillReturnRows(sqlmock.NewRows([]string{"epoch"}).AddRow(1234))
}
