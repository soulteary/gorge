package projection

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestBindTargetRejectsInvalidIdentityBeforeOpeningTransaction(t *testing.T) {
	for _, tc := range []struct {
		name, namespace string
		target          Target
		hash, indexUUID string
	}{
		{"namespace", "/", Target{"es", "blue"}, strings.Repeat("a", 64), "physical"},
		{"target", rebuildNamespace, Target{"es", ""}, strings.Repeat("a", 64), "physical"},
		{"hash", rebuildNamespace, Target{"es", "blue"}, "short", "physical"},
		{"physical index", rebuildNamespace, Target{"es", "blue"}, strings.Repeat("a", 64), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := rebuildTestStore(t)
			err := store.BindTarget(t.Context(), tc.namespace, tc.target, tc.hash, tc.indexUUID)
			if err == nil || strings.Contains(err.Error(), "not expected") || strings.Contains(err.Error(), "expectations") {
				t.Fatalf("identity validation returned %v", err)
			}
		})
	}
}

func TestBindTargetPinsFingerprintAndPhysicalIndex(t *testing.T) {
	hash := strings.Repeat("a", 64)
	const physical = "index-physical"
	for _, tc := range []struct {
		name, storedHash, storedUUID string
	}{
		{"identical settings", hash, physical},
		{"configuration drift", strings.Repeat("b", 64), physical},
		{"recreated index", hash, "index-replacement"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, mock := rebuildTestStore(t)
			target := Target{"es", "blue"}
			mock.ExpectBegin()
			mock.ExpectExec("INSERT INTO search_projection_target").
				WithArgs(rebuildNamespace, "es", "blue", hash, physical).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("SELECT configHash,indexUUID FROM search_projection_target").
				WithArgs(rebuildNamespace, "es", "blue").
				WillReturnRows(sqlmock.NewRows([]string{"configHash", "indexUUID"}).AddRow(tc.storedHash, tc.storedUUID))
			matches := tc.storedHash == hash && tc.storedUUID == physical
			if matches {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			err := store.BindTarget(t.Context(), rebuildNamespace, target, hash, physical)
			if matches && err != nil || !matches && (err == nil || err.Error() != "projection target configuration changed") {
				t.Fatalf("target binding returned %v for match=%t", err, matches)
			}
		})
	}
}

func TestDeliveryRenewalFailureCancelsBackendRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, mock := rebuildTestStore(t)
		fixture := newDeliveryFixture(t)
		fixture.expectClaim(mock, 1, 42)
		fixture.expectLoad(t, mock, "", "")
		fixture.expectUpdate(mock, "leaseExpires=.*leaseRenewals=leaseRenewals", 0, 42, int64(30))
		fixture.expectUpdate(mock, "status='pending'", 0, 42, int64(4))
		writer := deliveryWriterFunc(func(ctx context.Context, _ *contracts.SearchProjection, _ Target) (string, error) {
			start := time.Now()
			<-ctx.Done()
			if time.Since(start) != 10*time.Second || !errors.Is(ctx.Err(), context.Canceled) {
				t.Errorf("lost lease cancelled after %s: %v", time.Since(start), ctx.Err())
			}
			return "", ctx.Err()
		})
		worker := &Worker{Store: store, Writer: writer, Namespace: fixture.event.Namespace, Owner: rebuildOwner, Target: fixture.target}
		if err := worker.Once(t.Context()); !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("worker returned %v, want fenced lease error", err)
		}
	})
}
