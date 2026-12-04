package projection

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestDeliveryStatisticsDoNotExposePartialSnapshotOnDatabaseFailure(t *testing.T) {
	failure := errors.New("projection metrics store unavailable")
	for _, stage := range []string{"begin", "clock", "target", "commit"} {
		t.Run(stage, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			target := Target{BackendID: "es", GenerationID: "blue"}
			expectFailedDeliveryStats(mock, target, stage, failure)
			if stats, err := store.DeliveryStats(t.Context(), rebuildNamespace, []Target{target}); stats != nil || !errors.Is(err, failure) {
				t.Fatalf("snapshot = %+v, %v, want %v", stats, err, failure)
			}
		})
	}
}

func expectFailedDeliveryStats(mock sqlmock.Sqlmock, target Target, stage string, failure error) {
	begin := mock.ExpectBegin()
	if stage == "begin" {
		begin.WillReturnError(failure)
		return
	}
	clock := mock.ExpectQuery("SELECT UNIX_TIMESTAMP")
	if stage == "clock" {
		clock.WillReturnError(failure)
		mock.ExpectRollback()
		return
	}
	clock.WillReturnRows(sqlmock.NewRows([]string{"observed"}).AddRow(100))
	targetQuery := mock.ExpectQuery("SELECT COALESCE.*FROM search_projection_delivery").WithArgs(100, rebuildNamespace, target.BackendID, target.GenerationID)
	if stage == "target" {
		targetQuery.WillReturnError(failure)
		mock.ExpectRollback()
		return
	}
	targetQuery.WillReturnRows(sqlmock.NewRows([]string{"pending", "running", "applied", "superseded", "retrying", "expired", "unknownAge", "oldest"}).
		AddRow(1, 0, 0, 0, 0, 0, 0, 90))
	mock.ExpectCommit().WillReturnError(failure)
}
