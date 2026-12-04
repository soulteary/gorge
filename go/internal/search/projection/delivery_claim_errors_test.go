package projection

import (
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestProjectionClaimRejectsInvalidLeaseBeforeReadingQueue(t *testing.T) {
	store := &MySQLStore{}
	for _, tc := range []struct {
		ns, owner string
		target    Target
		ttl       time.Duration
	}{
		{rebuildNamespace, rebuildOwner, Target{"es", "blue"}, time.Millisecond},
		{"invalid namespace", rebuildOwner, Target{"es", "blue"}, time.Second},
		{rebuildNamespace, rebuildOwner, Target{}, time.Second},
		{rebuildNamespace, "invalid owner", Target{"es", "blue"}, time.Second},
	} {
		if got, err := store.Claim(t.Context(), tc.ns, tc.target, tc.owner, tc.ttl); got != nil || err == nil {
			t.Fatalf("invalid delivery claim returned %+v, %v", got, err)
		}
	}
}

func TestProjectionClaimReturnsWriteAndCommitErrorsWithoutLease(t *testing.T) {
	failure := errors.New("delivery lease unavailable")
	target := Target{"es", "blue"}
	for _, failedUpdate := range []bool{true, false} {
		store, mock := rebuildTestStore(t)
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT phid,revision,eventID,leaseEpoch,attempts FROM search_projection_delivery").
			WithArgs(rebuildNamespace, "es", "blue").
			WillReturnRows(sqlmock.NewRows([]string{"phid", "revision", "eventID", "leaseEpoch", "attempts"}).
				AddRow("PHID-TASK-a", 1, "search/one", 3, 1))
		update := mock.ExpectExec("UPDATE search_projection_delivery SET status='running'").
			WithArgs(rebuildOwner, 30, rebuildNamespace, "es", "blue", "PHID-TASK-a", 1)
		if failedUpdate {
			update.WillReturnError(failure)
			mock.ExpectRollback()
		} else {
			update.WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit().WillReturnError(failure)
		}
		if got, err := store.Claim(t.Context(), rebuildNamespace, target, rebuildOwner, 30*time.Second); got != nil || !errors.Is(err, failure) {
			t.Fatalf("failed claim returned %+v, %v", got, err)
		}
	}
}
