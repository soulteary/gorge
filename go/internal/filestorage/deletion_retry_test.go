package filestorage

import (
	"database/sql"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
)

func TestDeletionRetriesDeadlockWithoutLosingTheNextPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		for _, failure := range []error{&mysql.MySQLError{Number: 1213}, &mysql.MySQLError{Number: 1205}, sql.ErrNoRows} {
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT id,storageEngine").WillReturnError(failure)
			mock.ExpectRollback()
		}
		if err := ProcessDeletion(t.Context(), db, NewRouter(nil), nil); err != nil {
			t.Fatal(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestDeletionRetriesOnlyWithinBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		deadlock := &mysql.MySQLError{Number: 1213}
		for range 3 {
			mock.ExpectBegin().WillReturnError(deadlock)
		}
		if err := ProcessDeletion(t.Context(), db, NewRouter(nil), nil); !errors.Is(err, deadlock) {
			t.Fatalf("retry budget returned %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}
