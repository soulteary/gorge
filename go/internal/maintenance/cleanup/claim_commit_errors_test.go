package cleanup

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCleanupClaimDoesNotReturnLeaseBeforeDatabaseCommit(t *testing.T) {
	cause := errors.New("cleanup authority temporarily unavailable")
	for _, stage := range []string{"begin", "clock", "update", "commit"} {
		t.Run(stage, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			p := policy("cache.general")
			expectCleanupClaimFailure(mock, cleanupState(t, p, "gorge"), p, stage, cause)
			lease, err := store.Claim(t.Context(), p.ID, "runner-1", false)
			if lease.ID != "" || !errors.Is(err, cause) {
				t.Fatalf("failed claim obtained %+v, %v; want %v", lease, err, cause)
			}
		})
	}
}

func expectCleanupClaimFailure(mock sqlmock.Sqlmock, state State, policy Policy, stage string, cause error) {
	if stage == "begin" {
		mock.ExpectBegin().WillReturnError(cause)
		return
	}
	lockCleanupState(mock, state)
	if stage == "clock" {
		mock.ExpectQuery("SELECT UNIX_TIMESTAMP").WillReturnError(cause)
		mock.ExpectRollback()
		return
	}
	const now int64 = 3000000
	expectCleanupClock(mock, now)
	update := mock.ExpectExec("UPDATE gorge_gc_control SET leaseOwner=.*fence=fence\\+1").
		WithArgs("runner-1", now+15, now-policy.RetentionSeconds, state.ID)
	if stage == "update" {
		update.WillReturnError(cause)
		mock.ExpectRollback()
		return
	}
	update.WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit().WillReturnError(cause)
}
