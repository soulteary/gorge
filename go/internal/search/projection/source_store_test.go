package projection

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

const (
	sourceTestJob   = "source-job"
	sourceTestClass = "TestSource"
)

func encodeScanFixture(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func expectSourceJobRow(mock sqlmock.Sqlmock, target Target, raw string) {
	mock.ExpectQuery("SELECT backendID,generationID,catalog FROM search_projection_source_job").
		WithArgs(rebuildNamespace, sourceTestJob).
		WillReturnRows(sqlmock.NewRows([]string{"backendID", "generationID", "catalog"}).
			AddRow(target.BackendID, target.GenerationID, raw))
}

func sourceShardRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"className", "upperID", "cursorID", "status", "pages", "materialized", "missing", "noEngine"})
}

func expectSourceJobRead(mock sqlmock.Sqlmock, target Target, raw string, rows *sqlmock.Rows) {
	mock.ExpectBegin()
	expectSourceJobRow(mock, target, raw)
	mock.ExpectQuery("SELECT className,upperID,cursorID,status,pages,materialized,missing,noEngine").
		WithArgs(rebuildNamespace, sourceTestJob).WillReturnRows(rows).RowsWillBeClosed()
}

func TestSourceJobCreationRetainsFrozenRanges(t *testing.T) {
	store, mock := rebuildTestStore(t)
	target := Target{BackendID: "es", GenerationID: "blue"}
	frozen := scanCatalog()
	fresh := scanCatalog()
	fresh.Sources[0].UpperID = "8"
	frozenJSON := encodeScanFixture(t, frozen)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT configHash FROM search_projection_target").
		WithArgs(rebuildNamespace, target.BackendID, target.GenerationID).
		WillReturnRows(sqlmock.NewRows([]string{"configHash"}).AddRow("test"))
	mock.ExpectExec("INSERT INTO search_projection_source_job").
		WithArgs(rebuildNamespace, sourceTestJob, target.BackendID, target.GenerationID, encodeScanFixture(t, fresh)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	expectSourceJobRow(mock, target, frozenJSON)
	mock.ExpectExec("INSERT INTO search_projection_source_shard").
		WithArgs(rebuildNamespace, sourceTestJob, sourceTestClass, "2").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	expectSourceJobRead(mock, target, frozenJSON, sourceShardRows().AddRow(sourceTestClass, "2", "1", "scanning", 1, 0, 1, 0))
	mock.ExpectCommit()
	job, err := store.CreateSourceJob(t.Context(), rebuildNamespace, sourceTestJob, target, fresh)
	if err != nil {
		t.Fatal(err)
	}
	if job.Target != target || len(job.Shards) != 1 || job.Shards[0].CursorID != "1" || job.Shards[0].UpperID != "2" || job.Shards[0].Missing != 1 || job.SourceScanComplete {
		t.Fatalf("unexpected frozen job: %+v", job)
	}
	if job.ControlRebuildJobID == sourceTestJob || job.ControlRebuildJobID == "" {
		t.Fatalf("unexpected control job ID: %q", job.ControlRebuildJobID)
	}
}

func TestSourceJobRejectsInvalidPersistedShardInventory(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows *sqlmock.Rows
	}{
		{"missing shard", sourceShardRows()},
		{"complete before upper bound", sourceShardRows().AddRow(sourceTestClass, "2", "1", "complete", 1, 0, 1, 0)},
		{"different upper bound", sourceShardRows().AddRow(sourceTestClass, "3", "3", "complete", 1, 0, 3, 0)},
		{"unreadable page count", sourceShardRows().AddRow(sourceTestClass, "2", "2", "complete", nil, 0, 2, 0)},
		{"row iteration failed", sourceShardRows().AddRow(sourceTestClass, "2", "2", "complete", 1, 0, 2, 0).
			RowError(0, errors.New("connection reset"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			expectSourceJobRead(mock, Target{"es", "blue"}, encodeScanFixture(t, scanCatalog()), tc.rows)
			mock.ExpectRollback()
			if got, err := store.SourceJob(t.Context(), rebuildNamespace, sourceTestJob); got != nil || err == nil {
				t.Fatalf("persisted inventory returned %+v, %v", got, err)
			}
		})
	}
}

func expectSourceLease(mock sqlmock.Sqlmock, catalog string, target Target, cursor string) {
	expectSourceJobRow(mock, target, catalog)
	mock.ExpectQuery("SELECT cursorID,upperID,leaseEpoch FROM search_projection_source_shard").
		WithArgs(rebuildNamespace, sourceTestJob, sourceTestClass).
		WillReturnRows(sqlmock.NewRows([]string{"cursorID", "upperID", "leaseEpoch"}).AddRow(cursor, "2", 7))
}

func claimFixture(t *testing.T, mock sqlmock.Sqlmock, target Target, updated int64) {
	t.Helper()
	mock.ExpectBegin()
	expectSourceLease(mock, encodeScanFixture(t, scanCatalog()), target, "0")
	mock.ExpectExec("UPDATE search_projection_source_shard SET leaseOwner=").
		WithArgs(rebuildOwner, rebuildNamespace, sourceTestJob, sourceTestClass).
		WillReturnResult(sqlmock.NewResult(0, updated))
	if updated == 1 {
		mock.ExpectCommit()
	} else {
		mock.ExpectRollback()
	}
}

func expectSourceProgress(mock sqlmock.Sqlmock, changed int64) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT jobID FROM search_projection_source_job").
		WithArgs(rebuildNamespace, sourceTestJob).
		WillReturnRows(sqlmock.NewRows([]string{"jobID"}).AddRow(sourceTestJob))
	mock.ExpectExec("UPDATE search_projection_source_shard SET cursorID=").
		WithArgs("2", "complete", 0, 1, 1, rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, 8).
		WillReturnResult(sqlmock.NewResult(0, changed))
}

