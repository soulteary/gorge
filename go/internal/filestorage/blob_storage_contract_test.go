package filestorage

import (
	"database/sql"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func mysqlBlobContractFixture(t *testing.T) (*MySQLBlobEngine, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	engine := NewMySQLBlobEngine(db, 1024)
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return engine, mock
}

func TestMySQLBlobStoragePreservesDataAndTreatsRepeatedDeleteAsSuccess(t *testing.T) {
	engine, db := mysqlBlobContractFixture(t)
	db.ExpectPing()
	if err := engine.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	db.ExpectExec("INSERT INTO file_storageblob").WithArgs([]byte("fixture"), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(42, 1))
	handle, err := engine.WriteFile(t.Context(), strings.NewReader("fixture"), 7, WriteParams{})
	if err != nil || handle != "42" {
		t.Fatalf("write = %q, %v", handle, err)
	}
	db.ExpectQuery("SELECT data FROM file_storageblob").WithArgs(42).
		WillReturnRows(sqlmock.NewRows([]string{"data"}).AddRow([]byte("fixture"))).RowsWillBeClosed()
	body, size, err := engine.ReadFile(t.Context(), handle)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := io.ReadAll(body)
	closeErr := body.Close()
	if err != nil || closeErr != nil || string(actual) != "fixture" || size != 7 {
		t.Fatalf("read = %q (%d), %v", actual, size, errors.Join(err, closeErr))
	}
	for _, affected := range []int64{1, 0} {
		db.ExpectExec("DELETE FROM file_storageblob").WithArgs(42).WillReturnResult(sqlmock.NewResult(0, affected))
		if err := engine.DeleteFile(t.Context(), handle); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMySQLBlobStorageReportsDatabaseAndReaderFailures(t *testing.T) {
	engine, db := mysqlBlobContractFixture(t)
	failure := errors.New("storage temporarily unavailable")
	if handle, err := engine.WriteFile(t.Context(), blobErrorReader{failure}, 5, WriteParams{}); handle != "" || !errors.Is(err, failure) {
		t.Fatalf("write on reader failure = %q, %v", handle, err)
	}
	insert := func() *sqlmock.ExpectedExec {
		return db.ExpectExec("INSERT INTO file_storageblob").WithArgs([]byte("fixture"), sqlmock.AnyArg(), sqlmock.AnyArg())
	}
	insert().WillReturnError(failure)
	if handle, err := engine.WriteFile(t.Context(), strings.NewReader("fixture"), 7, WriteParams{}); handle != "" || !errors.Is(err, failure) {
		t.Fatalf("write on insert failure = %q, %v", handle, err)
	}
	insert().WillReturnResult(sqlmock.NewErrorResult(failure))
	if handle, err := engine.WriteFile(t.Context(), strings.NewReader("fixture"), 7, WriteParams{}); handle != "" || !errors.Is(err, failure) {
		t.Fatalf("write missing inserted handle = %q, %v", handle, err)
	}
	db.ExpectQuery("SELECT data FROM file_storageblob").WithArgs(42).WillReturnError(sql.ErrNoRows)
	if _, _, err := engine.ReadFile(t.Context(), "42"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing blob = %v", err)
	}
	db.ExpectQuery("SELECT data FROM file_storageblob").WithArgs(42).WillReturnError(failure)
	if _, _, err := engine.ReadFile(t.Context(), "42"); !errors.Is(err, failure) {
		t.Fatalf("unavailable blob = %v", err)
	}
	db.ExpectExec("DELETE FROM file_storageblob").WithArgs(42).WillReturnError(failure)
	if err := engine.DeleteFile(t.Context(), "42"); !errors.Is(err, failure) {
		t.Fatalf("failed delete = %v", err)
	}
}

type blobErrorReader struct{ err error }

func (r blobErrorReader) Read([]byte) (int, error) { return 0, r.err }
