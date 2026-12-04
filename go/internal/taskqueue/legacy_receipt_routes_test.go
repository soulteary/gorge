package taskqueue

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/soulteary/gorge/go/internal/contracts"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

type legacyReceiptStore struct {
	Store
	complete func(int64, int64) (*contracts.ArchivedTask, error)
	awaken   func([]int64) (int64, error)
}

func (s legacyReceiptStore) Complete(_ context.Context, id, duration int64) (*contracts.ArchivedTask, error) {
	return s.complete(id, duration)
}

func (s legacyReceiptStore) Awaken(_ context.Context, ids []int64) (int64, error) {
	return s.awaken(ids)
}

func TestLegacyCompletionReturnsArchivedTaskAndPreservesStorageFailure(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
	}{
		{"success", nil},
		{"storage error", errors.New("cannot archive task")},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := legacyReceiptStore{Store: newMemStore(1_000_000)}
			store.complete = func(id, duration int64) (*contracts.ArchivedTask, error) {
				if id != 17 || duration != 42 {
					t.Errorf("Complete(%d, %d), want (17, 42)", id, duration)
				}
				return &contracts.ArchivedTask{Task: contracts.Task{ID: id}, Result: contracts.ResultSuccess, Duration: duration}, test.err
			}
			app := newTestServer(t, store)
			rejected, rejectedBody := post(t, app, "/api/queue/complete", "{")
			assertErrorCode(t, rejected, rejectedBody, http.StatusBadRequest, httpx.CodeBadRequest)
			response, body := post(t, app, "/api/queue/complete", `{"taskID":17,"duration":42}`)
			if test.err != nil {
				assertErrorCode(t, response, body, http.StatusInternalServerError, httpx.CodeInternal)
				return
			}
			var got contracts.ArchivedTask
			if err := json.Unmarshal(envelope(t, body).Data, &got); err != nil || response.StatusCode != http.StatusOK || got.ID != 17 || got.Result != contracts.ResultSuccess || got.Duration != 42 {
				t.Fatalf("completion = %d %+v, %v", response.StatusCode, got, err)
			}
		})
	}
}

func TestLegacyAwakenReportsHowManyTasksWereRequeued(t *testing.T) {
	store := legacyReceiptStore{Store: newMemStore(1_000_000)}
	store.awaken = func(ids []int64) (int64, error) {
		if !reflect.DeepEqual(ids, []int64{17, 19}) {
			t.Errorf("Awaken(%v), want [17 19]", ids)
		}
		return 1, nil
	}
	app := newTestServer(t, store)
	rejected, rejectedBody := post(t, app, "/api/queue/awaken", "{")
	assertErrorCode(t, rejected, rejectedBody, http.StatusBadRequest, httpx.CodeBadRequest)
	response, body := post(t, app, "/api/queue/awaken", `{"taskIDs":[17,19]}`)
	if response.StatusCode != http.StatusOK || string(envelope(t, body).Data) != `{"awakened":1}` {
		t.Fatalf("awaken = %d %s", response.StatusCode, body)
	}
}
