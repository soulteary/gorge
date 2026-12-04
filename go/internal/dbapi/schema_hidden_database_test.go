package dbapi

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
)

func TestRequestedSchemaNamesAreBoundedAndTrimmed(t *testing.T) {
	if got := parseRequestedDatabases(""); len(got) != 0 {
		t.Fatalf("empty filter parsed to %v", got)
	}
	names := make([]string, 69)
	for n := range names {
		names[n] = fmt.Sprintf("phorge_module_%d", n)
	}
	raw := ", " + strings.Repeat("x", 129) + " , " + strings.Join(names, " , ") + ","
	if got := parseRequestedDatabases(raw); !slices.Equal(got, names[:64]) {
		t.Fatalf("bounded requested databases = %v", got)
	}
}

func TestHiddenSchemaProbeDistinguishesDeniedMissingAndVisibleDatabases(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    uint16
		denied  bool
		errKind errorKind
	}{
		{name: "database permissions", code: 1044, denied: true},
		{name: "table permissions", code: 1142, denied: true},
		{name: "command permissions", code: 1227, denied: true},
		{name: "missing database", code: 1049},
		{name: "visible database"},
		{name: "configuration unreachable", errKind: kindUnreachable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			query := mock.ExpectQuery("SHOW TABLES IN `phorge_config`")
			if tc.errKind == kindUnreachable {
				query.WillReturnError(errors.New("dial tcp: connection refused"))
			} else if tc.code != 0 {
				query.WillReturnError(&mysql.MySQLError{Number: tc.code, Message: "fixture SQL response"})
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"Tables_in_phorge_config"})).RowsWillBeClosed()
			}
			conn := NewConnFromDB(db, DSN{}, true)
			schema := &DiffService{}
			denied, err := schema.databaseExistsButDenied(t.Context(), conn, "phorge_config")
			if denied != tc.denied {
				t.Fatalf("access denied = %v, want %v", denied, tc.denied)
			}
			assertProbeErrorKind(t, err, tc.errKind)
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func assertProbeErrorKind(t *testing.T, err error, expected errorKind) {
	t.Helper()
	if expected == 0 {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	var dbErr *DBError
	if !errors.As(err, &dbErr) || dbErr.Kind != expected {
		t.Fatalf("schema probe returned %v, want %v", err, expected)
	}
}
