package taskqueue

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

type executionScheduleTime struct {
	start  int64
	offset int64
}

func (m executionScheduleTime) Match(value driver.Value) bool {
	n, ok := value.(int64)
	return ok && n >= m.start+m.offset && n <= time.Now().Unix()+m.offset
}

func TestResolveMySQLWritesOnlyTheCurrentLeaseOutcome(t *testing.T) {
	writeErr := errors.New("active row deletion failed")
	for _, tc := range []struct {
		name, outcome string
		seconds       int
		retryWait     *int
		want          error
	}{
		{name: "default retry", outcome: "retry", seconds: 30},
		{name: "retry override", outcome: "retry", seconds: 7, retryWait: new(7)},
		{name: "minimum yield", outcome: "yield", seconds: 5},
		{name: "terminal failure", outcome: "failure"},
		{name: "terminal failure rolls back", outcome: "failure", want: writeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := queueSQLFixture(t)
			lease := executionRequest().ExecutionLease
			req := &contracts.ResolveRequest{ExecutionLease: lease, Outcome: tc.outcome, Duration: 1, RetryWait: tc.retryWait}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT.*FROM worker_activetask.*FOR UPDATE").WithArgs(lease.TaskID).WillReturnRows(executionRows(lease.LeaseExpires))
			wall := time.Now().Unix()
			current := executionScheduleTime{start: wall}
			due := executionScheduleTime{start: wall, offset: int64(tc.seconds)}
			switch tc.outcome {
			case "retry":
				mock.ExpectExec("UPDATE worker_activetask SET failureCount =").WithArgs(current, due, current, lease.TaskID).WillReturnResult(sqlmock.NewResult(0, 1))
			case "yield":
				mock.ExpectExec("UPDATE worker_activetask SET leaseOwner =").WithArgs(contracts.YieldOwner, due, current, lease.TaskID).WillReturnResult(sqlmock.NewResult(0, 1))
			case "failure":
				mock.ExpectExec("INSERT INTO worker_archivetask").WithArgs(lease.TaskID, "Parent", lease.LeaseOwner, lease.LeaseExpires, 0, 9, 2500, nil, nil, contracts.ResultFailure, 0, 10, current, current).WillReturnResult(sqlmock.NewResult(0, 1))
				deleteRow := mock.ExpectExec("DELETE FROM worker_activetask").WithArgs(lease.TaskID)
				if tc.want != nil {
					deleteRow.WillReturnError(tc.want)
				} else {
					deleteRow.WillReturnResult(sqlmock.NewResult(0, 1))
				}
			}
			if tc.want != nil {
				mock.ExpectRollback()
			} else {
				mock.ExpectCommit()
			}
			if err := store.Resolve(t.Context(), req); !errors.Is(err, tc.want) {
				t.Fatalf("resolve returned %v, want %v", err, tc.want)
			}
		})
	}
}

func TestResolveMySQLRefusesMissingOrExpiredLeases(t *testing.T) {
	for _, expired := range []bool{false, true} {
		store, mock := queueSQLFixture(t)
		lease := executionRequest().ExecutionLease
		mock.ExpectBegin()
		row := mock.ExpectQuery("SELECT.*FROM worker_activetask.*FOR UPDATE").WithArgs(lease.TaskID)
		if expired {
			lease.LeaseExpires = time.Now().Add(-time.Minute).Unix()
			row.WillReturnRows(executionRows(lease.LeaseExpires))
		} else {
			row.WillReturnError(sql.ErrNoRows)
		}
		mock.ExpectRollback()
		if err := store.Resolve(t.Context(), &contracts.ResolveRequest{ExecutionLease: lease, Outcome: "retry"}); !errors.Is(err, ErrLeaseConflict) {
			t.Fatalf("stale resolve returned %v", err)
		}
	}
}
