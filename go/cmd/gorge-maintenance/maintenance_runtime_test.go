package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
	"github.com/soulteary/gorge/go/internal/maintenance/cleanup"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func maintenanceDatabaseFixture(t *testing.T) (func(string, string) (*sql.DB, error), sqlmock.Sqlmock) {
	t.Helper()
	for _, role := range []string{"CACHE", "CONDUIT", "DAEMON", "DIFFERENTIAL", "MULTIMETER"} {
		t.Setenv("GORGE_MAINTENANCE_"+role+"_DSN", "")
	}
	t.Setenv("GORGE_MAINTENANCE_CACHE_DSN", "fixture@tcp(127.0.0.1:1)/cache")
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	open := func(driver, dsn string) (*sql.DB, error) {
		cfg, err := mysql.ParseDSN(dsn)
		if err != nil || driver != "mysql" || cfg.DBName != "cache" || cfg.Timeout <= 0 || cfg.ReadTimeout <= 0 || cfg.WriteTimeout <= 0 {
			t.Fatalf("unexpected database configuration: driver=%q, DSN=%q, error=%v", driver, dsn, err)
		}
		return db, nil
	}
	return open, mock
}

const maintenanceStateColumns = "collectorID owner ownerEpoch fence policyJSON policyHash leaseOwner leaseExpires nextRun cycleCutoff deletedRows lastSuccess lastState failures lastError"

func expectMaintenanceStatus(mock sqlmock.Sqlmock, collectorID string) {
	mock.ExpectQuery("SELECT collectorID.*FROM gorge_gc_control").
		WithArgs(collectorID).
		WillReturnRows(sqlmock.NewRows(strings.Fields(maintenanceStateColumns)).
			AddRow(collectorID, "paused", 2, 3, "{}", "fixture", "", 0, 0, 0, 19, 0, "idle", 0, ""))
}

func TestMaintenanceListOutputsConfiguredCollectors(t *testing.T) {
	open, mock := maintenanceDatabaseFixture(t)
	expectMaintenanceStatus(mock, "cache.general.ttl")
	expectMaintenanceStatus(mock, "cache.general")
	expectMaintenanceStatus(mock, "cache.markup")
	mock.ExpectClose()
	var output bytes.Buffer
	if err := runMaintenance([]string{"list"}, &output, open, nil); err != nil {
		t.Fatal(err)
	}
	var got []cleanup.State
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != "cache.general.ttl" || got[1].ID != "cache.general" || got[1].Owner != "paused" || got[1].Deleted != 19 || got[2].ID != "cache.markup" {
		t.Fatalf("maintenance list = %#v", got)
	}
}

func TestMaintenanceListPropagatesStatusErrorWithoutPartialJSON(t *testing.T) {
	open, mock := maintenanceDatabaseFixture(t)
	expectMaintenanceStatus(mock, "cache.general.ttl")
	want := errors.New("cleanup database unavailable")
	mock.ExpectQuery("SELECT collectorID.*FROM gorge_gc_control").WithArgs("cache.general").WillReturnError(want)
	mock.ExpectClose()
	var output bytes.Buffer
	if err := runMaintenance([]string{"list"}, &output, open, nil); !errors.Is(err, want) || output.Len() != 0 {
		t.Fatalf("error = %v, output = %q", err, output.String())
	}
}

func TestMaintenanceDefaultServerReportsUnavailableSchema(t *testing.T) {
	open, mock := maintenanceDatabaseFixture(t)
	t.Setenv("GORGE_SERVICE_TOKEN", "maintenance-fixture")
	t.Setenv("GORGE_LISTEN_ADDR", "")
	// Status polling can race with the HTTP probe, so allow both SQL orders.
	mock.MatchExpectationsInOrder(false)
	mock.ExpectQuery("SELECT @@global.read_only").WillReturnError(errors.New("schema unavailable"))
	mock.ExpectClose()
	want := errors.New("serve failed")
	called := false
	err := runMaintenance(nil, io.Discard, open, func(server *httpx.Server) error {
		called = true
		request := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		response, err := server.App().Test(request)
		if err != nil {
			return err
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("readiness status = %d, want 503", response.StatusCode)
		}
		return want
	})
	if !called || !errors.Is(err, want) {
		t.Fatalf("serve called = %t, startup error = %v", called, err)
	}
}
