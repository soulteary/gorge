package taskqueue

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/soulteary/gorge/go/internal/contracts"
)

func redisOperationsStatsFixture(t *testing.T, commands []redis.Cmder) error {
	t.Helper()
	if len(commands) != 4 {
		return fmt.Errorf("stats pipeline has %d commands", len(commands))
	}
	verifyRedisArgs(t, commands[0], "zcard", "test:idx:active")
	verifyRedisArgs(t, commands[1], "zcard", "test:idx:leased")
	verifyRedisArgs(t, commands[2], "get", "test:counter:archived")
	verifyRedisArgs(t, commands[3], "get", "test:counter:failed")
	commands[0].(*redis.IntCmd).SetVal(4)
	commands[1].(*redis.IntCmd).SetVal(2)
	commands[2].(*redis.StringCmd).SetVal("5")
	commands[3].(*redis.StringCmd).SetVal("3")
	return nil
}

func TestRedisOperationsDeduplicatesKeysAndMarksMissingMemory(t *testing.T) {
	var scans int
	var measured []string
	store := redisQueueFixture(t, queueRedisHook{
		pipeline: func(cmds []redis.Cmder) error { return redisOperationsStatsFixture(t, cmds) },
		command: func(cmd redis.Cmder) error {
			switch cmd.Name() {
			case "scan":
				scans++
				switch scans {
				case 1:
					verifyRedisArgs(t, cmd, "scan", uint64(0), "match", "test:*", "count", int64(256))
					cmd.(*redis.ScanCmd).SetVal([]string{"test:task:1", "other:task:1", "test:inbox:notice"}, 8)
				case 2:
					verifyRedisArgs(t, cmd, "scan", uint64(8), "match", "test:*", "count", int64(256))
					cmd.(*redis.ScanCmd).SetVal([]string{"test:task:1", "test:inbox:read"}, 0)
				default:
					return fmt.Errorf("unexpected scan %d", scans)
				}
			case "memory":
				key := cmd.Args()[2].(string)
				measured = append(measured, key)
				if key == "test:inbox:notice" {
					return redis.Nil
				}
				cmd.(*redis.IntCmd).SetVal(128)
			case "zcard":
				verifyRedisArgs(t, cmd, "zcard", "test:idx:archived")
				cmd.(*redis.IntCmd).SetVal(8)
			default:
				return fmt.Errorf("unexpected command %v", cmd.Args())
			}
			return nil
		},
	})
	got, err := store.Operations(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(measured, []string{"test:task:1", "test:inbox:notice", "test:inbox:read"}) {
		t.Fatalf("measured keys = %v", measured)
	}
	for key, want := range map[string]any{
		"backend": "redis", "physicalIdentityState": "not_proven", "examinedKeys": int64(3),
		"inboxRecords": int64(2), "approximateMemoryBytes": int64(256), "archivedIndexRecords": int64(8),
		"memoryIncomplete": true, "truncated": false,
	} {
		if got[key] != want {
			t.Errorf("inventory %s = %v, want %v", key, got[key], want)
		}
	}
	if identity, ok := got["configuredBackendIdentity"].(string); !ok || len(identity) != 64 {
		t.Fatalf("inventory identity = %+v", got)
	}
	wantStats := contracts.QueueStats{ActiveCount: 4, LeasedCount: 2, ArchivedCount: 5, FailedCount: 3}
	if stats, ok := got["stats"].(*contracts.QueueStats); !ok || *stats != wantStats {
		t.Fatalf("queue statistics = %+v", got["stats"])
	}
}

func TestRedisOperationsPropagatesInventoryFailures(t *testing.T) {
	for _, phase := range []string{"stats pipeline", "scan", "zcard"} {
		t.Run(phase, func(t *testing.T) {
			failure := errors.New("fixture communication failed")
			store := redisQueueFixture(t, queueRedisHook{
				pipeline: func(cmds []redis.Cmder) error {
					if phase == "stats pipeline" {
						return failure
					}
					return redisOperationsStatsFixture(t, cmds)
				},
				command: func(cmd redis.Cmder) error {
					if cmd.Name() == phase {
						return failure
					}
					if scan, ok := cmd.(*redis.ScanCmd); ok {
						scan.SetVal(nil, 0)
						return nil
					}
					return fmt.Errorf("unexpected command %v", cmd.Args())
				},
			})
			if got, err := store.Operations(t.Context()); got != nil || !errors.Is(err, failure) {
				t.Fatalf("operation = %+v, %v", got, err)
			}
		})
	}
}
