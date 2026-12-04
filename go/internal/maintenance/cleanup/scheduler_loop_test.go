package cleanup

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCleanupSchedulerSkipsOwnedAndBusyCollectors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, mock := cleanupStoreFixture(t, "cache")
		php := cleanupState(t, policy("cache.general.ttl"), "php")
		busy := cleanupState(t, policy("cache.general"), "gorge")
		busy.LeaseOwner = "other-instance"
		busy.LeaseExpires = 3000015
		mock.ExpectQuery(collectorStatusQuery).WithArgs(php.ID).WillReturnRows(cleanupRows(php))
		mock.ExpectQuery(collectorStatusQuery).WithArgs(busy.ID).WillReturnRows(cleanupRows(busy))
		lockCleanupState(mock, busy)
		expectCleanupClock(mock, 3000000)
		mock.ExpectRollback()
		runOneCleanupCycle(t, store)
	})
}

func TestCleanupSchedulerBacksOffUnusableSchemaAndContinues(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, mock := cleanupStoreFixture(t, "cache")
		first := policy("cache.general.ttl")
		mock.ExpectQuery(collectorStatusQuery).WithArgs(first.ID).WillReturnError(errors.New("state temporarily unavailable"))
		p := policy("cache.general")
		state := cleanupState(t, p, "gorge")
		const now int64 = 3000000
		mock.ExpectQuery(collectorStatusQuery).WithArgs(p.ID).WillReturnRows(cleanupRows(state))
		claim := expectSerialCleanupClaim(mock, state, now, now-p.RetentionSeconds)
		schemaResult(mock, "SELECT @@global.read_only", nil, "read_only", 1)
		mock.ExpectBegin()
		mock.ExpectQuery(collectorLockQuery).WithArgs(p.ID).WillReturnRows(claim.finish)
		expectCleanupClock(mock, now)
		mock.ExpectExec("UPDATE gorge_gc_control SET leaseOwner='',leaseExpires=0,nextRun=").
			WithArgs(now+10, "retryable_failure", 1, "batch failed; inspect service logs", p.ID).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		runOneCleanupCycle(t, store)
	})
}

func runOneCleanupCycle(t *testing.T, store *Store) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		store.Run(ctx)
	}()
	synctest.Wait()
	cancel()
	<-done
}
