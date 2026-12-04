package integrations

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestIntegrationStoresVerifyEngineAndRequiredColumns(t *testing.T) {
	integrationTables := []string{"gorge_integration_effect", "gorge_integration_inbox", "gorge_integration_resolution"}
	factTables := []string{"fact_cursor", "fact_keydimension", "fact_objectdimension", "fact_intdatapoint"}
	for _, tc := range []struct {
		name   string
		tables []string
		ready  func(Store, context.Context) error
	}{
		{"effects and inbox", integrationTables, Store.Ready},
		{"fact projection", factTables, func(store Store, ctx context.Context) error { return FactReady(ctx, store.DB) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("transactional schema", func(t *testing.T) {
				store, mock := mockIntegrationStore(t)
				expectInnoDBTables(mock, tc.tables)
				for _, table := range tc.tables {
					mock.ExpectQuery("SELECT .* FROM " + regexp.QuoteMeta(table) + " LIMIT 0").
						WillReturnRows(sqlmock.NewRows([]string{"fixture"})).RowsWillBeClosed()
				}
				if err := tc.ready(store, t.Context()); err != nil {
					t.Fatal(err)
				}
			})
			t.Run("nontransactional table", func(t *testing.T) {
				store, mock := mockIntegrationStore(t)
				mock.ExpectQuery("SELECT ENGINE FROM information_schema.TABLES").WithArgs(tc.tables[0]).
					WillReturnRows(sqlmock.NewRows([]string{"ENGINE"}).AddRow("MyISAM"))
				err := tc.ready(store, t.Context())
				if err == nil || !strings.Contains(err.Error(), tc.tables[0]+" must use InnoDB") {
					t.Fatalf("schema readiness = %v", err)
				}
			})
			t.Run("unavailable column", func(t *testing.T) {
				store, mock := mockIntegrationStore(t)
				expectInnoDBTables(mock, tc.tables)
				unavailable := errors.New("required column unavailable")
				mock.ExpectQuery("SELECT .* FROM " + regexp.QuoteMeta(tc.tables[0]) + " LIMIT 0").WillReturnError(unavailable)
				if err := tc.ready(store, t.Context()); !errors.Is(err, unavailable) {
					t.Fatalf("schema readiness = %v, want %v", err, unavailable)
				}
			})
		})
	}
}

func expectInnoDBTables(mock sqlmock.Sqlmock, tables []string) {
	for _, table := range tables {
		mock.ExpectQuery("SELECT ENGINE FROM information_schema.TABLES").WithArgs(table).
			WillReturnRows(sqlmock.NewRows([]string{"ENGINE"}).AddRow("innodb"))
	}
}
