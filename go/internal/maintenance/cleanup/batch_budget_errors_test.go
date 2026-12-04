package cleanup

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCleanupBatchCannotDeleteWhenBudgetIsUnavailable(t *testing.T) {
	failed := errors.New("shared budget unavailable")
	for _, test := range []struct {
		name   string
		expect func(sqlmock.Sqlmock)
	}{
		{"cannot create budget", func(mock sqlmock.Sqlmock) {
			mock.ExpectExec("INSERT IGNORE INTO gorge_gc_control.*__database_budget__").WillReturnError(failed)
		}},
		{"cannot read budget", func(mock sqlmock.Sqlmock) {
			mock.ExpectExec("INSERT IGNORE INTO gorge_gc_control.*__database_budget__").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("SELECT cycleCutoff.*__database_budget__").WillReturnError(failed)
		}},
		{"cannot read server clock", func(mock sqlmock.Sqlmock) {
			mock.ExpectExec("INSERT IGNORE INTO gorge_gc_control.*__database_budget__").WillReturnResult(sqlmock.NewResult(0, 0))
			schemaResult(mock, "SELECT cycleCutoff.*__database_budget__", nil, "cutoff", 0)
			mock.ExpectQuery("SELECT CAST").WillReturnError(failed)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			state, lease := leasedCleanupState(t)
			lockCleanupState(mock, state)
			expectCleanupClock(mock, 100)
			test.expect(mock)
			mock.ExpectRollback()
			count, err := store.Batch(t.Context(), lease, 4)
			if count != 0 || !errors.Is(err, failed) {
				t.Fatalf("cleanup = %d, %v; want an uncommitted batch and original error", count, err)
			}
		})
	}
}

func TestCleanupBatchRejectsInvalidSizeAndPolicyBeforeOpeningSQL(t *testing.T) {
	store, _ := cleanupStoreFixture(t, "cache")
	_, lease := leasedCleanupState(t)
	for _, outside := range []int{0, lease.Policy.BatchRows + 1} {
		if count, err := store.Batch(t.Context(), lease, outside); count != 0 || err == nil || err.Error() != "invalid batch limit" {
			t.Fatalf("batch size %d = %d, %v", outside, count, err)
		}
	}
	lease.Policy.Mode = "unsupported"
	if count, err := store.Batch(t.Context(), lease, 1); count != 0 || err == nil {
		t.Fatalf("invalid policy batch = %d, %v", count, err)
	}
}
