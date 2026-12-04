package cleanup

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

const (
	collectorStatusQuery = "SELECT collectorID,.*FROM gorge_gc_control WHERE collectorID="
	collectorLockQuery   = collectorStatusQuery + "\\? FOR UPDATE"
)

func cleanupStoreFixture(t *testing.T, role string) (*Store, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return &Store{DBs: map[string]*sql.DB{role: db}}, mock
}

func cleanupState(t *testing.T, p Policy, owner string) State {
	t.Helper()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(data)
	return State{ID: p.ID, Owner: owner, Epoch: 4, Fence: 8, Policy: string(data), Hash: hex.EncodeToString(hash[:]), Status: "idle"}
}

func cleanupRows(st State) *sqlmock.Rows {
	return sqlmock.NewRows(strings.Split(columns, ", ")).AddRow(
		st.ID, st.Owner, st.Epoch, st.Fence, st.Policy, st.Hash, st.LeaseOwner, st.LeaseExpires,
		st.NextRun, st.Cutoff, st.Deleted, st.LastSuccess, st.Status, st.Failures, st.LastError,
	)
}

func lockCleanupState(mock sqlmock.Sqlmock, st State) {
	mock.ExpectBegin()
	mock.ExpectQuery(collectorLockQuery).WithArgs(st.ID).WillReturnRows(cleanupRows(st))
}

func expectCleanupClock(mock sqlmock.Sqlmock, sec int64) {
	mock.ExpectQuery("SELECT UNIX_TIMESTAMP").WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(sec))
}

