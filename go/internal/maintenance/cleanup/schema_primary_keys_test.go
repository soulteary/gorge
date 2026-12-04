package cleanup

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCleanupSchemaRejectsUnsafeOrUnknownPrimaryKeys(t *testing.T) {
	lookupFailed := errors.New("schema inventory unavailable")
	for _, test := range []struct {
		name, table, key, want string
		lookupErr              error
	}{
		{"control key missing", "gorge_gc_control", "collectorID", "control table requires collectorID primary key", nil},
		{"control key lookup failed", "gorge_gc_control", "collectorID", "", lookupFailed},
		{"target key missing", "cache_general", "id", "cache_general requires id primary key", nil},
		{"target key lookup failed", "cache_general", "id", "", lookupFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			expectSchemaTables(mock)
			if test.key == "id" {
				schemaResult(mock, "COLUMN_NAME='collectorID'", []driver.Value{"gorge_gc_control"}, "count", 1)
			}
			q := mock.ExpectQuery("COLUMN_NAME='" + test.key + "'").WithArgs(test.table)
			if test.lookupErr != nil {
				q.WillReturnError(test.lookupErr)
			} else {
				q.WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
			}
			err := store.ValidateSchema(t.Context(), "cache.general")
			if err == nil || test.lookupErr != nil && !errors.Is(err, test.lookupErr) || test.want != "" && !strings.Contains(err.Error(), test.want) {
				t.Fatalf("schema validation = %v, want %v %q", err, test.lookupErr, test.want)
			}
		})
	}
}

func expectSchemaTables(mock sqlmock.Sqlmock) {
	schemaResult(mock, "SELECT @@global.read_only", nil, "read_only", 0)
	for _, table := range []string{"gorge_gc_control", "cache_general"} {
		schemaResult(mock, "SELECT ENGINE FROM information_schema.TABLES", []driver.Value{table}, "engine", "InnoDB")
	}
}

func TestCleanupBatchRejectsChangedPolicyEvenWithSameLease(t *testing.T) {
	store, mock := cleanupStoreFixture(t, "cache")
	state, lease := leasedCleanupState(t)
	updated := lease.Policy
	updated.Revision = "fixture-v2"
	replaced := cleanupState(t, updated, state.Owner)
	state.Policy, state.Hash = replaced.Policy, replaced.Hash
	lockCleanupState(mock, state)
	expectCleanupClock(mock, 100)
	mock.ExpectRollback()
	deleted, err := store.Batch(t.Context(), lease, 4)
	if deleted != 0 || !errors.Is(err, ErrConflict) {
		t.Fatalf("batch with old policy = %d, %v; want nothing deleted and a conflict", deleted, err)
	}
}
