package main

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestIntegrationStartupClosesMainPoolWhenFactPoolCannotOpen(t *testing.T) {
	integrationConfig(t, `{"token":"integration-fixture","dsn":"main","factDSN":"fact","conduitURI":"http://127.0.0.1:1","conduitToken":"fixture-source"}`)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectClose()
	failure := errors.New("fact pool unavailable")
	err = run(func(dsn string) (*sql.DB, error) {
		switch dsn {
		case "main":
			return db, nil
		case "fact":
			return nil, failure
		default:
			t.Fatalf("unexpected DSN %q", dsn)
			return nil, nil
		}
	}, failIntegrationStartupIfServing(t))
	if !errors.Is(err, failure) {
		t.Fatalf("integration startup = %v, want %v", err, failure)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationStartupPreservesMainPoolError(t *testing.T) {
	integrationConfig(t, `{"token":"integration-fixture","dsn":"main"}`)
	failure := errors.New("main pool unavailable")
	err := run(func(dsn string) (*sql.DB, error) {
		if dsn != "main" {
			t.Errorf("opened unexpected DSN %q", dsn)
		}
		return nil, failure
	}, failIntegrationStartupIfServing(t))
	if !errors.Is(err, failure) {
		t.Fatalf("integration startup = %v, want %v", err, failure)
	}
}

func failIntegrationStartupIfServing(t *testing.T) func(*httpx.Server) error {
	t.Helper()
	return func(*httpx.Server) error {
		t.Error("started serving despite an unavailable database")
		return errors.New("unexpected serving")
	}
}
