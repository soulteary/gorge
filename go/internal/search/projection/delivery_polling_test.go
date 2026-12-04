package projection

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestDeliveryWorkerContinuesPollingAfterDatabaseFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, mock := rebuildTestStore(t)
		target := Target{BackendID: "es", GenerationID: "blue"}
		mock.ExpectBegin().WillReturnError(errors.New("temporarily unavailable"))
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT phid,revision,eventID,leaseEpoch,attempts FROM search_projection_delivery").
			WithArgs(rebuildNamespace, target.BackendID, target.GenerationID).WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		worker := &Worker{Store: store, Namespace: rebuildNamespace, Owner: rebuildOwner, Target: target}
		worker.Run(ctx)
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("delivery loop stopped before context cancellation: %v", ctx.Err())
		}
	})
}
