package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func integrationConfig(t *testing.T, contents string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "integrations.json")
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORGE_INTEGRATIONS_CONFIG_FILE", path)
}

func expectIntegrationSchema(mock sqlmock.Sqlmock, tables []string) {
	for _, table := range tables {
		mock.ExpectQuery("SELECT ENGINE FROM information_schema.TABLES").WithArgs(table).WillReturnRows(sqlmock.NewRows([]string{"ENGINE"}).AddRow("InnoDB"))
	}
	for _, table := range tables {
		mock.ExpectQuery("SELECT .* FROM " + table + " LIMIT 0").WillReturnRows(sqlmock.NewRows([]string{"fixture"})).RowsWillBeClosed()
	}
}

func TestIntegrationStartupChecksSchemasAndClosesBothPools(t *testing.T) {
	integrationConfig(t, `{"listen":"127.0.0.1:0","token":"integration-fixture","dsn":"main-fixture","factDSN":"fact-fixture","conduitURI":"http://127.0.0.1:1","conduitToken":"fixture-source"}`)
	mainDB, mainMock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	factDB, factMock, err := sqlmock.New()
	if err != nil {
		_ = mainDB.Close()
		t.Fatal(err)
	}
	mainTables := []string{"gorge_integration_effect", "gorge_integration_inbox", "gorge_integration_resolution"}
	factTables := []string{"fact_cursor", "fact_keydimension", "fact_objectdimension", "fact_intdatapoint"}
	for range 2 {
		expectIntegrationSchema(mainMock, mainTables)
		expectIntegrationSchema(factMock, factTables)
	}
	mainMock.ExpectClose()
	factMock.ExpectClose()
	open := func(dsn string) (*sql.DB, error) {
		switch dsn {
		case "main-fixture":
			return mainDB, nil
		case "fact-fixture":
			return factDB, nil
		default:
			return nil, fmt.Errorf("unexpected fixture DSN %q", dsn)
		}
	}
	err = run(open, func(srv *httpx.Server) error {
		for _, tc := range []struct {
			path, token string
			status      int
		}{
			{"/readyz", "", 200}, {"/api/integrations/capabilities", "", 401}, {"/api/integrations/capabilities", "integration-fixture", 200},
		} {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("X-Service-Token", tc.token)
			resp, err := srv.App().Test(req)
			if err != nil {
				return err
			}
			if err := resp.Body.Close(); err != nil {
				return err
			}
			if resp.StatusCode != tc.status {
				return fmt.Errorf("%s returned %d, want %d", tc.path, resp.StatusCode, tc.status)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mainMock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
	if err := factMock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
}

func TestIntegrationStartupRejectsNonTransactionalInbox(t *testing.T) {
	integrationConfig(t, `{"token":"integration-fixture","dsn":"main-fixture"}`)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT ENGINE FROM information_schema.TABLES").WithArgs("gorge_integration_effect").WillReturnRows(sqlmock.NewRows([]string{"engine"}).AddRow("InnoDB"))
	mock.ExpectQuery("SELECT ENGINE FROM information_schema.TABLES").WithArgs("gorge_integration_inbox").WillReturnRows(sqlmock.NewRows([]string{"engine"}).AddRow("MyISAM"))
	mock.ExpectClose()
	err = run(func(string) (*sql.DB, error) { return db, nil }, func(*httpx.Server) error { return errors.New("listener started before validation") })
	if err == nil || !strings.Contains(err.Error(), "gorge_integration_inbox must use InnoDB") {
		t.Fatalf("startup returned %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
