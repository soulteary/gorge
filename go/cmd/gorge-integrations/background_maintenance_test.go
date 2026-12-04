package main

import (
	"database/sql"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestIntegrationMaintenancePersistsAfterReadAndPurgeErrors(t *testing.T) {
	integrationConfig(t, `{"token":"fixture-token","dsn":"main-fixture","inboxRetentionDays":7}`)
	synctest.Test(t, func(t *testing.T) {
		db, mock := startMaintenanceFixture(t)
		unavailable := errors.New("fixture database temporarily unavailable")
		mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM gorge_integration_effect").WithArgs(sqlmock.AnyArg()).WillReturnError(unavailable)
		purge := "UPDATE gorge_integration_inbox SET payload='' WHERE state='done' AND due<"
		mock.ExpectExec(purge).WithArgs(sqlmock.AnyArg()).WillReturnError(unavailable)
		mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM gorge_integration_effect").WithArgs(sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"unresolved"}).AddRow(3))
		mock.ExpectQuery("SELECT COALESCE.*FROM gorge_integration_inbox").WithArgs(sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"unknown", "pending", "due"}).AddRow(1, 4, time.Now().Unix()))
		mock.ExpectExec(purge).WithArgs(sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectClose()
		runMaintenanceFixture(t, db, mock, 121*time.Second)
	})
}

func TestIntegrationInboxRelayKeepsPollingAfterTransientFailure(t *testing.T) {
	integrationConfig(t, `{"token":"fixture-token","dsn":"main-fixture","conduitURI":"http://127.0.0.1:1","conduitToken":"fixture-conduit","inbound":["raw"],"relayWorkers":1}`)
	synctest.Test(t, func(t *testing.T) {
		db, mock := startMaintenanceFixture(t)
		mock.ExpectBegin().WillReturnError(errors.New("fixture inbox connection unavailable"))
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT id,payload,attempts FROM gorge_integration_inbox").WithArgs(sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id", "payload", "attempts"}))
		mock.ExpectRollback()
		mock.ExpectClose()
		runMaintenanceFixture(t, db, mock, 2500*time.Millisecond)
	})
}

func startMaintenanceFixture(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	expectIntegrationSchema(mock, []string{"gorge_integration_effect", "gorge_integration_inbox", "gorge_integration_resolution"})
	return db, mock
}

func runMaintenanceFixture(t *testing.T, db *sql.DB, mock sqlmock.Sqlmock, runtime time.Duration) {
	t.Helper()
	stop := errors.New("listener stopped")
	err := run(func(string) (*sql.DB, error) { return db, nil }, func(*httpx.Server) error {
		time.Sleep(runtime)
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("listener returned %v, want %v", err, stop)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
