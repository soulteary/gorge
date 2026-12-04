package taskqueue

import (
	"context"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/soulteary/gorge/go/internal/contracts"
)

type queueRedisHook struct {
	command  func(redis.Cmder) error
	pipeline func([]redis.Cmder) error
}

func (queueRedisHook) DialHook(redis.DialHook) redis.DialHook {
	return func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("Redis queue fixture does not use network connections")
	}
}

func (h queueRedisHook) ProcessHook(redis.ProcessHook) redis.ProcessHook {
	return func(_ context.Context, command redis.Cmder) error {
		if h.command == nil {
			return fmt.Errorf("unexpected Redis command %v", command.Args())
		}
		return h.command(command)
	}
}

func (h queueRedisHook) ProcessPipelineHook(redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(_ context.Context, commands []redis.Cmder) error {
		if h.pipeline == nil {
			return errors.New("unexpected Redis pipeline")
		}
		return h.pipeline(commands)
	}
}

func redisQueueFixture(t *testing.T, hook queueRedisHook) *RedisStore {
	t.Helper()
	client := redis.NewClient(&redis.Options{})
	client.AddHook(hook)
	store := &RedisStore{rdb: client, prefix: "test:", leaseDuration: 60, retryWait: 30}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func TestRedisQueueEnqueueIndexesDelayedAndReadyTasks(t *testing.T) {
	for _, delayed := range []bool{false, true} {
		t.Run(fmt.Sprintf("delayed %t", delayed), func(t *testing.T) {
			req := &contracts.EnqueueRequest{TaskClass: "Indexer", Data: `{"id":11}`, ObjectPHID: "PHID-TASK-11"}
			index := "test:idx:unleased"
			score := activeScore(contracts.PriorityDefault, 8)
			if delayed {
				expire := time.Now().Add(time.Minute).Unix()
				req.DelayUntil = &expire
				index, score = "test:idx:leased", float64(expire)
			}
			store := redisQueueFixture(t, queueRedisHook{
				command: redisCounterFixture(t),
				pipeline: func(commands []redis.Cmder) error {
					verifyRedisEnqueuePipeline(t, commands, req, index, score)
					return nil
				},
			})
			got, err := store.Enqueue(t.Context(), req)
			if err != nil || got.ID != 8 || got.DataID != 5 || got.ObjectPHID != req.ObjectPHID || !reflect.DeepEqual(got.LeaseExpires, req.DelayUntil) {
				t.Fatalf("enqueue = %+v, %v", got, err)
			}
		})
	}
}

func redisCounterFixture(t *testing.T) func(redis.Cmder) error {
	t.Helper()
	return func(cmd redis.Cmder) error {
		v := cmd.(*redis.IntCmd)
		switch cmd.Args()[1] {
		case "test:next_data_id":
			v.SetVal(5)
		case "test:next_task_id":
			v.SetVal(8)
		default:
			t.Errorf("unexpected counter command %v", cmd.Args())
		}
		return nil
	}
}

func verifyRedisEnqueuePipeline(t *testing.T, commands []redis.Cmder, req *contracts.EnqueueRequest, index string, score float64) {
	t.Helper()
	var names []string
	for _, cmd := range commands {
		names = append(names, cmd.Name())
	}
	if !slices.Equal(names, []string{"multi", "set", "hset", "zadd", "zadd", "exec"}) {
		t.Fatalf("enqueue transaction = %v", names)
	}
	verifyRedisArgs(t, commands[1], "set", "test:data:5", req.Data)
	fields := redisHashFields(commands[2].Args())
	if fields["objectPHID"] != req.ObjectPHID || fields["dataID"] != "5" {
		t.Errorf("stored task fields = %v", fields)
	}
	verifyRedisArgs(t, commands[3], "zadd", "test:idx:active", activeScore(contracts.PriorityDefault, 8), int64(8))
	verifyRedisArgs(t, commands[4], "zadd", index, score, int64(8))
}

func redisHashFields(args []any) map[string]string {
	fields := make(map[string]string)
	for i := 2; i+1 < len(args); i += 2 {
		fields[fmt.Sprint(args[i])] = fmt.Sprint(args[i+1])
	}
	return fields
}

func verifyRedisArgs(t *testing.T, cmd redis.Cmder, args ...any) {
	t.Helper()
	if !reflect.DeepEqual(cmd.Args(), args) {
		t.Errorf("Redis command = %v, want %v", cmd.Args(), args)
	}
}

func testRedisTask(command redis.Cmder) error {
	switch cmd := command.(type) {
	case *redis.MapStringStringCmd:
		switch cmd.Args()[1] {
		case "test:task:8":
			cmd.SetVal(map[string]string{"id": "8", "taskClass": "Indexer", "dataID": "5", "priority": "100", "leaseOwner": "worker", "leaseExpires": "100000", "failureTime": "99800"})
		case "test:task:9":
			cmd.SetVal(map[string]string{})
		default:
			return fmt.Errorf("unexpected task hash %v", cmd.Args())
		}
	case *redis.StringCmd:
		cmd.SetVal(`{"id":11}`)
	default:
		return fmt.Errorf("unexpected task field command %v", command.Args())
	}
	return nil
}

func TestRedisQueueLeasePassesClassesAndLoadsResults(t *testing.T) {
	store := redisQueueFixture(t, queueRedisHook{
		command: func(command redis.Cmder) error {
			if command.Name() != "evalsha" {
				return testRedisTask(command)
			}
			args := command.Args()
			requireRedisScript(t, command, leaseScript.Hash(), "test:idx:unleased", "test:idx:leased")
			if args[5] != 1 || args[6] != "worker" || args[7].(int64)-args[8].(int64) != 60 || args[9] != "test:task:" {
				t.Errorf("lease script arguments = %v", args)
			}
			if !reflect.DeepEqual(args[10:], []any{2, "Indexer", "Webhook"}) {
				t.Errorf("lease class filters = %v", args[10:])
			}
			command.(*redis.Cmd).SetVal([]any{"9", "8"})
			return nil
		},
	})
	got, err := store.Lease(t.Context(), 0, "worker", []string{"Indexer", "Webhook"})
	if err != nil || len(got) != 1 {
		t.Fatalf("lease = %+v, %v", got, err)
	}
	if task := got[0]; task.ID != 8 || task.Data != `{"id":11}` || task.LeaseOwner != "worker" || task.FailureTime == nil || *task.FailureTime != 99800 {
		t.Fatalf("leased task = %+v", task)
	}
}

func requireRedisScript(t *testing.T, c redis.Cmder, hash string, keys ...string) {
	t.Helper()
	want := []any{"evalsha", hash, len(keys)}
	for _, key := range keys {
		want = append(want, key)
	}
	args := c.Args()
	if len(args) < len(want) || !reflect.DeepEqual(args[:len(want)], want) {
		t.Fatalf("script = %v, want prefix %v", args, want)
	}
}

func TestRedisQueueArchiveUsesTaskAndDataKeys(t *testing.T) {
	store := redisQueueFixture(t, queueRedisHook{
		command: func(command redis.Cmder) error {
			if command.Name() != "evalsha" {
				return testRedisTask(command)
			}
			requireRedisScript(t, command, archiveScript.Hash(), "test:task:8", "test:archived:8", "test:idx:active",
				"test:idx:unleased", "test:idx:leased", "test:idx:archived", "test:counter:archived", "test:data:5", "test:counter:failed")
			if args := command.Args()[12:15]; !reflect.DeepEqual(args, []any{int64(8), contracts.ResultSuccess, int64(37)}) {
				t.Errorf("archive metadata = %v", args)
			}
			return nil
		},
	})
	result, err := store.Complete(t.Context(), 8, 37)
	if err != nil || result.ID != 8 || result.Data != `{"id":11}` || result.Result != contracts.ResultSuccess || result.Duration != 37 || result.ArchivedEpoch == nil {
		t.Fatalf("complete = %+v, %v", result, err)
	}
}

func TestRedisQueueStatsAndListActive(t *testing.T) {
	store := redisQueueFixture(t, queueRedisHook{
		command: func(cmd redis.Cmder) error {
			if cmd.Name() == "zrange" {
				verifyRedisArgs(t, cmd, "zrange", "test:idx:active", int64(3), int64(102))
				cmd.(*redis.StringSliceCmd).SetVal([]string{"8", "9"})
				return nil
			}
			return testRedisTask(cmd)
		},
		pipeline: func(commands []redis.Cmder) error {
			if len(commands) != 4 {
				t.Fatalf("stats pipeline = %v", commands)
			}
			verifyRedisArgs(t, commands[0], "zcard", "test:idx:active")
			verifyRedisArgs(t, commands[1], "zcard", "test:idx:leased")
			verifyRedisArgs(t, commands[2], "get", "test:counter:archived")
			verifyRedisArgs(t, commands[3], "get", "test:counter:failed")
			commands[0].(*redis.IntCmd).SetVal(17)
			commands[1].(*redis.IntCmd).SetVal(9)
			commands[2].(*redis.StringCmd).SetVal("31")
			return redis.Nil
		},
	})
	if got, err := store.Stats(t.Context()); err != nil || *got != (contracts.QueueStats{ActiveCount: 17, LeasedCount: 9, ArchivedCount: 31}) {
		t.Fatalf("stats = %+v, %v", got, err)
	}
	if got, err := store.ListActive(t.Context(), 0, 3); err != nil || len(got) != 1 || got[0].ID != 8 {
		t.Fatalf("list active = %+v, %v", got, err)
	}
}
