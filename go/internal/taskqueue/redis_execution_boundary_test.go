package taskqueue

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestRedisFinalizeFencesOwnerAndPreservesFollowups(t *testing.T) {
	lease := contracts.ExecutionLease{TaskID: 21, LeaseOwner: "worker", LeaseExpires: 1000}
	for _, tc := range []struct {
		name      string
		followups []contracts.EnqueueRequest
		reply     error
		want      error
	}{
		{"without followups", nil, nil, nil},
		{"with followups", []contracts.EnqueueRequest{{TaskClass: "Indexer", Data: `{"id":2}`}}, nil, nil},
		{"lease conflict", nil, errors.New("LEASE_CONFLICT"), ErrLeaseConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			store := redisQueueFixture(t, queueRedisHook{command: func(cmd redis.Cmder) error {
				calls++
				requireRedisScript(t, cmd, finalizeExecutionScript.Hash(), "test:task:21")
				args := cmd.Args()
				if len(args) != 11 || !reflect.DeepEqual(args[4:9], []any{"test:", lease.TaskID, lease.LeaseOwner, lease.LeaseExpires, int64(12)}) {
					t.Fatalf("worker finalization SQL lease equivalents were lost: %v", args)
				}
				raw := args[10].(string)
				var got []contracts.EnqueueRequest
				if err := json.Unmarshal([]byte(raw), &got); err != nil || got == nil {
					t.Fatalf("invalid followup array %s: %v", raw, err)
				}
				if len(got) != len(tc.followups) || len(got) > 0 && !reflect.DeepEqual(got, tc.followups) {
					t.Fatalf("followups = %+v, want %+v", got, tc.followups)
				}
				return tc.reply
			}})
			req := &contracts.FinalizeRequest{ExecutionLease: lease, Duration: 12, Followups: tc.followups}
			if err := store.Finalize(t.Context(), req); !errors.Is(err, tc.want) || calls != 1 {
				t.Fatalf("finalize = %v, want %v; calls=%d", err, tc.want, calls)
			}
		})
	}
}

func TestRedisResolvePreservesLeaseAndDelay(t *testing.T) {
	lease := contracts.ExecutionLease{TaskID: 21, LeaseOwner: "worker", LeaseExpires: 1000}
	override := 17
	for _, tc := range []struct {
		name, outcome string
		retryWait     *int
		duration      int
		wait          int
	}{
		{"default retry delay", "retry", nil, 0, 30},
		{"explicit retry delay", "retry", &override, 0, 17},
		{"yield delay", "yield", &override, 41, 41},
		{"permanent failure", "failure", nil, 0, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			store := redisQueueFixture(t, queueRedisHook{command: func(cmd redis.Cmder) error {
				calls++
				requireRedisScript(t, cmd, resolveExecutionScript.Hash(), "test:task:21")
				args := cmd.Args()
				if len(args) != 11 || !reflect.DeepEqual(args[4:8], []any{"test:", lease.TaskID, lease.LeaseOwner, lease.LeaseExpires}) {
					t.Fatalf("resolved execution lost its lease: %v", args)
				}
				if !reflect.DeepEqual(args[9:], []any{tc.outcome, tc.wait}) {
					t.Fatalf("resolved execution lost its outcome or delay: %v", args)
				}
				return nil
			}})
			req := &contracts.ResolveRequest{ExecutionLease: lease, Outcome: tc.outcome, RetryWait: tc.retryWait, Duration: tc.duration}
			if err := store.Resolve(t.Context(), req); err != nil || calls != 1 {
				t.Fatalf("resolve = %v; calls=%d", err, calls)
			}
		})
	}
}
