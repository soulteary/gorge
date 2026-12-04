package taskqueue

import (
	"errors"
	"regexp"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestMySQLYieldKeepsMinimumDelayAndReturnsWriteFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, db := queueSQLFixture(t)
		const taskID = 17
		statement := regexp.QuoteMeta("UPDATE worker_activetask SET leaseOwner = ?, leaseExpires = ?, dateModified = ? WHERE id = ?")
		now := time.Now().Unix()
		db.ExpectExec(statement).WithArgs(contracts.YieldOwner, now+5, now, taskID).
			WillReturnResult(sqlmock.NewResult(0, 1))
		if err := store.Yield(t.Context(), taskID, 1); err != nil {
			t.Fatalf("yield with minimum delay: %v", err)
		}

		failure := errors.New("queue database unavailable")
		db.ExpectExec(statement).WithArgs(contracts.YieldOwner, now+30, now, taskID).
			WillReturnError(failure)
		if err := store.Yield(t.Context(), taskID, 30); !errors.Is(err, failure) {
			t.Fatalf("yield write error = %v, want %v", err, failure)
		}
	})
}
