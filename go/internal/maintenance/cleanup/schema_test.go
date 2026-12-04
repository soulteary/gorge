package cleanup

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func schemaResult(mock sqlmock.Sqlmock, query string, args []driver.Value, column string, value any) {
	mock.ExpectQuery(query).WithArgs(args...).WillReturnRows(sqlmock.NewRows([]string{column}).AddRow(value))
}

func expectCleanupSchema(mock sqlmock.Sqlmock, visible bool, indexCount int, timestampType string) {
	schemaResult(mock, "SELECT @@global.read_only", nil, "read_only", 0)
	for _, table := range []string{"gorge_gc_control", "cache_general"} {
		schemaResult(mock, "SELECT ENGINE FROM information_schema.TABLES", []driver.Value{table}, "ENGINE", "InnoDB")
	}
	for _, key := range []struct{ table, column string }{{"gorge_gc_control", "collectorID"}, {"cache_general", "id"}} {
		schemaResult(mock, "SELECT COUNT.*INDEX_NAME='PRIMARY' AND COLUMN_NAME='"+key.column+"'", []driver.Value{key.table}, "count", 1)
	}
	visibility := 0
	indexQuery := "SELECT COUNT.*SUB_PART IS NULL$"
	if visible {
		visibility = 1
		indexQuery = "SELECT COUNT.*SUB_PART IS NULL AND IS_VISIBLE='YES'$"
	}
	schemaResult(mock, "SELECT COUNT.*COLUMN_NAME='IS_VISIBLE'", nil, "count", visibility)
	schemaResult(mock, indexQuery, []driver.Value{"cache_general", "cacheCreated"}, "count", indexCount)
	if indexCount != 0 {
		schemaResult(mock, "SELECT DATA_TYPE FROM information_schema.COLUMNS", []driver.Value{"cache_general", "cacheCreated"}, "DATA_TYPE", timestampType)
	}
}

func TestCleanupSchemaRequiresUsableIndexAndIntegerTimestamp(t *testing.T) {
	for _, tc := range []struct {
		name, timestamp, message string
		visible                  bool
		indexes                  int
	}{
		{"MySQL uses visibility filter", "bigint", "", true, 1},
		{"MariaDB relies on the explain plan", "int", "", false, 1},
		{"no visible index", "", "requires leading cacheCreated index", true, 0},
		{"unsafe timestamp type", "varchar", "unsupported timestamp type varchar", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			expectCleanupSchema(mock, tc.visible, tc.indexes, tc.timestamp)
			if tc.message == "" {
				mock.ExpectQuery("EXPLAIN DELETE FROM `cache_general`").WithArgs(sqlmock.AnyArg(), 100).
					WillReturnRows(sqlmock.NewRows([]string{"key", "table", "type"}).AddRow("cache_created", "cache_general", "range")).RowsWillBeClosed()
			}
			err := store.ValidateSchema(t.Context(), "cache.general")
			if tc.message == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("schema check = %v, want %s", err, tc.message)
			}
		})
	}
}

func TestCleanupSchemaRejectsReadOnlyAndNonTransactionalTargets(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		readOnly      bool
		queryError    error
	}{
		{"read only", "database is read-only", true, nil},
		{"missing control table", "gorge_gc_control schema missing", false, sql.ErrNoRows},
		{"non transactional", "gorge_gc_control requires InnoDB", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			flag := 0
			if tc.readOnly {
				flag = 1
			}
			schemaResult(mock, "SELECT @@global.read_only", nil, "read_only", flag)
			if !tc.readOnly {
				expectation := mock.ExpectQuery("SELECT ENGINE").WithArgs("gorge_gc_control")
				if tc.queryError != nil {
					expectation.WillReturnError(tc.queryError)
				} else {
					expectation.WillReturnRows(sqlmock.NewRows([]string{"ENGINE"}).AddRow("MyISAM"))
				}
			}
			err := store.ValidateSchema(t.Context(), "cache.general")
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("schema check = %v, want %s", err, tc.message)
			}
		})
	}
}

func TestCleanupPlanRequiresRowsAndPreservesReadErrors(t *testing.T) {
	readErr := errors.New("row interrupted")
	for _, tc := range []struct {
		name, message string
		rows          *sqlmock.Rows
		cause         error
	}{
		{"no plan", "missing deletion plan", sqlmock.NewRows([]string{"type", "key"}), nil},
		{"no selected index", "requires an indexed range plan", sqlmock.NewRows([]string{"type", "key"}).AddRow("range", nil), nil},
		{"explain results interrupted", "", sqlmock.NewRows([]string{"type", "key"}).AddRow("range", "cache_created").RowError(0, readErr), readErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			mock.ExpectQuery("EXPLAIN DELETE FROM `cache_general`").WithArgs(42, 2).WillReturnRows(tc.rows).RowsWillBeClosed()
			spec, err := Lookup("cache.general")
			if err != nil {
				t.Fatal(err)
			}
			err = validatePlan(t.Context(), store.DBs["cache"], spec, 42, 2)
			if tc.cause != nil {
				if !errors.Is(err, tc.cause) {
					t.Fatalf("plan check = %v, want %v", err, tc.cause)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("plan check = %v, want %s", err, tc.message)
			}
		})
	}
}
