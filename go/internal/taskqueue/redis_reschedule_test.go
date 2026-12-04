package taskqueue

import (
	"errors"
	"reflect"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/soulteary/gorge/go/internal/contracts"
)

func TestRedisYieldWritesMatchingLeaseAndIndexWithMinimumDelay(t *testing.T) {
	var checks int
	store := redisQueueFixture(t, queueRedisHook{pipeline: func(commands []redis.Cmder) error {
		checks++
		assertYieldPipeline(t, commands)
		return nil
	}})
	if err := store.Yield(t.Context(), 21, 1); err != nil || checks != 1 {
		t.Fatalf("yield = %v, observed %d Redis operations", err, checks)
	}
}

func assertYieldPipeline(t *testing.T, commands []redis.Cmder) {
	t.Helper()
	if len(commands) != 5 || commands[0].Name() != "multi" || commands[4].Name() != "exec" {
		t.Fatalf("yield did not update the lease and indexes atomically: %v", commands)
	}
	lease := commands[1].Args()
	if lease[0] != "hset" || lease[1] != "test:task:21" {
		t.Fatalf("unexpected yield lease mutation %v", lease)
	}
	fields := make(map[string]any)
	for i := 2; i+1 < len(lease); i += 2 {
		fields[lease[i].(string)] = lease[i+1]
	}
	expiry, ok := fields["leaseExpires"].(int64)
	updated, okUpdated := fields["dateModified"].(int64)
	if fields["leaseOwner"] != contracts.YieldOwner || !ok || !okUpdated || expiry-updated != 5 {
		t.Fatalf("yield lease = %v", fields)
	}
	ready := commands[2].Args()
	if !reflect.DeepEqual(ready, []any{"zrem", "test:idx:unleased", int64(21)}) {
		t.Fatalf("unleased index mutation = %v", ready)
	}
	leased := commands[3].Args()
	if !reflect.DeepEqual(leased, []any{"zadd", "test:idx:leased", float64(expiry), int64(21)}) {
		t.Fatalf("leased index mutation = %v", leased)
	}
}

func TestRedisAwakenSkipsEmptyInputAndReturnsScriptResult(t *testing.T) {
	var checks int
	store := redisQueueFixture(t, queueRedisHook{command: func(cmd redis.Cmder) error {
		checks++
		args := cmd.Args()
		if cmd.Name() != "evalsha" || !reflect.DeepEqual(args[2:6], []any{2, "test:idx:leased", "test:idx:unleased", "test:task:"}) ||
			!reflect.DeepEqual(args[7:], []any{2, int64(21), int64(42)}) {
			t.Fatalf("unexpected awaken command %v", args)
		}
		cmd.(*redis.Cmd).SetVal(int64(1))
		return nil
	}})
	if n, err := store.Awaken(t.Context(), nil); err != nil || n != 0 || checks != 0 {
		t.Fatalf("empty awaken = %d, %v, script calls=%d", n, err, checks)
	}
	if n, err := store.Awaken(t.Context(), []int64{21, 42}); err != nil || n != 1 || checks != 1 {
		t.Fatalf("awaken = %d, %v, script calls=%d", n, err, checks)
	}
}

func TestRedisRenewReportsMissingTaskAfterScript(t *testing.T) {
	store := redisQueueFixture(t, queueRedisHook{command: func(cmd redis.Cmder) error {
		switch cmd.Name() {
		case "evalsha":
			if got := cmd.Args()[3]; got != "test:task:21" {
				t.Fatalf("renewed key = %v", got)
			}
			cmd.(*redis.Cmd).SetVal(int64(120))
		case "hgetall":
			if got := cmd.Args()[1]; got != "test:task:21" {
				t.Fatalf("loaded key = %v", got)
			}
			cmd.(*redis.MapStringStringCmd).SetVal(map[string]string{})
		default:
			t.Fatalf("unexpected command: %v", cmd.Args())
		}
		return nil
	}})
	req := &contracts.RenewRequest{ExecutionLease: contracts.ExecutionLease{TaskID: 21, LeaseOwner: "worker", LeaseExpires: 100}, Duration: 60}
	if result, err := store.Renew(t.Context(), req); result != nil || !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("renewal after concurrent removal = %+v, %v", result, err)
	}
}
