package projection

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

const (
	rebuildNamespace = "default"
	rebuildJobID     = "job"
	rebuildOwner     = "worker"
	rebuildCursor    = "PHID-TASK-a"
	rebuildUpper     = "PHID-TASK-z"
)

func rebuildTestStore(t *testing.T) (*MySQLStore, sqlmock.Sqlmock) {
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
	return &MySQLStore{DB: db}, mock
}

func expectRebuildRow(mock sqlmock.Sqlmock, target Target, state string) {
	mock.ExpectQuery("SELECT backendID,generationID,upperPHID,cursorPHID,status,pages FROM search_projection_rebuild").
		WithArgs(rebuildNamespace, rebuildJobID).
		WillReturnRows(sqlmock.NewRows([]string{"backendID", "generationID", "upperPHID", "cursorPHID", "status", "pages"}).
			AddRow(target.BackendID, target.GenerationID, rebuildUpper, rebuildCursor, state, 2))
}

func TestRebuildStoreBindsJobToImmutableTarget(t *testing.T) {
	target := Target{BackendID: "es", GenerationID: "blue"}
	for _, tc := range []struct {
		name string
		gen  string
		err  error
	}{
		{"created", "blue", nil},
		{"job ID already belongs to another generation", "green", ErrRebuildConflict},
		{"target is unavailable", "", sql.ErrNoRows},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			mock.ExpectBegin()
			binding := mock.ExpectQuery("SELECT configHash FROM search_projection_target").WithArgs(rebuildNamespace, target.BackendID, target.GenerationID)
			if tc.gen == "" {
				binding.WillReturnError(sql.ErrNoRows)
			} else {
				binding.WillReturnRows(sqlmock.NewRows([]string{"configHash"}).AddRow("bound"))
				mock.ExpectExec("INSERT INTO search_projection_rebuild.*COALESCE.*MAX.*phid").
					WithArgs(rebuildNamespace, rebuildJobID, target.BackendID, target.GenerationID, rebuildNamespace).
					WillReturnResult(sqlmock.NewResult(0, 1))
				expectRebuildRow(mock, Target{BackendID: "es", GenerationID: tc.gen}, "scanning")
			}
			if tc.err == nil {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			job, err := store.CreateRebuild(t.Context(), rebuildNamespace, rebuildJobID, target)
			if !errors.Is(err, tc.err) {
				t.Fatalf("create error = %v, want %v", err, tc.err)
			}
			if tc.err == nil {
				checkRebuildJob(t, job, target)
			}
		})
	}
}

func checkRebuildJob(t *testing.T, job *RebuildJob, target Target) {
	t.Helper()
	if job == nil || job.Target != target || job.JobID != rebuildJobID || job.UpperPHID != rebuildUpper || job.CursorPHID != rebuildCursor || job.SourceCoverageVerified {
		t.Fatalf("job = %+v", job)
	}
}

func TestRebuildStoreRecordsTransportChecksWithoutGrantingActivation(t *testing.T) {
	target := Target{BackendID: "es", GenerationID: "blue"}
	for _, tc := range []struct {
		state     string
		unapplied int
		caughtUp  bool
	}{
		{"scanning", 0, false},
		{"awaiting-delivery", 2, false},
		{"awaiting-delivery", 0, true},
	} {
		t.Run(tc.state, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			mock.ExpectBegin()
			expectRebuildRow(mock, target, tc.state)
			mock.ExpectQuery("SELECT COUNT.*FROM search_projection_head").WithArgs(target.BackendID, target.GenerationID, rebuildNamespace).
				WillReturnRows(sqlmock.NewRows([]string{"known", "unapplied"}).AddRow(6, tc.unapplied))
			mock.ExpectQuery("SELECT UNIX_TIMESTAMP").WillReturnRows(sqlmock.NewRows([]string{"epoch"}).AddRow(1234))
			mock.ExpectExec("INSERT INTO search_projection_rebuild_check").
				WithArgs(rebuildNamespace, rebuildJobID, 6, tc.unapplied, tc.caughtUp, 1234).WillReturnResult(sqlmock.NewResult(9, 1))
			mock.ExpectCommit()
			got, err := store.CheckRebuild(t.Context(), rebuildNamespace, rebuildJobID)
			if err != nil {
				t.Fatal(err)
			}
			checkRebuildJob(t, got.Job, target)
			if got.KnownHeads != 6 || got.UnappliedHeads != uint64(tc.unapplied) || got.TransportCaughtUp != tc.caughtUp || got.ActivationAllowed || got.CheckID != 9 || got.ObservedEpoch != 1234 {
				t.Fatalf("transport verification = %+v", got)
			}
		})
	}
}

