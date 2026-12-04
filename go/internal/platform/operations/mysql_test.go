package operations

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func newInventoryDatabase(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return db, mock
}

func expectTableSize(mock sqlmock.Sqlmock, table string) *sqlmock.ExpectedQuery {
	return mock.ExpectQuery("FROM information_schema.TABLES").WithArgs(table)
}

func TestMySQLInventoryIsolatesUnavailableTablesAndDoesNotExposeIdentity(t *testing.T) {
	db, mock := newInventoryDatabase(t)
	const server, database = "fixture-server", "fixture-database"
	mock.ExpectQuery("SELECT @@server_uuid,DATABASE").WillReturnRows(sqlmock.NewRows([]string{"uuid", "db"}).AddRow(server, database))
	expectTableSize(mock, "work_items").WillReturnRows(sqlmock.NewRows([]string{"data", "index"}).AddRow(512, 128))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM `work_items`")).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT `status`,COUNT(*) FROM `work_items` GROUP BY `status`")).
		WillReturnRows(sqlmock.NewRows([]string{"status", "count"}).AddRow("pending", 2).AddRow("completed", 1)).RowsWillBeClosed()
	expectTableSize(mock, "missing_items").WillReturnError(sql.ErrNoRows)
	expectTableSize(mock, "bad_state_rows").WillReturnRows(sqlmock.NewRows([]string{"data", "index"}).AddRow(5, 10))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM `bad_state_rows`")).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT `status`,COUNT(*) FROM `bad_state_rows` GROUP BY `status`")).
		WillReturnRows(sqlmock.NewRows([]string{"status", "count"}).AddRow("pending", 1).AddRow("completed", 1).RowError(1, errors.New("rows interrupted"))).RowsWillBeClosed()
	got := MySQL(t.Context(), db, []Table{{"work_items", "status"}, {"missing_items", ""}, {"bad_state_rows", "status"}, {"invalid name", ""}})
	wantID := fmt.Sprintf("%x", sha256.Sum256([]byte(server+"/"+database)))
	if got["physicalDatabaseIdentity"] != wantID || got["snapshot"] != "observational" {
		t.Fatalf("inventory identity = %+v", got)
	}
	want := []map[string]any{
		{"table": "work_items", "state": "observed", "states": map[string]int64{"pending": 2, "completed": 1}, "records": int64(3), "approximateDataBytes": int64(512), "approximateIndexBytes": int64(128)},
		{"table": "missing_items", "state": "unavailable"}, {"table": "bad_state_rows", "state": "unavailable"}, {"table": "invalid name", "state": "unavailable"},
	}
	if !reflect.DeepEqual(got["tables"], want) {
		t.Fatalf("inventory tables = %#v, want %#v", got["tables"], want)
	}
}

func TestMySQLInventoryPreservesIndependentObservationWhenUUIDUnavailable(t *testing.T) {
	db, mock := newInventoryDatabase(t)
	mock.ExpectQuery("SELECT @@server_uuid,DATABASE").WillReturnError(errors.New("server UUID unavailable"))
	expectTableSize(mock, "observed").WillReturnRows(sqlmock.NewRows([]string{"data", "index"}).AddRow(1, 0))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM `observed`")).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	got := MySQL(t.Context(), db, []Table{{Name: "observed"}})
	if got["physicalIdentityState"] != "unavailable" || got["physicalDatabaseIdentity"] != nil {
		t.Fatalf("identity = %+v", got)
	}
	if tables, ok := got["tables"].([]map[string]any); !ok || len(tables) != 1 || tables[0]["records"] != int64(2) || tables[0]["state"] != "observed" {
		t.Fatalf("table observation = %+v", got["tables"])
	}
}
