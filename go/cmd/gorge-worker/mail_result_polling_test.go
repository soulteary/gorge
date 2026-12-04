package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/worker"
)

func TestWorkerMailProjectionRetriesAfterReadFailureAndStopsOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		const query = "SELECT deliveryID,payload,result,revision,projectionAttempts FROM gorge_mail_delivery"
		mock.ExpectQuery(query).WithArgs(sqlmock.AnyArg()).WillReturnError(errors.New("database temporarily unavailable"))
		mock.ExpectQuery(query).WithArgs(sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"deliveryID", "payload", "result", "revision", "projectionAttempts"})).RowsWillBeClosed()
		ctx, cancel := context.WithTimeout(t.Context(), 11*time.Second)
		defer cancel()
		projectMailResults(ctx, db, &worker.Config{})
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("projection stopped before cancellation: %v", ctx.Err())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}
