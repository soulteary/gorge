package worker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestConsumerSendsExplicitAndDefaultRetryDurations(t *testing.T) {
	for _, tc := range []struct {
		name           string
		outcome        error
		want           string
		wait, duration int
	}{
		{"explicit retry", &RetryError{Message: "provider deferred", Wait: 17}, "retry", 17, 0},
		{"default retry", errors.New("temporary transport failure"), "retry", 0, 0},
		{"minimum yield", &YieldError{Msg: "try later", Duration: 1}, "yield", 0, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := workerContractTask()
			outcomes := make(chan contracts.ResolveRequest, 1)
			queue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if answerWorkerRenewal(w, req, task) {
					return
				}
				var outcome contracts.ResolveRequest
				if req.URL.Path != "/api/queue/resolve" || json.NewDecoder(req.Body).Decode(&outcome) != nil {
					http.Error(w, "unexpected queue request", http.StatusBadRequest)
					return
				}
				outcomes <- outcome
				writeData(w, map[string]string{"status": "ok"})
			}))
			defer queue.Close()
			registry := NewRegistry()
			registry.Register(task.TaskClass, func(context.Context, *contracts.Task, json.RawMessage) error { return tc.outcome })
			consumer := NewConsumer(NewClient(queue.URL, ""), registry, testConfig())
			consumer.processTask(t.Context(), task)
			select {
			case outcome := <-outcomes:
				assertWorkerOutcome(t, outcome, tc.want, tc.wait, tc.duration)
			default:
				t.Fatal("task outcome was never reported")
			}
		})
	}
}

func assertWorkerOutcome(t *testing.T, outcome contracts.ResolveRequest, want string, wait, duration int) {
	t.Helper()
	if outcome.Outcome != want || outcome.TaskID != 17 || outcome.LeaseOwner != "worker" || outcome.Duration != duration {
		t.Fatalf("resolve = %+v", outcome)
	}
	if wait != 0 && (outcome.RetryWait == nil || *outcome.RetryWait != wait) || wait == 0 && outcome.RetryWait != nil {
		t.Fatalf("unexpected retry interval: %+v", outcome.RetryWait)
	}
}

func workerContractTask() *contracts.Task {
	expires := time.Now().Add(time.Minute).Unix()
	return &contracts.Task{ID: 17, TaskClass: "Example", LeaseOwner: "worker", LeaseExpires: &expires, Data: `{"fixture":true}`}
}

func answerWorkerRenewal(w http.ResponseWriter, req *http.Request, task *contracts.Task) bool {
	switch req.URL.Path {
	case "/api/queue/meta":
		writeData(w, contracts.ExecutionCapabilities{ExecutionVersion: 1, LeaseOutcomes: true})
	case "/api/queue/renew":
		var renewal contracts.RenewRequest
		if err := json.NewDecoder(req.Body).Decode(&renewal); err != nil {
			http.Error(w, "invalid renewal", http.StatusBadRequest)
			return true
		}
		writeData(w, &contracts.Task{ID: task.ID, TaskClass: task.TaskClass, LeaseOwner: task.LeaseOwner, LeaseExpires: &renewal.LeaseExpires})
	default:
		return false
	}
	return true
}

func TestConsumerCommitsCompletionFollowupsInOneQueueRequest(t *testing.T) {
	task := workerContractTask()
	finished := make(chan contracts.FinalizeRequest, 1)
	queue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if answerWorkerRenewal(w, req, task) {
			return
		}
		var completion contracts.FinalizeRequest
		if req.URL.Path != "/api/queue/finalize" || json.NewDecoder(req.Body).Decode(&completion) != nil {
			http.Error(w, "unexpected finalization", http.StatusBadRequest)
			return
		}
		finished <- completion
		writeData(w, map[string]string{"status": "ok"})
	}))
	defer queue.Close()
	followup := contracts.EnqueueRequest{TaskClass: "Child", Data: `{"from":17}`}
	registry := NewRegistry()
	registry.Register(task.TaskClass, func(_ context.Context, _ *contracts.Task, data json.RawMessage) error {
		if string(data) != task.Data {
			t.Errorf("handler input = %q", data)
		}
		return &Completion{Followups: []contracts.EnqueueRequest{followup}, Duration: 42}
	})
	consumer := NewConsumer(NewClient(queue.URL, ""), registry, testConfig())
	consumer.processTask(t.Context(), task)
	select {
	case request := <-finished:
		if request.Duration != 42 || !slices.Equal(request.Followups, []contracts.EnqueueRequest{followup}) || request.TaskID != task.ID {
			t.Fatalf("finalize = %+v", request)
		}
	default:
		t.Fatal("completion was not finalized")
	}
	if stats := consumer.Stats(); stats.Processed != 1 || stats.Failed != 0 || stats.Active != 0 {
		t.Fatalf("completed task accounting = %+v", stats)
	}
}