func TestCleanupStoreImportValidatesOwnershipUnderLock(t *testing.T) {
	p := policy("cache.general")
	for _, tc := range []struct{ owner, state, wantError string }{
		{"php", "idle", ""},
		{"paused", "idle", ""},
		{"gorge", "idle", "pause before policy import"},
		{"php", "policy_changing", "configuration change in progress"},
	} {
		t.Run(tc.owner+"/"+tc.state, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			st := cleanupState(t, p, tc.owner)
			st.Status = tc.state
			mock.ExpectBegin()
			mock.ExpectExec("INSERT IGNORE INTO gorge_gc_control").
				WithArgs(p.ID, st.Policy, st.Hash).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(collectorLockQuery).WithArgs(p.ID).WillReturnRows(cleanupRows(st))
			if tc.wantError == "" {
				mock.ExpectExec("UPDATE gorge_gc_control SET policyJSON=.*,ownerEpoch=ownerEpoch\\+1,fence=fence\\+1,leaseOwner='',leaseExpires=0").
					WithArgs(st.Policy, st.Hash, p.ID).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			err := store.Import(t.Context(), p)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("import = %v, want %q", err, tc.wantError)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCleanupStoreChangesOwnerOnlyAfterPauseAndPolicyValidation(t *testing.T) {
	for _, tc := range []struct {
		name, current, target, message string
		wrongHash                      bool
	}{
		{"pause", "gorge", "paused", "", false},
		{"hand to Gorge", "paused", "gorge", "", false},
		{"hand to PHP", "paused", "php", "", false},
		{"running", "php", "gorge", "pause and drain", false},
		{"invalid hash", "paused", "gorge", "policy hash mismatch", true},
		{"invalid owner", "paused", "unknown", "invalid owner", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := policy("cache.general")
			store, mock := cleanupStoreFixture(t, "cache")
			st := cleanupState(t, p, tc.current)
			if tc.wrongHash {
				st.Hash = "outdated"
			}
			if tc.target != "unknown" {
				lockCleanupState(mock, st)
				if tc.message != "" {
					mock.ExpectRollback()
				} else {
					mock.ExpectExec("UPDATE gorge_gc_control SET owner=.*,ownerEpoch=ownerEpoch\\+1,fence=fence\\+1").
						WithArgs(tc.target, tc.target, p.ID).WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectCommit()
				}
			}
			err := store.SetOwner(t.Context(), p.ID, tc.target)
			if tc.message != "" {
				if err == nil || !strings.Contains(err.Error(), tc.message) {
					t.Fatalf("set owner = %v, want %q", err, tc.message)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCleanupStoreClaimEnforcesLeaseTiming(t *testing.T) {
	const now = int64(100)
	for _, tc := range []struct {
		name, collector, owner string
		expires, next          int64
		force                  bool
		wantCutoff             int64
		wantError              error
	}{
		{"retention does not go negative", "cache.general", "gorge", 0, 0, false, 0, nil},
		{"forced pending expiry cleanup", "cache.general.ttl", "gorge", 0, 150, true, now, nil},
		{"ownership changed", "cache.general", "php", 0, 0, false, 0, ErrConflict},
		{"leased", "cache.general", "gorge", 120, 0, true, 0, ErrBusy},
		{"not due", "cache.general", "gorge", 0, 120, false, 0, ErrBusy},
		{"indefinite", "daemon.lock-log", "gorge", 0, 0, true, 0, ErrBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := policy(tc.collector)
			spec, err := Lookup(p.ID)
			if err != nil {
				t.Fatal(err)
			}
			store, mock := cleanupStoreFixture(t, spec.Role)
			st := cleanupState(t, p, tc.owner)
			st.LeaseExpires, st.NextRun = tc.expires, tc.next
			lockCleanupState(mock, st)
			expectCleanupClock(mock, now)
			if tc.wantError != nil {
				mock.ExpectRollback()
			} else {
				mock.ExpectExec("UPDATE gorge_gc_control SET leaseOwner=.*,fence=fence\\+1").
					WithArgs("runner-1", now+15, tc.wantCutoff, p.ID).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			got, err := store.Claim(t.Context(), p.ID, "runner-1", tc.force)
			if !errors.Is(err, tc.wantError) {
				t.Fatalf("claim = %+v, %v; want %v", got, err, tc.wantError)
			}
			if tc.wantError == nil {
				want := Lease{ID: p.ID, Owner: "runner-1", Epoch: 4, Fence: 9, Cutoff: tc.wantCutoff, Policy: p}
				if got != want {
					t.Fatalf("claim = %+v; want %+v", got, want)
				}
			}
		})
	}
}

func leasedCleanupState(t *testing.T) (State, Lease) {
	t.Helper()
	p := policy("cache.general")
	state := cleanupState(t, p, "gorge")
	state.LeaseOwner, state.LeaseExpires, state.Cutoff = "runner-1", 115, 5
	return state, Lease{ID: p.ID, Owner: "runner-1", Epoch: state.Epoch, Fence: state.Fence, Cutoff: state.Cutoff, Policy: p}
}

func TestCleanupStoreBatchChecksLeasePlanAndDatabaseBudget(t *testing.T) {
	const deletion = "DELETE FROM `cache_general` WHERE `cacheCreated` IS NOT NULL AND `cacheCreated` < \\? ORDER BY `cacheCreated`, `id` LIMIT \\?"
	for _, tc := range []struct {
		name, access string
		busy, stale  bool
		wantRows     int64
		wantError    error
	}{
		{"commit", "range", false, false, 3, nil},
		{"budget claimed by another collector", "", true, false, 0, ErrRateLimited},
		{"ownership changed", "", false, true, 0, ErrConflict},
		{"unsafe plan rolls back", "ALL", false, false, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			st, lease := leasedCleanupState(t)
			if tc.stale {
				st.Epoch++
			}
			lockCleanupState(mock, st)
			expectCleanupClock(mock, 100)
			if !tc.stale {
				mock.ExpectExec("INSERT IGNORE INTO gorge_gc_control.*__database_budget__").WillReturnResult(sqlmock.NewResult(0, 0))
				budget := 100000000
				if tc.busy {
					budget++
				}
				mock.ExpectQuery("SELECT cycleCutoff FROM gorge_gc_control.*__database_budget__.*FOR UPDATE").
					WillReturnRows(sqlmock.NewRows([]string{"cycleCutoff"}).AddRow(budget))
				mock.ExpectQuery("SELECT CAST").WillReturnRows(sqlmock.NewRows([]string{"clock"}).AddRow(100000000))
			}
			if tc.access != "" {
				key := ""
				if tc.access == "range" {
					key = "cache_created"
				}
				mock.ExpectQuery("EXPLAIN "+deletion).WithArgs(lease.Cutoff, 4).
					WillReturnRows(sqlmock.NewRows([]string{"id", "type", "key"}).AddRow(1, tc.access, key)).RowsWillBeClosed()
			}
			if tc.wantRows > 0 {
				mock.ExpectExec(deletion).WithArgs(lease.Cutoff, 4).WillReturnResult(sqlmock.NewResult(0, tc.wantRows))
				mock.ExpectExec("UPDATE gorge_gc_control SET deletedRows=deletedRows\\+").
					WithArgs(tc.wantRows, 115, 100, lease.ID).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("UPDATE gorge_gc_control SET cycleCutoff=CAST.*__database_budget__").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			got, err := store.Batch(t.Context(), lease, 4)
			if tc.access == "ALL" {
				if err == nil || !strings.Contains(err.Error(), "requires an indexed range plan") {
					t.Fatalf("batch should reject the table scan, got %v", err)
				}
			} else if !errors.Is(err, tc.wantError) {
				t.Fatalf("batch error = %v, want %v", err, tc.wantError)
			}
			if got != tc.wantRows {
				t.Fatalf("batch removed %d rows, want %d", got, tc.wantRows)
			}
		})
	}
}

func TestCleanupStoreFinishReleasesAndSchedules(t *testing.T) {
	for _, tc := range []struct {
		status, message string
		failures        int
		cause           error
		next            int64
		wantFailures    int
	}{
		{"exhausted", "", 4, nil, 14500, 0},
		{"budget_exhausted", "", 0, nil, 130, 0},
		{"retryable_failure", "batch failed; inspect service logs", 9, errors.New("internal query details"), 420, 10},
	} {
		t.Run(tc.status, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			st, lease := leasedCleanupState(t)
			st.Failures = tc.failures
			lockCleanupState(mock, st)
			expectCleanupClock(mock, 100)
			mock.ExpectExec("UPDATE gorge_gc_control SET leaseOwner='',leaseExpires=0,nextRun=").
				WithArgs(tc.next, tc.status, tc.wantFailures, tc.message, st.ID).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			if err := store.Finish(t.Context(), lease, tc.status, tc.cause); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCleanupStoreDryRunIsReadOnly(t *testing.T) {
	p := policy("cache.general")
	store, mock := cleanupStoreFixture(t, "cache")
	st := cleanupState(t, p, "gorge")
	mock.ExpectQuery(collectorStatusQuery).WithArgs(p.ID).WillReturnRows(cleanupRows(st))
	expectCleanupClock(mock, p.RetentionSeconds+30)
	mock.ExpectQuery("SELECT id FROM `cache_general` WHERE `cacheCreated` IS NOT NULL AND `cacheCreated` < \\? ORDER BY `cacheCreated`,id LIMIT").
		WithArgs(30, p.BatchRows).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7).AddRow(9)).RowsWillBeClosed()
	got, err := store.DryRun(t.Context(), st.ID)
	if want := []uint64{7, 9}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("dry run = %v, %v; want %v", got, err, want)
	}
}
