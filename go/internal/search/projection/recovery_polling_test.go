package projection

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRebuildPollingRestrictsJobsToConfiguredGenerations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, mock := rebuildTestStore(t)
		targets := []Target{{BackendID: "es", GenerationID: "blue"}, {BackendID: "es", GenerationID: "green"}}
		const query = "SELECT jobID FROM search_projection_rebuild WHERE namespace.*backendID=.*generationID=.* OR .*backendID=.*generationID="
		mock.ExpectQuery(query).WithArgs(rebuildNamespace, "es", "blue", "es", "green").
			WillReturnRows(sqlmock.NewRows([]string{"jobID"}).AddRow(rebuildJobID))
		mock.ExpectBegin().WillReturnError(errors.New("target temporarily unavailable"))
		mock.ExpectQuery(query).WithArgs(rebuildNamespace, "es", "blue", "es", "green").
			WillReturnRows(sqlmock.NewRows([]string{"jobID"}))
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		store.RunRebuilds(ctx, rebuildNamespace, rebuildOwner, targets)
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("rebuild loop stopped before cancellation: %v", ctx.Err())
		}
	})
}

func TestSourceScanPollingRestrictsShardsToConfiguredGenerations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, mock := rebuildTestStore(t)
		targets := []Target{{BackendID: "es", GenerationID: "blue"}, {BackendID: "es2", GenerationID: "green"}}
		const query = "SELECT s.jobID,s.className FROM search_projection_source_shard.*j.backendID=.*j.generationID=.* OR .*j.backendID=.*j.generationID="
		mock.ExpectQuery(query).WithArgs(rebuildNamespace, "es", "blue", "es2", "green").
			WillReturnRows(sqlmock.NewRows([]string{"jobID", "className"}).AddRow(sourceTestJob, sourceTestClass))
		mock.ExpectBegin().WillReturnError(errors.New("source temporarily unavailable"))
		mock.ExpectQuery(query).WithArgs(rebuildNamespace, "es", "blue", "es2", "green").
			WillReturnRows(sqlmock.NewRows([]string{"jobID", "className"}))
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		store.RunSourceScans(ctx, rebuildNamespace, rebuildOwner, targets, &scanFixture{})
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("source scan loop stopped before cancellation: %v", ctx.Err())
		}
	})
}
