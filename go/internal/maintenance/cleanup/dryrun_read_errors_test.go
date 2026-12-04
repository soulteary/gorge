package cleanup

import (
	"errors"
	"slices"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestDryRunReportsReadFailuresAfterCandidates(t *testing.T) {
	const query = "SELECT id FROM `cache_general` WHERE"
	cause := errors.New("candidate stream interrupted")
	for _, tc := range []struct {
		name string
		rows *sqlmock.Rows
		want []uint64
	}{
		{"scan failure", sqlmock.NewRows([]string{"id"}).AddRow(7).AddRow("not an ID"), nil},
		{"stream interrupted", sqlmock.NewRows([]string{"id"}).AddRow(7).AddRow(9).RowError(1, cause), []uint64{7}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			p := policy("cache.general")
			mock.ExpectQuery(collectorStatusQuery).WithArgs(p.ID).WillReturnRows(cleanupRows(cleanupState(t, p, "gorge")))
			expectCleanupClock(mock, p.RetentionSeconds+30)
			mock.ExpectQuery(query).WithArgs(30, p.BatchRows).WillReturnRows(tc.rows).RowsWillBeClosed()
			if ids, err := store.DryRun(t.Context(), p.ID); !slices.Equal(ids, tc.want) || err == nil {
				t.Fatalf("unreadable dry run returned %v, %v", ids, err)
			}
		})
	}
}

func TestDryRunReturnNoCandidatesForIndefiniteRetention(t *testing.T) {
	store, mock := cleanupStoreFixture(t, "daemon")
	p := policy("daemon.lock-log")
	mock.ExpectQuery(collectorStatusQuery).WithArgs(p.ID).WillReturnRows(cleanupRows(cleanupState(t, p, "gorge")))
	if ids, err := store.DryRun(t.Context(), p.ID); ids == nil || len(ids) != 0 || err != nil {
		t.Fatalf("indefinite dry run returned %v, %v", ids, err)
	}
}
