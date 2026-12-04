package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
	"github.com/soulteary/gorge/go/internal/search"
	"github.com/soulteary/gorge/go/internal/search/projection"
)

func TestSearchRuntimeReadinessIncludesProjectionDatabase(t *testing.T) {
	writeSearchCommandConfig(t, `{"backends":[{"type":"test"}],"serviceToken":"search-fixture","projection":{"namespace":"default"}}`)
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectPing()
	mock.ExpectPing().WillReturnError(errors.New("local DB unavailable"))
	mock.ExpectClose()
	open := projectionFixture(t, db)
	if err := runSearch(open, sql.Open, func(server *httpx.Server) error {
		assertSearchResponse(t, server, "/readyz", http.StatusOK)
		assertSearchResponse(t, server, "/readyz", http.StatusServiceUnavailable)
		assertProjectionCapabilities(t, server)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSearchRuntimeClosesControlDatabaseWhenSourceSettingsFail(t *testing.T) {
	for _, tc := range []struct{ name, config, want string }{
		{"unbound delivery", `"deliveries":[{"backendID":"es","generationID":"blue"}]`, "all projection targets"},
		{"invalid source scanner", `"sourceScan":{"conduitURL":"invalid"}`, "invalid source scan configuration"},
		{"invalid source outbox", `"sourceOutboxDSN":"invalid"`, "invalid search outbox database configuration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GORGE_SEARCH_SOURCE_TOKEN", "fixture")
			writeSearchCommandConfig(t, `{"serviceToken":"search-fixture","projection":{"namespace":"default","targets":[{"backendID":"es","generationID":"blue"},{"backendID":"es","generationID":"green"}],`+tc.config+`}}`)
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectClose()
			err = runSearch(projectionFixture(t, db), func(string, string) (*sql.DB, error) {
				return nil, errors.New("invalid DSN")
			}, func(*httpx.Server) error {
				t.Fatal("invalid projection settings started the listener")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("startup err = %v, want %q", err, tc.want)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSearchOutboxProbeClosesConnectionIfSchemaIsUnavailable(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("FROM search_gorgeoutbox LIMIT 0").WillReturnError(errors.New("table unavailable"))
	mock.ExpectClose()
	got, err := openSourceOutbox(t.Context(), "local-fixture", func(driver, dsn string) (*sql.DB, error) {
		if driver != "mysql" || dsn != "local-fixture" {
			t.Fatalf("source database = %q/%q", driver, dsn)
		}
		return db, nil
	})
	if got != nil || err == nil || !strings.Contains(err.Error(), "schema unavailable") {
		t.Fatalf("unavailable outbox = %v, %v", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func projectionFixture(t *testing.T, db *sql.DB) func(context.Context, *search.ProjectionConfig, string) (*search.ProjectionIngress, *sql.DB, error) {
	t.Helper()
	return func(_ context.Context, cfg *search.ProjectionConfig, token string) (*search.ProjectionIngress, *sql.DB, error) {
		if cfg == nil || cfg.Namespace != "default" || token != "search-fixture" {
			t.Fatal("projection did not receive the configured namespace and token")
		}
		return &search.ProjectionIngress{Namespace: cfg.Namespace, Targets: append([]projection.Target(nil), cfg.Targets...)}, db, nil
	}
}

func assertSearchResponse(t *testing.T, server *httpx.Server, path string, wanted int) {
	t.Helper()
	resp, err := server.App().Test(httptest.NewRequest(http.MethodGet, path, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != wanted {
		t.Fatalf("%s status = %d, want %d", path, resp.StatusCode, wanted)
	}
}

func assertProjectionCapabilities(t *testing.T, server *httpx.Server) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/search/projections/capabilities", nil)
	req.Header.Set("X-Service-Token", "search-fixture")
	resp, err := server.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var caps struct {
		Data struct {
			Namespace       string `json:"namespace"`
			BackendDelivery bool   `json:"backendDelivery"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&caps); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || caps.Data.Namespace != "default" || caps.Data.BackendDelivery {
		t.Fatalf("projection capabilities = %d, %+v", resp.StatusCode, caps)
	}
}

func TestSearchOutboxProbeReturnsUsableDatabaseAfterSchemaCheck(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("FROM search_gorgeoutbox LIMIT 0").
		WillReturnRows(sqlmock.NewRows([]string{"eventID"})).RowsWillBeClosed()
	mock.ExpectClose()
	got, err := openSourceOutbox(t.Context(), "fixture", func(string, string) (*sql.DB, error) {
		return db, nil
	})
	if err != nil || got != db {
		t.Fatalf("schema probe = %v, %v", got, err)
	}
	if err := got.Close(); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSearchOutboxProbeTreatsResultCloseFailureAsUnavailable(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("FROM search_gorgeoutbox LIMIT 0").
		WillReturnRows(sqlmock.NewRows([]string{"eventID"}).CloseError(errors.New("read completion failed")))
	mock.ExpectClose()
	got, err := openSourceOutbox(t.Context(), "fixture", func(string, string) (*sql.DB, error) {
		return db, nil
	})
	if got != nil || err == nil || !strings.Contains(err.Error(), "schema unavailable") {
		t.Fatalf("schema close failure = %v, %v", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
