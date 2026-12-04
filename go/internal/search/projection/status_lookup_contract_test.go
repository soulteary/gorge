package projection

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSourceOutboxInspectionReportsOnlyPendingQueueCounts(t *testing.T) {
	store, mock := rebuildTestStore(t)
	query := "SELECT UNIX_TIMESTAMP.*FROM search_gorgeoutbox WHERE deliveredEpoch IS NULL"
	mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"observed", "pending", "due", "retrying"}).AddRow(100, 9, 4, 2))
	got, err := InspectSourceOutbox(t.Context(), store.DB)
	if err != nil || got == nil || got.ObservedEpoch != 100 || got.Pending != 9 || got.Due != 4 || got.Retrying != 2 || got.AgeAvailable {
		t.Fatalf("outbox stats = %+v, %v", got, err)
	}
	cause := errors.New("outbox unavailable")
	mock.ExpectQuery(query).WillReturnError(cause)
	if got, err = InspectSourceOutbox(t.Context(), store.DB); got != nil || !errors.Is(err, cause) {
		t.Fatalf("failed outbox inspection = %+v, %v", got, err)
	}
}

func TestRebuildJobReturnsExactRequestedProgressAndValidatesID(t *testing.T) {
	store, mock := rebuildTestStore(t)
	for _, args := range []struct{ namespace, id string }{{"invalid namespace", "search"}, {rebuildNamespace, "invalid job"}} {
		if job, err := store.RebuildJob(t.Context(), args.namespace, args.id); job != nil || err == nil {
			t.Fatalf("invalid job lookup %+v returned %+v, %v", args, job, err)
		}
	}
	const id = "fixture-job"
	mock.ExpectQuery("SELECT backendID,generationID,upperPHID,cursorPHID,status,pages FROM search_projection_rebuild").
		WithArgs(rebuildNamespace, id).
		WillReturnRows(sqlmock.NewRows([]string{"backendID", "generationID", "upperPHID", "cursorPHID", "status", "pages"}).
			AddRow("es", "blue", "PHID-TASK-end", "PHID-TASK-current", "running", 3))
	job, err := store.RebuildJob(t.Context(), rebuildNamespace, id)
	if err != nil || job == nil || job.JobID != id || job.Namespace != rebuildNamespace || job.CursorPHID != "PHID-TASK-current" || job.Pages != 3 || job.Status != "running" {
		t.Fatalf("job lookup returned %+v, %v", job, err)
	}
}
