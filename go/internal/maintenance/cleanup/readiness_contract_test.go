package cleanup

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func expectMeterCleanupSchema(mock sqlmock.Sqlmock) {
	schemaResult(mock, "SELECT @@global.read_only", nil, "read_only", 0)
	for _, table := range []string{"gorge_gc_control", "multimeter_event"} {
		schemaResult(mock, "SELECT ENGINE FROM information_schema.TABLES", []driver.Value{table}, "ENGINE", "InnoDB")
	}
	schemaResult(mock, "SELECT COUNT.*COLUMN_NAME='collectorID'", []driver.Value{"gorge_gc_control"}, "count", 1)
	schemaResult(mock, "SELECT COUNT.*COLUMN_NAME='id'", []driver.Value{"multimeter_event"}, "count", 1)
	schemaResult(mock, "SELECT COUNT.*COLUMN_NAME='IS_VISIBLE'", nil, "count", 0)
	schemaResult(mock, "SELECT COUNT.*SUB_PART IS NULL$", []driver.Value{"multimeter_event", "epoch"}, "count", 1)
	schemaResult(mock, "SELECT DATA_TYPE", []driver.Value{"multimeter_event", "epoch"}, "DATA_TYPE", "bigint")
	mock.ExpectQuery("EXPLAIN DELETE FROM `multimeter_event`").WithArgs(sqlmock.AnyArg(), 100).
		WillReturnRows(sqlmock.NewRows([]string{"key", "type"}).AddRow("epoch_idx", "range")).RowsWillBeClosed()
}

func TestCleanupReadinessValidatesScopeAndPersistedPolicy(t *testing.T) {
	unavailable := errors.New("could not read owner")
	for _, tc := range []struct {
		name, owner, want     string
		failStatus, wrongHash bool
	}{
		{name: "gorge owner", owner: "gorge"},
		{name: "paused owner", owner: "paused"},
		{name: "unknown owner", owner: "other", want: "invalid cleanup owner"},
		{name: "policy hash mismatch", owner: "php", wrongHash: true, want: "policy hash mismatch"},
		{name: "status unavailable", owner: "php", failStatus: true, want: unavailable.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "multimeter")
			expectMeterCleanupSchema(mock)
			st := cleanupState(t, policy("multimeter.events"), tc.owner)
			if tc.wrongHash {
				st.Hash = strings.Repeat("0", 64)
			}
			status := mock.ExpectQuery("SELECT collectorID.*FROM gorge_gc_control WHERE collectorID=").WithArgs(st.ID)
			if tc.failStatus {
				status.WillReturnError(unavailable)
			} else {
				status.WillReturnRows(cleanupRows(st))
			}
			err := store.Ready(t.Context())
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("readiness = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCleanupReadinessRequiresDatabaseAndUsableSchema(t *testing.T) {
	if err := (&Store{}).Ready(t.Context()); err == nil || !strings.Contains(err.Error(), "no databases configured") {
		t.Fatalf("empty readiness = %v", err)
	}
	store, mock := cleanupStoreFixture(t, "multimeter")
	unavailable := errors.New("could not read database mode")
	mock.ExpectQuery("SELECT @@global.read_only").WillReturnError(unavailable)
	if err := store.Ready(t.Context()); !errors.Is(err, unavailable) {
		t.Fatalf("unavailable schema readiness = %v", err)
	}
}
