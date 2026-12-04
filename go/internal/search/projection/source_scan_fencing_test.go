package projection

import (
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSourceShardRefusesPersistedRangeOutsideFrozenCatalog(t *testing.T) {
	store, mock := rebuildTestStore(t)
	mock.ExpectBegin()
	expectSourceJobRow(mock, Target{"es", "blue"}, encodeScanFixture(t, scanCatalog()))
	mock.ExpectQuery("SELECT cursorID,upperID,leaseEpoch FROM search_projection_source_shard").
		WithArgs(rebuildNamespace, sourceTestJob, sourceTestClass).
		WillReturnRows(sqlmock.NewRows([]string{"cursorID", "upperID", "leaseEpoch"}).AddRow("0", "3", 7))
	mock.ExpectRollback()
	provider := &scanFixture{page: sourceAbsencePage()}

	err := store.StepSourceShard(t.Context(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider)
	if err == nil || !strings.Contains(err.Error(), "differs from frozen catalog") || provider.calls != 0 {
		t.Fatalf("scan = %v, provider calls = %d; want range mismatch before provider", err, provider.calls)
	}
}

func TestSourceShardKeepsCursorWhenRepairTargetsAnotherGeneration(t *testing.T) {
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
	mock.ExpectQuery("SELECT backendID,generationID FROM search_projection_rebuild").
		WithArgs(rebuildNamespace, controlID).
		WillReturnRows(sqlmock.NewRows([]string{"backendID", "generationID"}).AddRow("es", "green"))
	mock.ExpectRollback()
	expectSourceRetry(mock)

	provider := &scanFixture{page: sourceAbsencePage()}
	err := store.StepSourceShard(t.Context(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider)
	if !errors.Is(err, ErrRebuildConflict) || provider.calls != 1 {
		t.Fatalf("scan = %v, provider calls = %d; want one scan and no committed progress", err, provider.calls)
	}
}

func TestSourceShardReleasesLeaseWhenProviderMovesOutsideRequestedPage(t *testing.T) {
	store, mock := rebuildTestStore(t)
	claimFixture(t, mock, Target{"es", "blue"}, 1)
	page := sourceAbsencePage()
	page.UpperID = "3"
	provider := &scanFixture{page: page}
	expectSourceRetry(mock)

	err := store.StepSourceShard(t.Context(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider)
	if err == nil || provider.calls != 1 {
		t.Fatalf("scan = %v, provider calls = %d; want one invalid page and retry", err, provider.calls)
	}
}
