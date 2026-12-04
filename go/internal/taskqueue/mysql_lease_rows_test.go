package taskqueue

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestMySQLLeaseRollsBackUnleasedCandidatesWhenRowsAreInterrupted(t *testing.T) {
	store, mock := queueSQLFixture(t)
	interrupted := errors.New("reading unleased candidate rows was interrupted")
	mock.ExpectBegin()
	mock.ExpectQuery("WHERE leaseOwner IS NULL AND leaseExpires IS NULL").WithArgs(2).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(21).AddRow(22).RowError(1, interrupted)).RowsWillBeClosed()
	mock.ExpectRollback()
	got, err := store.Lease(t.Context(), 2, "node", nil)
	if len(got) != 0 || !errors.Is(err, interrupted) {
		t.Fatalf("lease returned %v and %v, want no leases and row error", got, err)
	}
}

func TestMySQLLeaseRollsBackUnleasedUpdateWhenExpiredCandidateCannotBeScanned(t *testing.T) {
	store, mock := queueSQLFixture(t)
	mock.ExpectBegin()
	mock.ExpectQuery("WHERE leaseOwner IS NULL AND leaseExpires IS NULL").WithArgs(2).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(21)).RowsWillBeClosed()
	mock.ExpectExec("UPDATE worker_activetask SET leaseOwner.*WHERE leaseOwner IS NULL AND leaseExpires IS NULL").
		WithArgs("node", sqlmock.AnyArg(), 21).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("WHERE leaseExpires <").WithArgs(sqlmock.AnyArg(), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(nil)).RowsWillBeClosed()
	mock.ExpectRollback()
	got, err := store.Lease(t.Context(), 2, "node", nil)
	if len(got) != 0 || err == nil || !strings.Contains(err.Error(), "scan expired") {
		t.Fatalf("lease returned %v and %v, want rollback and expired row error", got, err)
	}
}

type retryEpoch struct{ extra int64 }

func (m retryEpoch) Match(value driver.Value) bool {
	epoch, ok := value.(int64)
	expected := time.Now().Unix() + m.extra
	return ok && epoch >= expected-5 && epoch <= expected+5
}

func TestMySQLTaskFailurePreservesRetryDelayAndDatabaseError(t *testing.T) {
	unavailable := errors.New("worker table unavailable")
	custom := 125
	for _, tc := range []struct {
		name           string
		wait           *int
		scheduledAfter int64
		want           error
	}{
		{"default", nil, 30, nil},
		{"explicit", &custom, int64(custom), nil},
		{"database refused", nil, 30, unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := queueSQLFixture(t)
			update := mock.ExpectExec("UPDATE worker_activetask SET failureCount = failureCount").
				WithArgs(queueRecentEpoch{}, retryEpoch{extra: tc.scheduledAfter}, queueRecentEpoch{}, 17)
			if tc.want != nil {
				update.WillReturnError(tc.want)
			} else {
				update.WillReturnResult(sqlmock.NewResult(0, 1))
			}
			if err := store.Fail(t.Context(), &contracts.FailRequest{TaskID: 17, RetryWait: tc.wait}); !errors.Is(err, tc.want) {
				t.Fatalf("fail task = %v, want %v", err, tc.want)
			}
		})
	}
}
