package taskqueue

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

type transitionStore struct {
	Store
	fail  func(*contracts.FailRequest) error
	yield func(int64, int) error
}

func (s transitionStore) Fail(_ context.Context, req *contracts.FailRequest) error {
	return s.fail(req)
}

func (s transitionStore) Yield(_ context.Context, taskID int64, duration int) error {
	return s.yield(taskID, duration)
}

func TestLegacyTransitionRoutesValidateBeforeUpdating(t *testing.T) {
	app := newTestServer(t, transitionStore{Store: newMemStore(1_000_000)})
	for _, path := range []string{"/api/queue/fail", "/api/queue/yield"} {
		for _, payload := range []string{"{", "{}"} {
			resp, body := post(t, app, path, payload)
			assertErrorCode(t, resp, body, http.StatusBadRequest, httpx.CodeBadRequest)
		}
	}
}

func TestLegacyTransitionRoutesPropagateOutcome(t *testing.T) {
	rejected := errors.New("storage temporarily unavailable")
	for _, test := range []struct {
		name   string
		result error
		status int
	}{
		{"success", nil, http.StatusOK},
		{"storage error", rejected, http.StatusInternalServerError},
	} {
		t.Run(test.name, func(t *testing.T) {
			var failed, yielded bool
			store := transitionStore{Store: newMemStore(1_000_000)}
			store.fail = func(req *contracts.FailRequest) error {
				failed = true
				if req.TaskID != 17 {
					t.Errorf("failure task ID = %d, want 17", req.TaskID)
				}
				return test.result
			}
			store.yield = func(taskID int64, duration int) error {
				yielded = true
				if taskID != 19 || duration != 40 {
					t.Errorf("yield = %d for %d seconds, want 19 for 40", taskID, duration)
				}
				return test.result
			}
			app := newTestServer(t, store)
			for _, req := range []struct{ path, body string }{
				{"/api/queue/fail", `{"taskID":17}`},
				{"/api/queue/yield", `{"taskID":19,"duration":40}`},
			} {
				resp, body := post(t, app, req.path, req.body)
				if resp.StatusCode != test.status {
					t.Errorf("%s = %d %s, want %d", req.path, resp.StatusCode, body, test.status)
				}
			}
			if !failed || !yielded {
				t.Fatalf("store did not see both transitions: fail=%t yield=%t", failed, yielded)
			}
		})
	}
}

func TestMySQLAwakenRestrictsRequeueToRecentYieldedTasks(t *testing.T) {
	store, db := queueSQLFixture(t)
	if n, err := store.Awaken(t.Context(), nil); err != nil || n != 0 {
		t.Fatalf("empty awaken = %d, %v", n, err)
	}
	statement := regexp.QuoteMeta("UPDATE worker_activetask SET leaseExpires = ? WHERE id IN (?,?) AND leaseOwner = ? AND leaseExpires > ? AND failureCount = 0")
	db.ExpectExec(statement).WithArgs(sqlmock.AnyArg(), 17, 19, contracts.YieldOwner, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
	if n, err := store.Awaken(t.Context(), []int64{17, 19}); err != nil || n != 1 {
		t.Fatalf("awaken = %d, %v; want one eligible task", n, err)
	}

	failure := errors.New("task store suspended")
	db.ExpectExec("UPDATE worker_activetask").WithArgs(sqlmock.AnyArg(), 17, contracts.YieldOwner, sqlmock.AnyArg()).WillReturnError(failure)
	if n, err := store.Awaken(t.Context(), []int64{17}); !errors.Is(err, failure) || n != 0 {
		t.Fatalf("failed awaken = %d, %v; want storage error", n, err)
	}
}
