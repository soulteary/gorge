package taskqueue

import (
	"errors"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/redis/go-redis/v9"

	"github.com/soulteary/gorge/go/internal/contracts"
)

func queueEventFixture() *contracts.EnqueueEventRequest {
	return &contracts.EnqueueEventRequest{EventID: "event-fixture", Task: contracts.EnqueueRequest{TaskClass: "Indexer", Data: `{"object":7}`}}
}

func expectInboxReceipt(t *testing.T, db sqlmock.Sqlmock, req *contracts.EnqueueEventRequest) string {
	t.Helper()
	digest, _, err := eventDigest(req)
	if err != nil {
		t.Fatal(err)
	}
	db.ExpectBegin()
	db.ExpectExec("INSERT INTO worker_gorgeinbox").WithArgs(req.EventID, digest).WillReturnResult(sqlmock.NewResult(0, 1))
	return digest
}

func TestMySQLInboxEnqueuesOnceAndReturnsStoredResponse(t *testing.T) {
	store, db := queueSQLFixture(t)
	req := queueEventFixture()
	digest := expectInboxReceipt(t, db, req)
	db.ExpectQuery("SELECT payloadHash, response FROM worker_gorgeinbox").WithArgs(req.EventID).
		WillReturnRows(sqlmock.NewRows([]string{"payloadHash", "response"}).AddRow(digest, ""))
	db.ExpectExec("INSERT INTO worker_taskdata").WithArgs(req.Task.Data).WillReturnResult(sqlmock.NewResult(9, 1))
	db.ExpectExec("INSERT INTO lisk_counter").WithArgs("worker_activetask").WillReturnResult(sqlmock.NewResult(17, 1))
	db.ExpectExec("INSERT INTO worker_activetask").
		WithArgs(17, req.Task.TaskClass, nil, 9, contracts.PriorityDefault, nil, nil, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	db.ExpectExec("UPDATE worker_gorgeinbox SET response").WithArgs(sqlmock.AnyArg(), req.EventID).WillReturnResult(sqlmock.NewResult(0, 1))
	db.ExpectCommit()
	created, err := store.EnqueueEvent(t.Context(), req)
	if err != nil || created == nil || created.ID != 17 || created.DataID != 9 || created.TaskClass != req.Task.TaskClass {
		t.Fatalf("first event = %+v, %v", created, err)
	}

	response := `{"id":17,"dataID":9,"taskClass":"Indexer"}`
	expectInboxReceipt(t, db, req)
	db.ExpectQuery("SELECT payloadHash, response FROM worker_gorgeinbox").WithArgs(req.EventID).
		WillReturnRows(sqlmock.NewRows([]string{"payloadHash", "response"}).AddRow(digest, response))
	db.ExpectCommit()
	replayed, err := store.EnqueueEvent(t.Context(), req)
	if err != nil || replayed == nil || replayed.ID != created.ID || replayed.DataID != created.DataID || replayed.TaskClass != created.TaskClass {
		t.Fatalf("replayed event = %+v, %v", replayed, err)
	}
}

func TestMySQLInboxRollsBackInvalidReceiptsAndWriteFailures(t *testing.T) {
	for _, mode := range []string{"unavailable", "different content", "unreadable receipt", "commit failure"} {
		t.Run(mode, func(t *testing.T) {
			store, db := queueSQLFixture(t)
			req := queueEventFixture()
			digest := expectInboxReceipt(t, db, req)
			failure := errors.New("receipt temporarily unavailable")
			query := db.ExpectQuery("SELECT payloadHash, response FROM worker_gorgeinbox").WithArgs(req.EventID)
			switch mode {
			case "unavailable":
				query.WillReturnError(failure)
			case "different content":
				query.WillReturnRows(sqlmock.NewRows([]string{"payloadHash", "response"}).AddRow("other payload", "{}"))
			case "unreadable receipt":
				query.WillReturnRows(sqlmock.NewRows([]string{"payloadHash", "response"}).AddRow(digest, "{"))
			case "commit failure":
				query.WillReturnRows(sqlmock.NewRows([]string{"payloadHash", "response"}).AddRow(digest, `{"id":17}`))
			}
			if mode == "commit failure" {
				db.ExpectCommit().WillReturnError(failure)
			} else {
				db.ExpectRollback()
			}
			result, err := store.EnqueueEvent(t.Context(), req)
			if result != nil || err == nil {
				t.Fatalf("%s returned %+v, %v", mode, result, err)
			}
			if mode == "different content" && !errors.Is(err, ErrEventConflict) {
				t.Fatalf("unexpected conflict = %v", err)
			}
		})
	}
}

func TestRedisInboxDecodesReceiptAndClassifiesConflictingPayloads(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		err            error
	}{
		{name: "success", response: `{"id":17,"taskClass":"Indexer"}`},
		{name: "conflicting payload", err: ErrEventConflict},
		{name: "unavailable", err: errors.New("Redis temporary outage")},
		{name: "unreadable receipt", response: "{"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := queueEventFixture()
			digest, _, err := eventDigest(req)
			if err != nil {
				t.Fatal(err)
			}
			store := redisQueueFixture(t, queueRedisHook{command: func(cmd redis.Cmder) error {
				args := cmd.Args()
				if cmd.Name() != "evalsha" || !reflect.DeepEqual(args[2:7], []any{1, "test:inbox:" + req.EventID, "test:", req.EventID, digest}) {
					t.Fatalf("unexpected receipt command %v", args)
				}
				result := cmd.(*redis.Cmd)
				if errors.Is(tc.err, ErrEventConflict) {
					return errors.New("EVENT_CONFLICT")
				} else if tc.err != nil {
					return tc.err
				} else {
					result.SetVal(tc.response)
				}
				return nil
			}})
			got, err := store.EnqueueEvent(t.Context(), req)
			assertRedisInboxResult(t, tc.name, got, err, tc.err)
		})
	}
}

func assertRedisInboxResult(t *testing.T, name string, got *contracts.Task, err, wantErr error) {
	t.Helper()
	switch {
	case wantErr != nil:
		if got != nil || !errors.Is(err, wantErr) {
			t.Fatalf("failed event returned %+v, %v, want %v", got, err, wantErr)
		}
	case name == "unreadable receipt":
		if err == nil || got == nil || got.ID != 0 {
			t.Fatalf("corrupt receipt returned %+v, %v", got, err)
		}
	default:
		if err != nil || got == nil || got.ID != 17 || got.TaskClass != "Indexer" {
			t.Fatalf("enqueue returned %+v, %v", got, err)
		}
	}
}
