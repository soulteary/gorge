package projection

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestEventStatusReportsAcceptedRevisionAndDeliveryAge(t *testing.T) {
	store, mock := rebuildTestStore(t)
	started := goldenEvent(t)
	blue, green := Target{"es", "blue"}, Target{"es", "green"}
	const now = 120
	receipt := Receipt{EventID: started.EventID, PHID: started.PHID, Revision: started.Revision, Status: "accepted", Targets: []Target{blue, green}}
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT response FROM search_projection_inbox").WithArgs(started.Namespace, started.EventID).
		WillReturnRows(sqlmock.NewRows([]string{"response"}).AddRow(raw))
	mock.ExpectQuery("SELECT UNIX_TIMESTAMP").WillReturnRows(sqlmock.NewRows([]string{"observed"}).AddRow(now))
	mock.ExpectQuery("SELECT revision FROM search_projection_head").WithArgs(started.Namespace, started.PHID).
		WillReturnRows(sqlmock.NewRows([]string{"revision"}).AddRow("43"))
	columns := []string{"status", "attempts", "leaseExpires", "nextAttempt", "createdEpoch", "appliedEpoch", "lastError"}
	mock.ExpectQuery("SELECT status,attempts,leaseExpires").WithArgs(started.Namespace, blue.BackendID, blue.GenerationID, started.PHID, started.Revision).
		WillReturnRows(sqlmock.NewRows(columns).AddRow("running", 2, now, 0, 20, nil, "backend internal details"))
	mock.ExpectQuery("SELECT status,attempts,leaseExpires").WithArgs(started.Namespace, green.BackendID, green.GenerationID, started.PHID, started.Revision).
		WillReturnRows(sqlmock.NewRows(columns).AddRow("applied", 1, 0, 0, 20, 110, ""))
	mock.ExpectCommit()
	status, err := store.EventStatus(t.Context(), started.Namespace, started.EventID)
	if err != nil {
		t.Fatal(err)
	}
	checkObservedEvent(t, status, now)
	first, second := status.Deliveries[0], status.Deliveries[1]
	if first.Target != blue || !first.LeaseExpired || first.Attempts != 2 || first.AppliedEpoch != nil || first.LastError != "backend_delivery_failed" {
		t.Fatalf("running delivery = %+v", first)
	}
	if second.Target != green || second.LeaseExpired || second.AppliedEpoch == nil || *second.AppliedEpoch != 110 || second.LastError != "" {
		t.Fatalf("applied delivery = %+v", second)
	}
}

func checkObservedEvent(t *testing.T, status *EventStatus, now int64) {
	t.Helper()
	if status.LatestRevision != "43" || status.Receipt.Revision != "42" || status.ObservedEpoch != now || len(status.Deliveries) != 2 {
		t.Fatalf("event status = %+v", status)
	}
}

func TestEventStatusRefusesMissingOrInconsistentReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
		missing         bool
	}{
		{"missing", "", "", true},
		{"invalid JSON", "{", "invalid stored receipt", false},
		{"other event", `{"eventID":"search/other"}`, "receipt identity mismatch", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			const id = "search/expected"
			mock.ExpectBegin()
			row := mock.ExpectQuery("SELECT response FROM search_projection_inbox").WithArgs(rebuildNamespace, id)
			if tc.missing {
				row.WillReturnError(sql.ErrNoRows)
			} else {
				row.WillReturnRows(sqlmock.NewRows([]string{"response"}).AddRow(tc.raw))
			}
			mock.ExpectRollback()
			got, err := store.EventStatus(t.Context(), rebuildNamespace, id)
			if got != nil || (tc.missing && !errors.Is(err, sql.ErrNoRows)) || (!tc.missing && (err == nil || err.Error() != tc.want)) {
				t.Fatalf("event status = %+v, %v", got, err)
			}
		})
	}
}

func TestDeliveryStatisticsKeepUnknownAgesSeparate(t *testing.T) {
	store, mock := rebuildTestStore(t)
	blue, green := Target{"es", "blue"}, Target{"es", "green"}
	const now = 120
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT UNIX_TIMESTAMP").WillReturnRows(sqlmock.NewRows([]string{"observed"}).AddRow(now))
	columns := []string{"pending", "running", "applied", "superseded", "retrying", "expired", "unknownAge", "oldest"}
	mock.ExpectQuery("SELECT COALESCE.*FROM search_projection_delivery").WithArgs(now, rebuildNamespace, blue.BackendID, blue.GenerationID).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(2, 1, 10, 5, 1, 1, 1, 23))
	mock.ExpectQuery("SELECT COALESCE.*FROM search_projection_delivery").WithArgs(now, rebuildNamespace, green.BackendID, green.GenerationID).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(0, 0, 11, 1, 0, 0, 0, nil))
	mock.ExpectCommit()
	stats, err := store.DeliveryStats(t.Context(), rebuildNamespace, []Target{blue, green})
	if err != nil {
		t.Fatal(err)
	}
	if stats.ObservedEpoch != now || len(stats.Targets) != 2 {
		t.Fatalf("stats = %+v", stats)
	}
	first, second := stats.Targets[0], stats.Targets[1]
	if first.Target != blue || first.OldestPendingEpoch == nil || *first.OldestPendingEpoch != 23 || first.Pending != 2 || first.Retrying != 1 || first.ExpiredRunning != 1 || first.UnknownPendingAge != 1 {
		t.Fatalf("active destination = %+v", first)
	}
	if second.Target != green || second.OldestPendingEpoch != nil || second.Applied != 11 {
		t.Fatalf("idle destination = %+v", second)
	}
}
