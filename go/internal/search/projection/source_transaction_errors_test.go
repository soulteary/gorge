package projection

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestSourceShardDoesNotCallProviderWhenCatalogOrClaimCannotBeRead(t *testing.T) {
	cause := errors.New("control database unavailable")
	target := Target{BackendID: "es", GenerationID: "blue"}
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, sqlmock.Sqlmock)
	}{
		{"begin unavailable", func(_ *testing.T, mock sqlmock.Sqlmock) {
			mock.ExpectBegin().WillReturnError(cause)
		}},
		{"parent unavailable", func(_ *testing.T, mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT backendID,generationID,catalog").WillReturnError(cause)
			mock.ExpectRollback()
		}},
		{"lease update unavailable", func(t *testing.T, mock sqlmock.Sqlmock) {
			mock.ExpectBegin()
			expectSourceLease(mock, encodeScanFixture(t, scanCatalog()), target, "0")
			mock.ExpectExec("UPDATE search_projection_source_shard SET leaseOwner=").WillReturnError(cause)
			mock.ExpectRollback()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			tc.setup(t, mock)
			provider := &scanFixture{}
			err := store.StepSourceShard(t.Context(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider)
			if !errors.Is(err, cause) || provider.calls != 0 {
				t.Fatalf("source shard returned %v with %d provider calls", err, provider.calls)
			}
		})
	}
}

func TestSourceShardReleasesLeaseWhenProgressTransactionCannotStart(t *testing.T) {
	store, mock := rebuildTestStore(t)
	cause := errors.New("progress connection lost")
	claimFixture(t, mock, Target{BackendID: "es", GenerationID: "blue"}, 1)
	mock.ExpectBegin().WillReturnError(cause)
	expectSourceRetry(mock)
	provider := &scanFixture{page: sourceAbsencePage()}
	err := store.StepSourceShard(context.Background(), rebuildNamespace, sourceTestJob, sourceTestClass, rebuildOwner, provider)
	if !errors.Is(err, cause) || provider.calls != 1 {
		t.Fatalf("source shard returned %v with %d provider calls", err, provider.calls)
	}
}
