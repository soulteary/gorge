package projection

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCreateRebuildDoesNotReturnJobBeforeCommit(t *testing.T) {
	failure := errors.New("rebuild state unavailable")
	target := Target{BackendID: "es", GenerationID: "blue"}
	for _, stage := range []string{"begin", "insert", "read", "commit"} {
		t.Run(stage, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			expectRebuildCreationFailure(mock, target, stage, failure)
			job, err := store.CreateRebuild(t.Context(), rebuildNamespace, rebuildJobID, target)
			if job != nil || !errors.Is(err, failure) {
				t.Fatalf("rebuild creation returned %+v, %v; want %v", job, err, failure)
			}
		})
	}
}

func expectRebuildCreationFailure(mock sqlmock.Sqlmock, target Target, stage string, failure error) {
	begin := mock.ExpectBegin()
	if stage == "begin" {
		begin.WillReturnError(failure)
		return
	}
	mock.ExpectQuery("SELECT configHash FROM search_projection_target").WithArgs(rebuildNamespace, target.BackendID, target.GenerationID).
		WillReturnRows(sqlmock.NewRows([]string{"configHash"}).AddRow("bound"))
	insert := mock.ExpectExec("INSERT INTO search_projection_rebuild.*COALESCE.*MAX.*phid").
		WithArgs(rebuildNamespace, rebuildJobID, target.BackendID, target.GenerationID, rebuildNamespace)
	if stage == "insert" {
		insert.WillReturnError(failure)
		mock.ExpectRollback()
		return
	}
	insert.WillReturnResult(sqlmock.NewResult(0, 1))
	if stage == "read" {
		mock.ExpectQuery("SELECT backendID,generationID,upperPHID,cursorPHID,status,pages FROM search_projection_rebuild").
			WithArgs(rebuildNamespace, rebuildJobID).WillReturnError(failure)
		mock.ExpectRollback()
		return
	}
	expectRebuildRow(mock, target, "scanning")
	mock.ExpectCommit().WillReturnError(failure)
}

func TestCreateRebuildRejectsInvalidNamespaceBeforeOpeningTransaction(t *testing.T) {
	store := &MySQLStore{}
	job, err := store.CreateRebuild(t.Context(), "wrong namespace", rebuildJobID, Target{BackendID: "es", GenerationID: "blue"})
	if job != nil || err == nil {
		t.Fatalf("invalid rebuild identity returned %+v, %v", job, err)
	}
}