func expectRebuildLease(mock sqlmock.Sqlmock, affected int64, state string) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT jobID FROM search_projection_rebuild.*FOR UPDATE").
		WithArgs(rebuildNamespace, rebuildJobID).WillReturnRows(sqlmock.NewRows([]string{"jobID"}).AddRow(rebuildJobID))
	mock.ExpectExec("UPDATE search_projection_rebuild SET leaseOwner=.*leaseEpoch=leaseEpoch").
		WithArgs(rebuildOwner, rebuildNamespace, rebuildJobID).WillReturnResult(sqlmock.NewResult(0, affected))
	if affected == 0 {
		mock.ExpectRollback()
		return
	}
	mock.ExpectQuery("SELECT leaseEpoch FROM search_projection_rebuild").WithArgs(rebuildNamespace, rebuildJobID).
		WillReturnRows(sqlmock.NewRows([]string{"leaseEpoch"}).AddRow(3))
	expectRebuildRow(mock, Target{BackendID: "es", GenerationID: "blue"}, state)
	mock.ExpectCommit()
}

func expectRebuildRelease(mock sqlmock.Sqlmock) {
	mock.ExpectExec("UPDATE search_projection_rebuild SET leaseOwner='',leaseExpires=0,nextAttempt=").
		WithArgs(rebuildNamespace, rebuildJobID, rebuildOwner, 3).WillReturnResult(sqlmock.NewResult(0, 1))
}

func TestRebuildStoreCompletesOrRetriesFencedPage(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		lease, page int64
		want        error
	}{
		{"already leased", "scanning", 0, 0, sql.ErrNoRows},
		{"empty scan completes", "scanning", 1, 1, nil},
		{"missing receipts are checked", "awaiting-delivery", 1, 1, nil},
		{"expired fence releases for retry", "scanning", 1, 0, ErrLeaseLost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			expectRebuildLease(mock, tc.lease, tc.state)
			if tc.lease > 0 {
				expectRebuildPage(mock, tc.state, sqlmock.NewRows([]string{"phid", "envelope"}))
				mock.ExpectExec("UPDATE search_projection_rebuild SET cursorPHID=.*leaseEpoch=.*leaseExpires>UNIX_TIMESTAMP").
					WithArgs(rebuildCursor, "awaiting-delivery", 60, rebuildNamespace, rebuildJobID, rebuildOwner, 3).
					WillReturnResult(sqlmock.NewResult(0, tc.page))
				if tc.want != nil {
					expectRebuildRelease(mock)
				}
			}
			if err := store.StepRebuild(t.Context(), rebuildNamespace, rebuildJobID, rebuildOwner); !errors.Is(err, tc.want) {
				t.Fatalf("step = %v, want %v", err, tc.want)
			}
		})
	}
}

func expectRebuildPage(mock sqlmock.Sqlmock, state string, rows *sqlmock.Rows) {
	if state == "scanning" {
		mock.ExpectQuery("SELECT phid,envelope FROM search_projection_head.*ORDER BY phid LIMIT 32").
			WithArgs(rebuildNamespace, rebuildCursor, rebuildUpper).WillReturnRows(rows).RowsWillBeClosed()
		return
	}
	mock.ExpectQuery("SELECT h.phid,h.envelope FROM search_projection_head.*d.phid IS NULL").
		WithArgs("es", "blue", rebuildNamespace).WillReturnRows(rows).RowsWillBeClosed()
}

func TestRebuildStoreRejectsUnreadableOrUnrelatedHeads(t *testing.T) {
	raw, err := json.Marshal(goldenEvent(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, envelope, want string
	}{
		{"unrelated head", string(raw), "identity mismatch"},
		{"unreadable head", "{", "unexpected end of JSON input"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			expectRebuildLease(mock, 1, "scanning")
			expectRebuildPage(mock, "scanning", sqlmock.NewRows([]string{"phid", "envelope"}).AddRow("PHID-TASK-unrelated", tc.envelope))
			expectRebuildRelease(mock)
			if err := store.StepRebuild(t.Context(), rebuildNamespace, rebuildJobID, rebuildOwner); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("step = %v, want %q", err, tc.want)
			}
		})
	}
}
