package taskqueue

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

const schedulerTestDatabase = "9aa6fe80-2564-4dd2-85ab-2ff1fcc32205"

func expectSchedulerFence(mock sqlmock.Sqlmock, snap ScheduleSnapshot) {
	mock.ExpectQuery("SELECT owner, epoch, databaseID.*FOR UPDATE").
		WillReturnRows(sqlmock.NewRows([]string{"owner", "epoch", "databaseID"}).AddRow("gorge", snap.OwnerEpoch, snap.DatabaseID))
	mock.ExpectQuery("SELECT triggerVersion.*FOR UPDATE").WithArgs(snap.ID).
		WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(snap.Version))
	mock.ExpectQuery("SELECT id, lastEventEpoch, nextEventEpoch.*FOR UPDATE").WithArgs(snap.ID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "lastEventEpoch", "nextEventEpoch"}).AddRow(snap.EventID, snap.Last, snap.Next))
	mock.ExpectQuery("SELECT scheduledVersion.*FOR UPDATE").WithArgs(snap.ID).
		WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(snap.ScheduledVersion))
}

func TestSchedulerMySQLAppliesClockAndTaskInOneTransaction(t *testing.T) {
	for _, tc := range []struct {
		name       string
		fire, fail bool
	}{
		{name: "reschedule"}, {name: "fire", fire: true}, {name: "rollback when clock update fails", fire: true, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := queueSQLFixture(t)
			last, due, next := int64(1000), int64(1050), int64(1100)
			snap := ScheduleSnapshot{ID: 3, Version: 2, OwnerEpoch: 4, EventID: 7, Last: &last, Next: &due, ScheduledVersion: 1, Now: due, DatabaseID: schedulerTestDatabase}
			plan := SchedulePlan{Protocol: 1, ID: snap.ID, Version: snap.Version, Next: &next, Fire: tc.fire}
			if tc.fire {
				snap.ScheduledVersion = snap.Version
				plan.Task = &contracts.EnqueueRequest{TaskClass: "Indexer", Data: `{"fixture":true}`}
			}
			mock.ExpectBegin()
			expectSchedulerFence(mock, snap)
			var committedLast driver.Value = last
			if tc.fire {
				mock.ExpectExec("INSERT INTO worker_taskdata").WithArgs(plan.Task.Data).WillReturnResult(sqlmock.NewResult(9, 1))
				mock.ExpectExec("INSERT INTO lisk_counter.*LAST_INSERT_ID").WithArgs("worker_activetask").WillReturnResult(sqlmock.NewResult(17, 1))
				mock.ExpectExec("INSERT INTO worker_activetask").WithArgs(17, "Indexer", nil, 9, contracts.PriorityDefault, nil, nil, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
				committedLast = due
			}
			clock := mock.ExpectExec("INSERT INTO worker_triggerevent").WithArgs(snap.ID, committedLast, next)
			writeErr := errors.New("clock write failed")
			if tc.fail {
				clock.WillReturnError(writeErr)
				mock.ExpectRollback()
			} else {
				clock.WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("INSERT INTO worker_gorgeschedule").WithArgs(snap.ID, snap.Version).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			err := store.ApplySchedule(t.Context(), snap, plan)
			if tc.fail && !errors.Is(err, writeErr) || !tc.fail && err != nil {
				t.Fatalf("apply returned %v", err)
			}
		})
	}
}

func TestSchedulerMySQLRetriesOnlyLatestOwnedSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ownerEpoch int64
	}{{"current", 4}, {"stale", 5}} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := queueSQLFixture(t)
			snap := ScheduleSnapshot{ID: 3, Version: 2, OwnerEpoch: 4, DatabaseID: schedulerTestDatabase}
			mock.ExpectBegin()
			if tc.ownerEpoch != snap.OwnerEpoch {
				mock.ExpectQuery("SELECT owner, epoch, databaseID.*FOR UPDATE").
					WillReturnRows(sqlmock.NewRows([]string{"owner", "epoch", "databaseID"}).AddRow("gorge", tc.ownerEpoch, snap.DatabaseID))
				mock.ExpectRollback()
			} else {
				expectSchedulerFence(mock, snap)
				mock.ExpectExec("INSERT INTO worker_gorgeschedule.*UNIX_TIMESTAMP").WithArgs(snap.ID, snap.ScheduledVersion).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			if err := store.ScheduleFailed(t.Context(), snap); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSchedulerMySQLReadsIdentityAndNullableCandidateEpochs(t *testing.T) {
	store, mock := queueSQLFixture(t)
	mock.ExpectQuery("SELECT COUNT.*information_schema.tables").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(7))
	mock.ExpectQuery("SELECT owner, epoch").WillReturnRows(sqlmock.NewRows([]string{"owner", "epoch"}).AddRow("paused", 5))
	if err := store.ScheduleReady(t.Context()); err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT databaseID").WillReturnRows(sqlmock.NewRows([]string{"databaseID"}).AddRow(schedulerTestDatabase))
	if got, err := store.ScheduleDatabaseID(t.Context()); err != nil || got != schedulerTestDatabase {
		t.Fatalf("scheduler database ID = %q, %v", got, err)
	}
	mock.ExpectQuery("SELECT databaseID").WillReturnRows(sqlmock.NewRows([]string{"databaseID"}).AddRow("short"))
	if _, err := store.ScheduleDatabaseID(t.Context()); err == nil {
		t.Fatal("short database ID accepted")
	}
	columns := []string{"id", "version", "epoch", "eventID", "last", "next", "scheduled", "now", "databaseID"}
	mock.ExpectQuery("SELECT t.id, t.triggerVersion").WithArgs(50).WillReturnRows(sqlmock.NewRows(columns).
		AddRow(1, 9, 5, 0, nil, nil, 0, 1000, schedulerTestDatabase).
		AddRow(2, 3, 5, 6, 800, 900, 3, 1000, schedulerTestDatabase)).RowsWillBeClosed()
	got, err := store.ScheduleCandidates(t.Context(), 50)
	if err != nil || len(got) != 2 {
		t.Fatalf("candidates = %+v, %v", got, err)
	}
	if got[0].Last != nil || got[0].Next != nil || got[0].DatabaseID != schedulerTestDatabase || got[1].Next == nil || *got[1].Next != 900 {
		t.Fatalf("candidate epochs = %+v", got)
	}
	mock.ExpectQuery("SELECT t.id, t.triggerVersion").WithArgs(51).WillReturnError(sql.ErrConnDone)
	if _, err := store.ScheduleCandidates(t.Context(), 51); !errors.Is(err, sql.ErrConnDone) {
		t.Fatalf("query error = %v", err)
	}
}
