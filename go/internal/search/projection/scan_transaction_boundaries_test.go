package projection

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSourceShardRejectsFrozenCatalogDriftBeforeScanning(t *testing.T) {
	store, mock := rebuildTestStore(t)
	target := Target{"es", "blue"}
	catalog := scanCatalog()
	catalog.Sources[0].UpperID = "4"
	mock.ExpectBegin()
	expectSourceLease(mock, encodeScanFixture(t, catalog), target, "0")
	mock.ExpectRollback()
	provider := &scanFixture{page: sourceAbsencePage()}
	err := store.StepSourceShard(t.Context(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider)
	if err == nil || !strings.Contains(err.Error(), "differs from frozen catalog") || provider.calls != 0 {
		t.Fatalf("drifted source shard returned %v, provider calls=%d", err, provider.calls)
	}
}

func TestSourceShardUnavailableLeaseSkipsProvider(t *testing.T) {
	store, mock := rebuildTestStore(t)
	claimFixture(t, mock, Target{"es", "blue"}, 0)
	provider := &scanFixture{page: sourceAbsencePage()}
	err := store.StepSourceShard(t.Context(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider)
	if !errors.Is(err, sql.ErrNoRows) || provider.calls != 0 {
		t.Fatalf("unavailable lease returned %v, provider calls=%d", err, provider.calls)
	}
}

func TestSourceShardRollsBackProgressIfRepairTargetsAnotherGeneration(t *testing.T) {
	store, mock := rebuildTestStore(t)
	target := Target{"es", "blue"}
	claimFixture(t, mock, target, 1)
	expectSourceProgress(mock, 1)
	mock.ExpectQuery("SELECT COUNT").WithArgs(rebuildNamespace, sourceTestJob).
		WillReturnRows(sqlmock.NewRows([]string{"pending"}).AddRow(0))
	controlID := sourceRebuildID(rebuildNamespace, sourceTestJob)
	mock.ExpectExec("INSERT INTO search_projection_rebuild").
		WithArgs(rebuildNamespace, controlID, target.BackendID, target.GenerationID, rebuildNamespace).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT backendID,generationID FROM search_projection_rebuild").WithArgs(rebuildNamespace, controlID).
		WillReturnRows(sqlmock.NewRows([]string{"backendID", "generationID"}).AddRow("es", "other"))
	mock.ExpectRollback()
	expectSourceRetry(mock)
	provider := &scanFixture{page: sourceAbsencePage()}
	err := store.StepSourceShard(t.Context(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider)
	if !errors.Is(err, ErrRebuildConflict) || provider.calls != 1 {
		t.Fatalf("conflicting repair returned %v, provider calls=%d", err, provider.calls)
	}
}

func TestProjectionRebuildPreservesCursorWhenHeadRowsAreIncomplete(t *testing.T) {
	interrupted := errors.New("head result set interrupted")
	for _, tc := range []struct {
		name, want string
		rows       *sqlmock.Rows
	}{
		{"null head payload", "converting NULL to string", sqlmock.NewRows([]string{"phid", "envelope"}).AddRow("PHID-TASK-x", nil)},
		{"partial result set", interrupted.Error(), sqlmock.NewRows([]string{"phid", "envelope"}).
			AddRow("PHID-TASK-x", `{"unused":true}`).AddRow("PHID-TASK-y", "not delivered").RowError(1, interrupted)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			expectRebuildLease(mock, 1, "scanning")
			expectRebuildPage(mock, "scanning", tc.rows)
			expectRebuildRelease(mock)
			err := store.StepRebuild(t.Context(), rebuildNamespace, rebuildJobID, rebuildOwner)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("incomplete head page returned %v, want %q", err, tc.want)
			}
		})
	}
}
