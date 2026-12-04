package filestorage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestDeletionIntentDoesNotDeleteReferencedStorage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, mock := deletionTestDB(t)
		expectDeletionIntent(mock, "gorge", "local-disk/key")
		mock.ExpectQuery("SELECT id FROM file WHERE").WithArgs("gorge", "local-disk/key").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(91))
		mock.ExpectExec("UPDATE file_gorgedeletion SET state=").WithArgs("cancelled", 0, "", 12).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		if err := ProcessDeletion(t.Context(), db, nil, nil); err != nil {
			t.Fatal(err)
		}
	})
}

func TestDeletionIntentRetainsBoundedFailureAndRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, mock := deletionTestDB(t)
		const engine, handle = "gorge", "unavailable/key"
		expectDeletionIntent(mock, engine, handle)
		mock.ExpectQuery("SELECT id FROM file WHERE").WithArgs(engine, handle).WillReturnError(sql.ErrNoRows)
		message := fmt.Sprintf("unknown storage engine: %q", "unavailable")
		mock.ExpectExec("UPDATE file_gorgedeletion SET state=").WithArgs("pending", time.Now().Unix()+10, message, 12).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		if err := ProcessDeletion(t.Context(), db, NewRouter(nil), nil); err != nil {
			t.Fatal(err)
		}
	})
}

func TestDeletionTargetRejectsMissingBackendAndMalformedHandle(t *testing.T) {
	for _, tc := range []struct{ engine, handle, want string }{
		{"chunks", "gorge-upload/missing", "upload volume is not configured"},
		{"unsupported", "key", "unsupported deletion engine"},
		{"gorge", "backend/", ErrBadHandle.Error()},
	} {
		err := deleteTarget(t.Context(), NewRouter(nil), nil, tc.engine, tc.handle)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("deletion target %q returned %v, want %q", tc.handle, err, tc.want)
		}
	}
	if err := deleteTarget(t.Context(), NewRouter(nil), nil, "gorge", "missing-slash"); !errors.Is(err, ErrBadHandle) {
		t.Fatalf("missing separator = %v", err)
	}
}

func deletionTestDB(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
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

func expectDeletionIntent(mock sqlmock.Sqlmock, engine, handle string) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id,storageEngine,storageHandle,attempts").WithArgs(time.Now().Unix()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "engine", "handle", "attempts"}).AddRow(12, engine, handle, 1))
}
