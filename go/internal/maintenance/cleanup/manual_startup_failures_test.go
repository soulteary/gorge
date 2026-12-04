package cleanup

import (
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestCleanupRunOnceRejectsReadOnlySchemaBeforeClaim(t *testing.T) {
	store, mock := cleanupStoreFixture(t, "cache")
	schemaResult(mock, "SELECT @@global.read_only", nil, "read_only", 1)
	deleted, err := store.RunOnce(t.Context(), "cache.general")
	if deleted != 0 || err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("read-only run deleted %d and returned %v", deleted, err)
	}
}

func TestCleanupRunOncePreservesClaimConflict(t *testing.T) {
	store, mock := cleanupStoreFixture(t, "cache")
	p := policy("cache.general")
	expectCleanupSchema(mock, true, 1, "bigint")
	mock.ExpectQuery("EXPLAIN DELETE FROM `cache_general`").WithArgs(sqlmock.AnyArg(), 100).
		WillReturnRows(sqlmock.NewRows([]string{"type", "key"}).AddRow("range", "cache_created"))
	lockCleanupState(mock, cleanupState(t, p, "php"))
	expectCleanupClock(mock, 3000000)
	mock.ExpectRollback()
	deleted, err := store.RunOnce(t.Context(), p.ID)
	if deleted != 0 || !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting run deleted %d and returned %v", deleted, err)
	}
}
