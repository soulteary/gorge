package projection

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSourceScanDispatchScopesWorkAndRetriesQueryFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, mock := rebuildTestStore(t)
		targets := []Target{{BackendID: "es", GenerationID: "blue"}, {BackendID: "es", GenerationID: "green"}}
		query := "SELECT s.jobID,s.className.*j.backendID=.*OR.*j.backendID="
		mock.ExpectQuery(query).WithArgs(rebuildNamespace, "es", "blue", "es", "green").
			WillReturnError(errors.New("source scan query unavailable"))
		mock.ExpectQuery(query).WithArgs(rebuildNamespace, "es", "blue", "es", "green").
			WillReturnRows(sqlmock.NewRows([]string{"jobID", "className"}).AddRow(sourceTestJob, sourceTestClass))
		claimFixture(t, mock, targets[0], 0)
		mock.ExpectQuery(query).WithArgs(rebuildNamespace, "es", "blue", "es", "green").WillReturnError(sql.ErrNoRows)

		ctx, cancel := context.WithCancel(t.Context())
		provider := &scanFixture{}
		done := make(chan struct{})
		go func() {
			defer close(done)
			store.RunSourceScans(ctx, rebuildNamespace, rebuildOwner, targets, provider)
		}()
		synctest.Wait()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		cancel()
		<-done
		if provider.calls != 0 {
			t.Fatalf("unclaimed shard reached the provider %d times", provider.calls)
		}
	})
}

func TestSourceScanDispatchRejectsMissingTargetBeforeQuerying(t *testing.T) {
	(&MySQLStore{}).RunSourceScans(t.Context(), rebuildNamespace, rebuildOwner, nil, &scanFixture{})
}