func expectSourceRetry(mock sqlmock.Sqlmock) {
	mock.ExpectExec("UPDATE search_projection_source_shard SET leaseOwner='',leaseExpires=0,nextAttempt=").
		WithArgs(rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, 8).
		WillReturnResult(sqlmock.NewResult(0, 1))
}

func sourceAbsencePage() *SourcePage {
	return &SourcePage{
		Version: 1, Namespace: rebuildNamespace, SerializerVersion: "test-v1",
		ClassName: sourceTestClass, AfterID: "0", UpperID: "2", NextID: "2", Complete: true, Materialized: true,
		Items: []SourceItem{
			{SourceID: "1", PHID: "PHID-TASK-a", Status: "missing"},
			{SourceID: "2", PHID: "PHID-TASK-b", Status: "no-engine"},
		},
	}
}

func TestLastSourceShardCommitsRepairJobWithProgress(t *testing.T) {
	store, mock := rebuildTestStore(t)
	target := Target{"es", "blue"}
	claimFixture(t, mock, target, 1)
	expectSourceProgress(mock, 1)
	mock.ExpectQuery("SELECT COUNT").WithArgs(rebuildNamespace, sourceTestJob).
		WillReturnRows(sqlmock.NewRows([]string{"pending"}).AddRow(0))
	controlID := sourceRebuildID(rebuildNamespace, sourceTestJob)
	mock.ExpectExec("INSERT INTO search_projection_rebuild").
		WithArgs(rebuildNamespace, controlID, target.BackendID, target.GenerationID, rebuildNamespace).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery("SELECT backendID,generationID FROM search_projection_rebuild").
		WithArgs(rebuildNamespace, controlID).
		WillReturnRows(sqlmock.NewRows([]string{"backendID", "generationID"}).AddRow(target.BackendID, target.GenerationID))
	mock.ExpectCommit()
	provider := &scanFixture{page: sourceAbsencePage()}
	if err := store.StepSourceShard(t.Context(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider); err != nil || provider.calls != 1 {
		t.Fatalf("scan result: %v, provider calls: %d", err, provider.calls)
	}
}

func TestSourceScanRollsBackProgressWhenWorkerLosesLease(t *testing.T) {
	store, mock := rebuildTestStore(t)
	claimFixture(t, mock, Target{"es", "blue"}, 1)
	expectSourceProgress(mock, 0)
	mock.ExpectRollback()
	expectSourceRetry(mock)
	provider := &scanFixture{page: sourceAbsencePage()}
	err := store.StepSourceShard(t.Context(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider)
	if !errors.Is(err, ErrLeaseLost) || provider.calls != 1 {
		t.Fatalf("scan result: %v, provider calls: %d", err, provider.calls)
	}
}

func TestSourceScanRetriesProviderFailureWithoutAdvancingCursor(t *testing.T) {
	store, mock := rebuildTestStore(t)
	claimFixture(t, mock, Target{"es", "blue"}, 1)
	expectSourceRetry(mock)
	unavailable := errors.New("source unavailable")
	provider := &scanFixture{err: unavailable}
	err := store.StepSourceShard(t.Context(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider)
	if !errors.Is(err, unavailable) || provider.calls != 1 {
		t.Fatalf("scan result: %v, provider calls: %d", err, provider.calls)
	}
}
