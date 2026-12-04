package taskqueue

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestRedisFailUpdatesRetryLeaseAndReturnsScriptError(t *testing.T) {
	override := 12
	failure := errors.New("task no longer exists")
	for _, tc := range []struct {
		name  string
		wait  *int
		delta int64
		err   error
	}{
		{"default retry delay", nil, 30, nil},
		{"custom retry delay", &override, 12, nil},
		{"script failure", nil, 30, failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			store := redisQueueFixture(t, queueRedisHook{command: func(cmd redis.Cmder) error {
				calls++
				requireRedisScript(t, cmd, failScript.Hash(), "test:task:8", "test:idx:unleased", "test:idx:leased", "test:counter:failed")
				args := cmd.Args()
				if len(args) != 10 || args[7] != int64(8) || args[9].(int64)-args[8].(int64) != tc.delta {
					t.Fatalf("invalid retry lease arguments %v", args)
				}
				return tc.err
			}})
			err := store.Fail(t.Context(), &contracts.FailRequest{TaskID: 8, RetryWait: tc.wait})
			if !errors.Is(err, tc.err) || calls != 1 {
				t.Fatalf("fail result = %v, want %v, script calls=%d", err, tc.err, calls)
			}
		})
	}
}

func TestRedisPermanentFailureArchivesWithoutRequeueing(t *testing.T) {
	archiveErr := errors.New("archive temporarily unavailable")
	for _, tc := range []struct {
		name  string
		reply error
	}{
		{"success", nil},
		{"storage failure", archiveErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			store := redisQueueFixture(t, queueRedisHook{command: func(cmd redis.Cmder) error {
				if cmd.Name() != "evalsha" {
					return testRedisTask(cmd)
				}
				calls++
				requireRedisScript(t, cmd, archiveScript.Hash(), "test:task:8", "test:archived:8", "test:idx:active",
					"test:idx:unleased", "test:idx:leased", "test:idx:archived", "test:counter:archived", "test:data:5", "test:counter:failed")
				if args := cmd.Args(); len(args) != 16 || !reflect.DeepEqual(args[12:15], []any{int64(8), contracts.ResultFailure, int64(0)}) {
					return fmt.Errorf("unexpected terminal failure metadata %v", args)
				}
				return tc.reply
			}})
			err := store.Fail(t.Context(), &contracts.FailRequest{TaskID: 8, Permanent: true})
			if !errors.Is(err, tc.reply) || calls != 1 {
				t.Fatalf("archive result = %v, want %v, script calls=%d", err, tc.reply, calls)
			}
		})
	}
}
