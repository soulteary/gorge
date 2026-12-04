package projection

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSourceCheckWaitsForCompleteInventoryBeforeRepair(t *testing.T) {
	store, mock := rebuildTestStore(t)
	target := Target{BackendID: "es", GenerationID: "blue"}
	shard := sourceShardRows().AddRow(sourceTestClass, "2", "1", "scanning", 1, 0, 1, 0)
	expectSourceJobRead(mock, target, encodeScanFixture(t, scanCatalog()), shard)
	mock.ExpectCommit()
	got, err := store.CheckSourceJob(t.Context(), rebuildNamespace, sourceTestJob)
	if err != nil || got == nil || got.Job.SourceScanComplete || got.Control != nil || got.TransportCaughtUp || got.ActivationAllowed {
		t.Fatalf("incomplete source scan check = %#v, %v", got, err)
	}
}

func TestSourceCheckRepairsControlJobAndReportsHeadDelivery(t *testing.T) {
	for _, tc := range []struct {
		name     string
		observed Target
		wantErr  error
	}{
		{"same generation", Target{"es", "blue"}, nil},
		{"generation drift", Target{"es", "green"}, ErrRebuildConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			target := Target{BackendID: "es", GenerationID: "blue"}
			shard := sourceShardRows().AddRow(sourceTestClass, "2", "2", "complete", 1, 0, 2, 0)
			expectSourceJobRead(mock, target, encodeScanFixture(t, scanCatalog()), shard)
			mock.ExpectCommit()
			id := sourceRebuildID(rebuildNamespace, sourceTestJob)
			expectControlJobRepair(mock, id, target)
			expectControlJobCheck(mock, id, tc.observed)
			got, err := store.CheckSourceJob(t.Context(), rebuildNamespace, sourceTestJob)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("source check error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil {
				assertSourceCheckStatus(t, got, id)
			}
		})
	}
}

func expectControlJobRepair(mock sqlmock.Sqlmock, id string, target Target) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT configHash FROM search_projection_target").
		WithArgs(rebuildNamespace, target.BackendID, target.GenerationID).WillReturnRows(sqlmock.NewRows([]string{"configHash"}).AddRow("target-hash"))
	mock.ExpectExec("INSERT INTO search_projection_rebuild").
		WithArgs(rebuildNamespace, id, target.BackendID, target.GenerationID, rebuildNamespace).WillReturnResult(sqlmock.NewResult(1, 1))
	expectSourceRebuildRow(mock, id, target)
	mock.ExpectCommit()
}

func expectControlJobCheck(mock sqlmock.Sqlmock, id string, target Target) {
	mock.ExpectBegin()
	expectSourceRebuildRow(mock, id, target)
	mock.ExpectQuery("SELECT COUNT.*FROM search_projection_head").
		WithArgs(target.BackendID, target.GenerationID, rebuildNamespace).
		WillReturnRows(sqlmock.NewRows([]string{"knownHeads", "unappliedHeads"}).AddRow(3, 0))
	mock.ExpectQuery("SELECT UNIX_TIMESTAMP").WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(500))
	mock.ExpectExec("INSERT INTO search_projection_rebuild_check").
		WithArgs(rebuildNamespace, id, 3, 0, true, 500).WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()
}

func expectSourceRebuildRow(mock sqlmock.Sqlmock, id string, target Target) {
	mock.ExpectQuery("SELECT backendID,generationID,upperPHID,cursorPHID,status,pages FROM search_projection_rebuild").
		WithArgs(rebuildNamespace, id).
		WillReturnRows(sqlmock.NewRows([]string{"backendID", "generationID", "upperPHID", "cursorPHID", "status", "pages"}).
			AddRow(target.BackendID, target.GenerationID, rebuildUpper, rebuildUpper, "awaiting-delivery", 1))
}

func assertSourceCheckStatus(t *testing.T, got *SourceScanCheck, id string) {
	t.Helper()
	if got == nil || got.Control == nil || !got.Job.SourceScanComplete || !got.TransportCaughtUp {
		t.Fatalf("verified control delivery was lost: %#v", got)
	}
	if got.SourceCoverageVerified || got.ActivationAllowed || got.Control.Job.JobID != id || got.Control.KnownHeads != 3 || got.Control.CheckID != 9 {
		t.Fatalf("source verification reported invalid evidence: %#v, control=%#v", got, got.Control)
	}
}
