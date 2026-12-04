package main

import (
	"database/sql"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestSearchRuntimeStartsAndStopsConfiguredProjectionPollers(t *testing.T) {
	t.Setenv("GORGE_SEARCH_SOURCE_TOKEN", "fixture-source")
	writeSearchCommandConfig(t, `{"backends":[{"type":"test"}],"serviceToken":"search-fixture","projection":{"namespace":"default","targets":[{"backendID":"es","generationID":"blue"}],"rebuild":true,"sourceOutboxDSN":"fixture-outbox","sourceScan":{"conduitURL":"http://127.0.0.1:1"}}}`)
	synctest.Test(t, func(t *testing.T) {
		controlDB, control, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		sourceDB, source, err := sqlmock.New()
		if err != nil {
			_ = controlDB.Close()
			t.Fatal(err)
		}
		control.MatchExpectationsInOrder(false)
		control.ExpectQuery("SELECT jobID FROM search_projection_rebuild").
			WithArgs("default", "es", "blue").WillReturnRows(sqlmock.NewRows([]string{"jobID"}))
		control.ExpectQuery("SELECT s.jobID,s.className FROM search_projection_source_shard").
			WithArgs("default", "es", "blue").WillReturnRows(sqlmock.NewRows([]string{"jobID", "className"}))
		control.ExpectClose()
		source.ExpectQuery("FROM search_gorgeoutbox LIMIT 0").WillReturnRows(sqlmock.NewRows([]string{"eventID"})).RowsWillBeClosed()
		source.ExpectQuery("SELECT eventID,payload,attempts FROM search_gorgeoutbox").
			WillReturnRows(sqlmock.NewRows([]string{"eventID", "payload", "attempts"})).RowsWillBeClosed()
		source.ExpectClose()
		stopped := errors.New("fixture listener stopped")
		err = runSearch(projectionFixture(t, controlDB), func(driver, dsn string) (*sql.DB, error) {
			if driver != "mysql" || dsn != "fixture-outbox" {
				t.Fatalf("outbox database = %s/%s", driver, dsn)
			}
			return sourceDB, nil
		}, func(*httpx.Server) error {
			synctest.Wait()
			return stopped
		})
		if !errors.Is(err, stopped) {
			t.Fatalf("search runtime returned %v, want %v", err, stopped)
		}
		for _, mock := range []sqlmock.Sqlmock{control, source} {
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		}
	})
}
