package taskqueue

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestMySQLLeaseRollsBackIncompleteUpdates(t *testing.T) {
	failure := errors.New("lease update failed")
	for _, test := range []struct {
		name   string
		expect func(sqlmock.Sqlmock)
	}{
		{"claim unleased row", func(mock sqlmock.Sqlmock) {
			expectUnleasedCandidates(mock, 21)
			expectUnleasedClaim(mock).WillReturnError(failure)
		}},
		{"count unleased claim", func(mock sqlmock.Sqlmock) {
			expectUnleasedCandidates(mock, 21)
			expectUnleasedClaim(mock).WillReturnResult(sqlmock.NewErrorResult(failure))
		}},
		{"list expired after successful claim", func(mock sqlmock.Sqlmock) {
			expectUnleasedCandidates(mock, 21)
			expectUnleasedClaim(mock).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("WHERE leaseExpires <").WithArgs(sqlmock.AnyArg(), 1).WillReturnError(failure)
		}},
		{"claim expired after successful claim", func(mock sqlmock.Sqlmock) {
			expectUnleasedCandidates(mock, 21)
			expectUnleasedClaim(mock).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("WHERE leaseExpires <").WithArgs(sqlmock.AnyArg(), 1).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(22)).RowsWillBeClosed()
			mock.ExpectExec("UPDATE worker_activetask SET leaseOwner.*WHERE leaseExpires <").
				WithArgs("node", sqlmock.AnyArg(), sqlmock.AnyArg(), 22).WillReturnError(failure)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, mock := queueSQLFixture(t)
			mock.ExpectBegin()
			test.expect(mock)
			mock.ExpectRollback()
			tasks, err := store.Lease(t.Context(), 2, "node", nil)
			if len(tasks) != 0 || !errors.Is(err, failure) {
				t.Fatalf("Lease = %v, %v; want rollback and original error", tasks, err)
			}
		})
	}
}

func TestMySQLLeaseRollsBackWhenClaimedRowsCannotBeReturned(t *testing.T) {
	failure := errors.New("claimed task read failed")
	for _, test := range []struct {
		name   string
		expect func(*sqlmock.ExpectedQuery)
	}{
		{"query", func(query *sqlmock.ExpectedQuery) { query.WillReturnError(failure) }},
		{"read rows", func(query *sqlmock.ExpectedQuery) {
			query.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(21).RowError(0, failure)).RowsWillBeClosed()
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, mock := queueSQLFixture(t)
			mock.ExpectBegin()
			expectUnleasedCandidates(mock, 21, 22)
			mock.ExpectExec("UPDATE worker_activetask SET leaseOwner.*WHERE leaseOwner IS NULL AND leaseExpires IS NULL").
				WithArgs("node", sqlmock.AnyArg(), 21, 22).WillReturnResult(sqlmock.NewResult(0, 2))
			test.expect(mock.ExpectQuery("SELECT t.id.*WHERE t.id IN").
				WithArgs(21, 22, "node", sqlmock.AnyArg(), 2))
			mock.ExpectRollback()
			tasks, err := store.Lease(t.Context(), 2, "node", nil)
			if len(tasks) != 0 || !errors.Is(err, failure) {
				t.Fatalf("Lease = %v, %v; want no tasks and original error", tasks, err)
			}
		})
	}
}

func expectUnleasedCandidates(mock sqlmock.Sqlmock, ids ...int) {
	rows := sqlmock.NewRows([]string{"id"})
	for _, id := range ids {
		rows.AddRow(id)
	}
	mock.ExpectQuery("WHERE leaseOwner IS NULL AND leaseExpires IS NULL").WithArgs(2).
		WillReturnRows(rows).RowsWillBeClosed()
}

func expectUnleasedClaim(mock sqlmock.Sqlmock) *sqlmock.ExpectedExec {
	return mock.ExpectExec("UPDATE worker_activetask SET leaseOwner.*WHERE leaseOwner IS NULL AND leaseExpires IS NULL").
		WithArgs("node", sqlmock.AnyArg(), 21)
}
