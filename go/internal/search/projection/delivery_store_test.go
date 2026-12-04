package projection

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

type deliveryWriterFunc func(context.Context, *contracts.SearchProjection, Target) (string, error)

func (f deliveryWriterFunc) ApplyProjection(ctx context.Context, event *contracts.SearchProjection, target Target) (string, error) {
	return f(ctx, event, target)
}

type deliveryFixture struct {
	target Target
	event  *contracts.SearchProjection
}

func newDeliveryFixture(t *testing.T) deliveryFixture {
	t.Helper()
	return deliveryFixture{target: Target{"es", "blue"}, event: goldenEvent(t)}
}

func (f deliveryFixture) expectClaim(mock sqlmock.Sqlmock, attempts, revision int64) {
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT phid,revision,eventID,leaseEpoch,attempts").
		WithArgs(f.event.Namespace, f.target.BackendID, f.target.GenerationID).
		WillReturnRows(sqlmock.NewRows([]string{"phid", "revision", "eventID", "leaseEpoch", "attempts"}).
			AddRow(f.event.PHID, revision, f.event.EventID, 6, attempts))
	mock.ExpectExec("UPDATE search_projection_delivery SET status='running'").
		WithArgs(rebuildOwner, 30, f.event.Namespace, f.target.BackendID, f.target.GenerationID, f.event.PHID, revision).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}

func (f deliveryFixture) expectLoad(t *testing.T, mock sqlmock.Sqlmock, hash, raw string) {
	t.Helper()
	if raw == "" {
		raw = encodeScanFixture(t, f.event)
	}
	if hash == "" {
		hash = fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
	}
	mock.ExpectQuery("SELECT envelopeHash,envelope FROM search_projection_inbox").
		WithArgs(f.event.Namespace, f.event.EventID).
		WillReturnRows(sqlmock.NewRows([]string{"envelopeHash", "envelope"}).AddRow(hash, raw))
}

func (f deliveryFixture) expectUpdate(mock sqlmock.Sqlmock, set string, changed, revision int64, args ...driver.Value) {
	args = append(args, f.event.Namespace, f.target.BackendID, f.target.GenerationID, f.event.PHID, revision, f.event.EventID, rebuildOwner, int64(7))
	mock.ExpectExec("UPDATE search_projection_delivery SET " + set).WithArgs(args...).
		WillReturnResult(sqlmock.NewResult(0, changed))
}

func TestDeliveryWorkerPersistsBackendOutcomesUnderClaimedLease(t *testing.T) {
	for _, tc := range []struct {
		name, status, set  string
		attempts, revision int64
		updated, retry     int64
		writerErr          error
		wantErr            string
	}{
		{name: "applied", status: "applied", set: "status='applied'", updated: 1, revision: 42},
		{name: "superseded", status: "superseded", set: "status='superseded'", updated: 1, revision: 42},
		{name: "backend retry capped", set: "status='pending'.*lastError='backend_delivery_failed'", updated: 1, attempts: 30, retry: 2048, revision: 42, writerErr: errors.New("backend unavailable"), wantErr: "backend delivery pending"},
		{name: "stale lease", status: "applied", set: "status='applied'", revision: 42, wantErr: ErrLeaseLost.Error()},
		{name: "envelope mismatch", set: "status='pending'", updated: 1, revision: 43, retry: 2, wantErr: "backend delivery pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			f := newDeliveryFixture(t)
			f.expectClaim(mock, tc.attempts, tc.revision)
			f.expectLoad(t, mock, "", "")
			if tc.retry > 0 {
				f.expectUpdate(mock, tc.set, tc.updated, tc.revision, tc.retry)
			} else {
				f.expectUpdate(mock, tc.set, tc.updated, tc.revision)
			}
			called := false
			worker := &Worker{Store: store, Namespace: f.event.Namespace, Owner: rebuildOwner, Target: f.target}
			worker.Writer = deliveryWriterFunc(func(_ context.Context, e *contracts.SearchProjection, target Target) (string, error) {
				called = true
				if target != f.target || e.EventID != f.event.EventID || e.PHID != f.event.PHID || e.PayloadHash != f.event.PayloadHash {
					t.Fatalf("received unexpected projection %v for %v", e, target)
				}
				return tc.status, tc.writerErr
			})
			err := worker.Once(t.Context())
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || err.Error() != tc.wantErr) {
				t.Fatalf("worker returned %v, want %q", err, tc.wantErr)
			}
			if called != (tc.revision == 42) {
				t.Fatalf("writer called = %t for claim revision %d", called, tc.revision)
			}
		})
	}
}

func TestDeliveryWorkerLeavesEmptyQueueAndStopsOnCancellation(t *testing.T) {
	store, mock := rebuildTestStore(t)
	f := newDeliveryFixture(t)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT phid,revision,eventID,leaseEpoch,attempts").
		WithArgs(f.event.Namespace, f.target.BackendID, f.target.GenerationID).WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()
	worker := &Worker{Store: store, Namespace: f.event.Namespace, Owner: rebuildOwner, Target: f.target}
	if err := worker.Once(t.Context()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("empty queue: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	worker.Run(ctx)
}

func TestDeliveryRenewalRespectsFencingToken(t *testing.T) {
	store, mock := rebuildTestStore(t)
	f := newDeliveryFixture(t)
	d := &Delivery{Target: f.target, Namespace: f.event.Namespace, PHID: f.event.PHID, EventID: f.event.EventID, Owner: rebuildOwner, Revision: 42, Epoch: 7}
	f.expectUpdate(mock, "leaseExpires=.*leaseRenewals=leaseRenewals", 1, 42, int64(15))
	if err := store.Renew(t.Context(), d, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	f.expectUpdate(mock, "leaseExpires=.*leaseRenewals=leaseRenewals", 0, 42, int64(15))
	if err := store.Renew(t.Context(), d, 15*time.Second); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale renewal: %v", err)
	}
	if err := store.Finish(t.Context(), d, "retry", 500*time.Millisecond); err == nil {
		t.Fatal("subsecond retry accepted")
	}
	if err := store.Finish(t.Context(), d, "unknown", 0); err == nil {
		t.Fatal("unknown delivery status accepted")
	}
}

func TestLoadDeliveryRejectsInconsistentEnvelope(t *testing.T) {
	for _, name := range []string{"unreadable", "different id", "different hash"} {
		t.Run(name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			f := newDeliveryFixture(t)
			raw, hash := "", ""
			switch name {
			case "unreadable":
				raw = `{`
			case "different id":
				raw = strings.Replace(encodeScanFixture(t, f.event), f.event.EventID, "search/another/42", 1)
			case "different hash":
				hash = strings.Repeat("0", 64)
			}
			f.expectLoad(t, mock, hash, raw)
			if event, err := store.LoadEvent(t.Context(), f.event.Namespace, f.event.EventID); err == nil || event != nil {
				t.Fatalf("inconsistent envelope returned %v, %v", event, err)
			}
		})
	}
}
