package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/soulteary/gorge/go/internal/contracts"
	"github.com/soulteary/gorge/go/internal/worker"
)

func TestDelegatedWorkerOnlyRunsAfterLeaseRenewal(t *testing.T) {
	for _, tc := range []struct {
		name      string
		conflict  bool
		nativeErr error
	}{
		{"lease lost", true, nil},
		{"native error returned", false, errors.New("fixture native failure")},
		{"native completion", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expiry := time.Now().Add(time.Minute).Unix()
			task := &contracts.Task{ID: 17, TaskClass: "FixtureWorker", LeaseOwner: "fixture", LeaseExpires: &expiry}
			conduit := startRenewalPolicyFixture(t)
			var renewals atomic.Int32
			queue := startRenewalQueueFixture(t, expiry, tc.conflict, &renewals)
			runs := 0
			native := func(_ context.Context, received *contracts.Task, data json.RawMessage) error {
				runs++
				if received.ID != task.ID || received.LeaseExpires == nil || *received.LeaseExpires != expiry+90 || string(data) != "{}" {
					t.Fatalf("native worker received %+v with data %s", received, data)
				}
				return tc.nativeErr
			}
			handler := newConduitExecutionHandler(conduit, native, queue)
			err := handler(t.Context(), task, json.RawMessage(`{}`))
			checkRenewedExecution(t, err, tc.conflict, tc.nativeErr, runs)
			if renewals.Load() != 1 {
				t.Fatalf("renewals = %d", renewals.Load())
			}
		})
	}
}

func startRenewalPolicyFixture(t *testing.T) *ConduitClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			return
		}
		switch readPreparationPhase(r.PostForm.Get("params")) {
		case "capabilities":
			_, _ = io.WriteString(w, `{"result":{"executionVersion":1,"result":"capabilities"}}`)
		case "prepare":
			_, _ = io.WriteString(w, `{"result":{"executionVersion":1,"result":"prepared","leaseDuration":90}}`)
		default:
			t.Error("PHP execution unexpectedly invoked")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	return NewConduitClient(server.URL, "fixture")
}

func startRenewalQueueFixture(t *testing.T, expiry int64, conflict bool, renewals *atomic.Int32) *worker.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/queue/meta":
			_, _ = io.WriteString(w, `{"data":{"executionVersion":1,"leaseOutcomes":true}}`)
		case "/api/queue/renew":
			renewals.Add(1)
			var req contracts.RenewRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.TaskID != 17 || req.LeaseExpires != expiry || req.LeaseOwner != "fixture" || req.Duration != 90 {
				t.Errorf("lease request = %+v, %v", req, err)
			}
			if conflict {
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"error":{"code":"ERR_LEASE_CONFLICT"}}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"data":{"id":17,"leaseOwner":"fixture","leaseExpires":%d}}`, expiry+90)
		default:
			t.Errorf("unexpected queue path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return worker.NewClient(server.URL, "fixture")
}

func checkRenewedExecution(t *testing.T, err error, conflict bool, nativeErr error, runs int) {
	t.Helper()
	if conflict {
		if !errors.Is(err, worker.ErrLeaseConflict) || runs != 0 {
			t.Fatalf("lost lease returned %v and ran %d workers", err, runs)
		}
		return
	}
	if runs != 1 {
		t.Fatalf("renewed lease ran %d workers", runs)
	}
	if nativeErr != nil {
		if !errors.Is(err, nativeErr) {
			t.Fatalf("native failure returned %v", err)
		}
		return
	}
	var completed *worker.Completion
	if !errors.As(err, &completed) {
		t.Fatalf("native completion returned %v", err)
	}
}
