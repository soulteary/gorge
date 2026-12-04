package taskqueue

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestRenewMySQLDoesNotReturnALeaseWhenStorageFails(t *testing.T) {
	failure := errors.New("renewal database unavailable")
	for _, tc := range []struct {
		name string
		plan func(sqlmock.Sqlmock, *contracts.RenewRequest)
		want error
	}{
		{"begin", func(mock sqlmock.Sqlmock, _ *contracts.RenewRequest) {
			mock.ExpectBegin().WillReturnError(failure)
		}, failure},
		{"missing task", func(mock sqlmock.Sqlmock, req *contracts.RenewRequest) {
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT.*FOR UPDATE").WithArgs(req.TaskID).WillReturnError(sql.ErrNoRows)
			mock.ExpectRollback()
		}, ErrLeaseConflict},
		{"read", func(mock sqlmock.Sqlmock, req *contracts.RenewRequest) {
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT.*FOR UPDATE").WithArgs(req.TaskID).WillReturnError(failure)
			mock.ExpectRollback()
		}, failure},
		{"update", func(mock sqlmock.Sqlmock, req *contracts.RenewRequest) {
			expectRenewalTask(mock, req)
			mock.ExpectExec("UPDATE worker_activetask SET leaseExpires").WithArgs(req.LeaseExpires, req.TaskID).WillReturnError(failure)
			mock.ExpectRollback()
		}, failure},
		{"commit", func(mock sqlmock.Sqlmock, req *contracts.RenewRequest) {
			expectRenewalTask(mock, req)
			mock.ExpectExec("UPDATE worker_activetask SET leaseExpires").WithArgs(req.LeaseExpires, req.TaskID).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit().WillReturnError(failure)
		}, failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := queueSQLFixture(t)
			request := &contracts.RenewRequest{ExecutionLease: executionRequest().ExecutionLease, Duration: 30}
			tc.plan(mock, request)
			if task, err := store.Renew(t.Context(), request); task != nil || !errors.Is(err, tc.want) {
				t.Fatalf("renew yielded %+v, %v; want %v", task, err, tc.want)
			}
		})
	}
}

func expectRenewalTask(mock sqlmock.Sqlmock, req *contracts.RenewRequest) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT.*FOR UPDATE").WithArgs(req.TaskID).WillReturnRows(executionRows(req.LeaseExpires))
}
