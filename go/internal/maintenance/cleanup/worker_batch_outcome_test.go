package cleanup

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCleanupWorkerFinalizesOutcomesUnderActiveLease(t *testing.T) {
	for _, tc := range []struct {
		name, outcome string
		batch         func(sqlmock.Sqlmock, Policy, int64)
		finishDelay   int64
		failures      int
	}{
		{"short batch", "exhausted", expectCleanupWorkerShortBatch, 14400, 0},
		{"deletion failed", "retryable_failure", expectCleanupWorkerFailedDelete, 10, 1},
		{"database cooldown", "", expectCleanupWorkerRateLimited, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store, mock, p, now, claim := expectCleanupWorkerClaim(t)
				mock.ExpectBegin()
				mock.ExpectQuery(collectorLockQuery).WithArgs(p.ID).WillReturnRows(claim.batch)
				expectCleanupClock(mock, now)
				tc.batch(mock, p, now)
				if tc.outcome != "" {
					expectCleanupWorkerFinish(mock, claim, now, tc.finishDelay, tc.outcome, tc.failures)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
				defer cancel()
				store.Run(ctx)
				if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
					t.Fatalf("cleanup stopped before deadline: %v", ctx.Err())
				}
			})
		})
	}
}

func expectCleanupWorkerClaim(t *testing.T) (*Store, sqlmock.Sqlmock, Policy, int64, *serialCleanupClaim) {
	t.Helper()
	store, mock := cleanupStoreFixture(t, "cache")
	const now int64 = 3000000
	php := cleanupState(t, policy("cache.general.ttl"), "php")
	mock.ExpectQuery(collectorStatusQuery).WithArgs(php.ID).WillReturnRows(cleanupRows(php))
	p := policy("cache.general")
	p.BatchRows, p.RunRows = 4, 2
	state := cleanupState(t, p, "gorge")
	mock.ExpectQuery(collectorStatusQuery).WithArgs(p.ID).WillReturnRows(cleanupRows(state))
	claim := expectSerialCleanupClaim(mock, state, now, now-p.RetentionSeconds)
	expectCleanupSchema(mock, true, 1, "bigint")
	mock.ExpectQuery("EXPLAIN DELETE FROM `cache_general`").WithArgs(sqlmock.AnyArg(), 100).
		WillReturnRows(sqlmock.NewRows([]string{"type", "key"}).AddRow("range", "cache_created"))
	return store, mock, p, now, claim
}

func expectCleanupWorkerBudget(mock sqlmock.Sqlmock, now, next int64) {
	mock.ExpectExec("INSERT IGNORE INTO gorge_gc_control.*__database_budget__").WillReturnResult(sqlmock.NewResult(0, 0))
	schemaResult(mock, "SELECT cycleCutoff.*__database_budget__", nil, "cycleCutoff", next)
	schemaResult(mock, "SELECT CAST", nil, "clock", now*1000000)
}

func expectCleanupWorkerRateLimited(mock sqlmock.Sqlmock, _ Policy, now int64) {
	expectCleanupWorkerBudget(mock, now, now*1000000+1000)
	mock.ExpectRollback()
}

func expectCleanupWorkerDelete(mock sqlmock.Sqlmock, p Policy, now int64) *sqlmock.ExpectedExec {
	expectCleanupWorkerBudget(mock, now, 0)
	cutoff := now - p.RetentionSeconds
	mock.ExpectQuery("EXPLAIN DELETE FROM `cache_general`").WithArgs(cutoff, 2).
		WillReturnRows(sqlmock.NewRows([]string{"type", "key"}).AddRow("range", "cache_created"))
	return mock.ExpectExec("DELETE FROM `cache_general`").WithArgs(cutoff, 2)
}

func expectCleanupWorkerShortBatch(mock sqlmock.Sqlmock, p Policy, now int64) {
	expectCleanupWorkerDelete(mock, p, now).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE gorge_gc_control SET deletedRows=deletedRows\\+").WithArgs(1, now+15, now, p.ID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE gorge_gc_control SET cycleCutoff=CAST.*__database_budget__").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}

func expectCleanupWorkerFailedDelete(mock sqlmock.Sqlmock, p Policy, now int64) {
	expectCleanupWorkerDelete(mock, p, now).WillReturnError(errors.New("database rejected deletion"))
	mock.ExpectRollback()
}

func expectCleanupWorkerFinish(mock sqlmock.Sqlmock, claim *serialCleanupClaim, now, delay int64, outcome string, failures int) {
	mock.ExpectBegin()
	mock.ExpectQuery(collectorLockQuery).WithArgs(claim.leased.ID).WillReturnRows(claim.finish)
	expectCleanupClock(mock, now)
	diagnostic := ""
	if failures > 0 {
		diagnostic = "batch failed; inspect service logs"
	}
	mock.ExpectExec("UPDATE gorge_gc_control SET leaseOwner='',leaseExpires=0,nextRun=").
		WithArgs(now+delay, outcome, failures, diagnostic, claim.leased.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}
