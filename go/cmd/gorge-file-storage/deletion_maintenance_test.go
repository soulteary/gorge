package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/filestorage"
)

func TestStorageMaintenanceContinuesAfterDeletionAndUploadErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			mock.ExpectClose()
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}()
		root := filepath.Join(t.TempDir(), "uploads")
		uploads, err := filestorage.NewUploads(root)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(root, root+"-offline"); err != nil {
			t.Fatal(err)
		}
		mock.ExpectBegin().WillReturnError(errors.New("deletion database unavailable"))
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT id,storageEngine,storageHandle,attempts FROM file_gorgedeletion").
			WithArgs(sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"id", "engine", "handle", "attempts"}))
		mock.ExpectRollback()
		ctx, cancel := context.WithTimeout(t.Context(), 11*time.Second)
		defer cancel()
		runMaintenance(ctx, db, nil, uploads)
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("maintenance stopped before its context: %v", ctx.Err())
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}
