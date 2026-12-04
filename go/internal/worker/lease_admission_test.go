package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestWorkerLeaseClassFilterRespectsRegisteredAndFallbackHandlers(t *testing.T) {
	for _, tc := range []struct {
		name       string
		fallback   bool
		configured map[string]bool
		want       []string
	}{
		{"registered", false, nil, []string{"Archive", "Indexer"}},
		{"intersection", false, map[string]bool{"Indexer": true, "External": true}, []string{"Indexer"}},
		{"unrestricted fallback", true, nil, nil},
		{"fallback allowlist", true, map[string]bool{"Indexer": true, "External": true}, []string{"External", "Indexer"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := NewRegistry()
			registry.Register("Indexer", NewNoop())
			registry.Register("Archive", NewNoop())
			if tc.fallback {
				registry.SetFallback(NewNoop())
			}
			if got := leaseableClasses(registry, tc.configured); !slices.Equal(got, tc.want) {
				t.Fatalf("lease classes = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWorkerAdmissionRequiresCurrentLeaseBeforeInvokingHandler(t *testing.T) {
	for _, tc := range []struct {
		name                string
		version, renewCalls int
		hasLease            bool
	}{
		{"legacy queue", 0, 0, true},
		{"missing lease", 1, 0, false},
		{"renewed by a different owner", 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var renewCount, handlerCount atomic.Int32
			receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/queue/meta":
					writeData(w, contracts.ExecutionCapabilities{ExecutionVersion: tc.version, LeaseOutcomes: tc.version == 1})
				case "/api/queue/renew":
					renewCount.Add(1)
					expiry := int64(200)
					writeData(w, &contracts.Task{ID: 17, LeaseOwner: "other-worker", LeaseExpires: &expiry})
				default:
					t.Errorf("unexpected queue request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer receiver.Close()
			registry := NewRegistry()
			registry.Register("Indexer", func(context.Context, *contracts.Task, json.RawMessage) error {
				handlerCount.Add(1)
				return nil
			})
			task := &contracts.Task{ID: 17, TaskClass: "Indexer", LeaseOwner: "worker", Data: "{}"}
			if tc.hasLease {
				expiry := int64(100)
				task.LeaseExpires = &expiry
			}
			consumer := NewConsumer(NewClient(receiver.URL, ""), registry, &Config{})
			consumer.processTask(t.Context(), task)
			if renewCount.Load() != int32(tc.renewCalls) || handlerCount.Load() != 0 || consumer.active.Load() != 0 {
				t.Fatalf("renewals=%d handler calls=%d active=%d", renewCount.Load(), handlerCount.Load(), consumer.active.Load())
			}
		})
	}
}
