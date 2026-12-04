package taskqueue

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestMySQLSchedulerRejectsStaleEventAndVersion(t *testing.T) {
	want := ScheduleSnapshot{ID: 3, Version: 2, OwnerEpoch: 4, DatabaseID: schedulerTestDatabase}
	for _, test := range []struct {
		name   string
		expect func(sqlmock.Sqlmock)
	}{
		{"removed trigger", func(mock sqlmock.Sqlmock) {
			mock.ExpectQuery("SELECT triggerVersion.*FOR UPDATE").WithArgs(want.ID).WillReturnError(sql.ErrNoRows)
		}},
		{"updated trigger", func(mock sqlmock.Sqlmock) {
			expectSchedulerVersion(mock, 3)
		}},
		{"event added", func(mock sqlmock.Sqlmock) {
			expectSchedulerVersion(mock, want.Version)
			mock.ExpectQuery("SELECT id, lastEventEpoch, nextEventEpoch.*FOR UPDATE").WithArgs(want.ID).
				WillReturnRows(sqlmock.NewRows([]string{"id", "lastEventEpoch", "nextEventEpoch"}).AddRow(7, 500, 900))
		}},
		{"schedule updated", func(mock sqlmock.Sqlmock) {
			expectSchedulerVersion(mock, want.Version)
			mock.ExpectQuery("SELECT id, lastEventEpoch, nextEventEpoch.*FOR UPDATE").WithArgs(want.ID).WillReturnError(sql.ErrNoRows)
			mock.ExpectQuery("SELECT scheduledVersion.*FOR UPDATE").WithArgs(want.ID).
				WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(2))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, mock := queueSQLFixture(t)
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT owner, epoch, databaseID.*FOR UPDATE").
				WillReturnRows(sqlmock.NewRows([]string{"owner", "epoch", "databaseID"}).AddRow("gorge", want.OwnerEpoch, want.DatabaseID))
			test.expect(mock)
			mock.ExpectRollback()
			plan := SchedulePlan{Protocol: 1, ID: want.ID, Version: want.Version}
			if err := store.ApplySchedule(t.Context(), want, plan); !errors.Is(err, ErrScheduleConflict) {
				t.Fatalf("apply schedule = %v, want a stale-snapshot conflict", err)
			}
		})
	}
}

func expectSchedulerVersion(mock sqlmock.Sqlmock, version int64) {
	mock.ExpectQuery("SELECT triggerVersion.*FOR UPDATE").WithArgs(3).
		WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(version))
}

func TestMySQLSchedulerRollsBackClockWhenSchedulerStateUpdateFails(t *testing.T) {
	store, mock := queueSQLFixture(t)
	snap := ScheduleSnapshot{ID: 3, Version: 2, OwnerEpoch: 4, DatabaseID: schedulerTestDatabase}
	plan := SchedulePlan{Protocol: 1, ID: snap.ID, Version: snap.Version}
	mock.ExpectBegin()
	expectSchedulerFence(mock, snap)
	mock.ExpectExec("INSERT INTO worker_triggerevent").WithArgs(snap.ID, nil, nil).WillReturnResult(sqlmock.NewResult(0, 1))
	failure := errors.New("schedule metadata unavailable")
	mock.ExpectExec("INSERT INTO worker_gorgeschedule").WithArgs(snap.ID, snap.Version).WillReturnError(failure)
	mock.ExpectRollback()
	if err := store.ApplySchedule(t.Context(), snap, plan); !errors.Is(err, failure) {
		t.Fatalf("apply schedule = %v, want metadata error and rollback", err)
	}
}
