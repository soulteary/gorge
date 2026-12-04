package worker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestWorkerRenewUsesAuthoritativeLeaseFromExecutionSession(t *testing.T) {
	expires := time.Now().Add(time.Hour).Unix()
	const duration = 40
	old := contracts.Task{ID: 17, LeaseOwner: "owner", LeaseExpires: &expires}
	newExpiry := expires + 60
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var in contracts.RenewRequest
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.URL.Path != "/api/queue/renew" || in.TaskID != old.ID || in.LeaseExpires != expires || in.Duration != duration {
			t.Errorf("renewal request = %+v at %q", in, req.URL.Path)
		}
		writeData(w, &contracts.Task{ID: old.ID, LeaseOwner: old.LeaseOwner, LeaseExpires: &newExpiry})
	}))
	defer server.Close()
	client := NewClient(server.URL, "")
	detached := old
	staleExpiry := expires - 10
	detached.LeaseExpires = &staleExpiry
	session := &leaseSession{task: old, client: client}
	ctx := context.WithValue(t.Context(), leaseSessionKey{}, session)
	if err := client.Renew(ctx, &detached, duration); err != nil || detached.LeaseExpires == nil || *detached.LeaseExpires != newExpiry || *old.LeaseExpires != expires {
		t.Fatalf("renewed lease = %+v, err=%v", detached, err)
	}
}

func TestWorkerRenewDoesNotRetryAnAlreadyFailedSession(t *testing.T) {
	client := &Client{}
	session := &leaseSession{client: client, err: ErrLeaseConflict}
	ctx := context.WithValue(t.Context(), leaseSessionKey{}, session)
	expiry := time.Now().Add(time.Hour).Unix()
	task := &contracts.Task{ID: 17, LeaseExpires: &expiry}
	if err := client.Renew(ctx, task, 40); !errors.Is(err, ErrLeaseConflict) || task.LeaseExpires != &expiry {
		t.Fatalf("failed session renewal returned %+v, %v", task, err)
	}
}
