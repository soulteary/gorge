package cleanup

import (
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

type serialCleanupClaim struct {
	leased        State
	batch, finish *sqlmock.Rows
}

func (c *serialCleanupClaim) Match(value driver.Value) bool {
	owner, ok := value.(string)
	if !ok {
		return false
	}
	decoded, err := hex.DecodeString(owner)
	if err != nil || len(decoded) != 16 {
		return false
	}
	c.leased.LeaseOwner = owner
	for _, rows := range []*sqlmock.Rows{c.batch, c.finish} {
		rows.AddRow(c.leased.ID, c.leased.Owner, c.leased.Epoch, c.leased.Fence, c.leased.Policy, c.leased.Hash,
			c.leased.LeaseOwner, c.leased.LeaseExpires, c.leased.NextRun, c.leased.Cutoff, c.leased.Deleted,
			c.leased.LastSuccess, c.leased.Status, c.leased.Failures, c.leased.LastError)
	}
	return true
}

func expectSerialCleanupClaim(mock sqlmock.Sqlmock, st State, now, cutoff int64) *serialCleanupClaim {
	fields := strings.Split(columns, ", ")
	claim := &serialCleanupClaim{leased: st, batch: sqlmock.NewRows(fields), finish: sqlmock.NewRows(fields)}
	claim.leased.Fence++
	claim.leased.Cutoff, claim.leased.LeaseExpires = cutoff, now+15
	lockCleanupState(mock, st)
	expectCleanupClock(mock, now)
	mock.ExpectExec("UPDATE gorge_gc_control SET leaseOwner=.*fence=fence\\+1").
		WithArgs(claim, now+15, cutoff, st.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	return claim
}

func TestCleanupSchedulerRecordsOutcomeWithinRowBudget(t *testing.T) {
	batchFailure := errors.New("batch write failed")
	for _, tc := range []struct {
		name, state  string
		count, delay int64
		batchErr     error
	}{
		{"short batch", "exhausted", 1, 14400, nil},
		{"full row budget", "budget_exhausted", 2, 30, nil},
		{"failed deletion", "retryable_failure", 0, 10, batchFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := cleanupStoreFixture(t, "cache")
			p := policy("cache.general")
			p.BatchRows, p.RunRows = 4, 2
			const now = int64(3000000)
			cutoff := now - p.RetentionSeconds
			expectCleanupSchema(mock, true, 1, "bigint")
			mock.ExpectQuery("EXPLAIN DELETE FROM `cache_general`").WithArgs(sqlmock.AnyArg(), 100).
				WillReturnRows(sqlmock.NewRows([]string{"type", "key"}).AddRow("range", "cache_created"))
			claim := expectSerialCleanupClaim(mock, cleanupState(t, p, "gorge"), now, cutoff)
			mock.ExpectBegin()
			mock.ExpectQuery(collectorLockQuery).WithArgs(p.ID).WillReturnRows(claim.batch)
			expectCleanupClock(mock, now)
			mock.ExpectExec("INSERT IGNORE INTO gorge_gc_control.*__database_budget__").WillReturnResult(sqlmock.NewResult(0, 0))
			schemaResult(mock, "SELECT cycleCutoff.*__database_budget__", nil, "cycleCutoff", 0)
			schemaResult(mock, "SELECT CAST", nil, "clock", now*1000000)
			mock.ExpectQuery("EXPLAIN DELETE FROM `cache_general`").WithArgs(cutoff, 2).
				WillReturnRows(sqlmock.NewRows([]string{"type", "key"}).AddRow("range", "cache_created"))
			deletion := mock.ExpectExec("DELETE FROM `cache_general`").WithArgs(cutoff, 2)
			failures, diagnostic := 0, ""
			if tc.batchErr != nil {
				deletion.WillReturnError(tc.batchErr)
				mock.ExpectRollback()
				failures, diagnostic = 1, "batch failed; inspect service logs"
			} else {
				deletion.WillReturnResult(sqlmock.NewResult(0, tc.count))
				mock.ExpectExec("UPDATE gorge_gc_control SET deletedRows=deletedRows\\+").WithArgs(tc.count, now+15, now, p.ID).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("UPDATE gorge_gc_control SET cycleCutoff=CAST.*__database_budget__").WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			mock.ExpectBegin()
			mock.ExpectQuery(collectorLockQuery).WithArgs(p.ID).WillReturnRows(claim.finish)
			expectCleanupClock(mock, now)
			mock.ExpectExec("UPDATE gorge_gc_control SET leaseOwner='',leaseExpires=0,nextRun=").
				WithArgs(now+tc.delay, tc.state, failures, diagnostic, p.ID).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			count, err := store.RunOnce(t.Context(), p.ID)
			if count != tc.count || !errors.Is(err, tc.batchErr) {
				t.Fatalf("cleanup run = %d, %v; want %d, %v", count, err, tc.count, tc.batchErr)
			}
		})
	}
}
