package cleanup

import (
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCleanupBatchRollsBackIfProgressOrBudgetWriteFails(t *testing.T) {
	rejected := errors.New("cleanup database write rejected")
	for _, stage := range []string{"deletion count", "progress update", "budget update", "commit"} {
		t.Run(stage, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			st, lease := leasedCleanupState(t)
			lockCleanupState(mock, st)
			expectCleanupClock(mock, 100)
			expectCleanupBatchBudget(mock)
			mock.ExpectQuery("EXPLAIN DELETE FROM `cache_general`").
				WithArgs(lease.Cutoff, 4).WillReturnRows(sqlmock.NewRows([]string{"key", "type"}).AddRow("by_created", "range"))
			expectCleanupBatchWrite(mock, lease, stage, rejected)
			count, err := store.Batch(t.Context(), lease, 4)
			if count != 0 || !errors.Is(err, rejected) {
				t.Fatalf("cleanup batch = %d, %v, want rollback", count, err)
			}
		})
	}
}

func expectCleanupBatchBudget(mock sqlmock.Sqlmock) {
	mock.ExpectExec("INSERT IGNORE INTO gorge_gc_control.*__database_budget__").WillReturnResult(sqlmock.NewResult(0, 0))
	schemaResult(mock, "SELECT cycleCutoff.*__database_budget__", nil, "cutoff", 0)
	schemaResult(mock, "SELECT CAST", []driver.Value{}, "clock", 100000000)
}

func expectCleanupBatchWrite(mock sqlmock.Sqlmock, lease Lease, stage string, rejected error) {
	deletion := mock.ExpectExec("DELETE FROM `cache_general`").WithArgs(lease.Cutoff, 4)
	if stage == "deletion count" {
		deletion.WillReturnResult(sqlmock.NewErrorResult(rejected))
		mock.ExpectRollback()
		return
	}
	deletion.WillReturnResult(sqlmock.NewResult(0, 3))
	update := mock.ExpectExec("UPDATE gorge_gc_control SET deletedRows=deletedRows\\+").
		WithArgs(3, 115, 100, lease.ID)
	if stage == "progress update" {
		update.WillReturnError(rejected)
		mock.ExpectRollback()
		return
	}
	update.WillReturnResult(sqlmock.NewResult(0, 1))
	budget := mock.ExpectExec("UPDATE gorge_gc_control SET cycleCutoff=CAST.*__database_budget__")
	if stage == "budget update" {
		budget.WillReturnError(rejected)
		mock.ExpectRollback()
		return
	}
	budget.WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit().WillReturnError(rejected)
}
