package worker

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestHeartbeatExpiredLeaseCancelsBeforeSendingRenewal(t *testing.T) {
	expiry := time.Now().Add(-time.Minute).Unix()
	ctx, stop := (&Client{}).startHeartbeat(t.Context(), &contracts.Task{ID: 3, LeaseExpires: &expiry})
	waitForHeartbeatCancellation(t, ctx)
	current, err := stop()
	if err == nil || !strings.Contains(err.Error(), "lease expired") || current.ID != 3 || *current.LeaseExpires != expiry {
		t.Fatalf("expired heartbeat = %+v, %v", current, err)
	}
}

func TestHeartbeatParentCancellationPreservesLeaseSnapshot(t *testing.T) {
	parent, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	expiry := time.Now().Add(time.Hour).Unix()
	ctx, stop := (&Client{}).startHeartbeat(parent, &contracts.Task{ID: 4, LeaseExpires: &expiry})
	cancel()
	waitForHeartbeatCancellation(t, ctx)
	current, err := stop()
	if err != nil || current.ID != 4 || *current.LeaseExpires != expiry {
		t.Fatalf("canceled heartbeat = %+v, %v", current, err)
	}
}

func waitForHeartbeatCancellation(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("heartbeat context remained active")
	}
}
