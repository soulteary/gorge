package taskqueue

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type recoveringScheduleStore struct {
	scheduleTestStore
	checks atomic.Int32
	ticks  atomic.Int32
}

func (s *recoveringScheduleStore) ScheduleReady(context.Context) error {
	if s.checks.Add(1) == 1 {
		return errors.New("scheduler SQL schema is starting")
	}
	return nil
}

func (s *recoveringScheduleStore) ScheduleCandidates(ctx context.Context, limit int) ([]ScheduleSnapshot, error) {
	s.ticks.Add(1)
	return s.scheduleTestStore.ScheduleCandidates(ctx, limit)
}

func TestSchedulerDoesNotPlanUntilReadinessRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &recoveringScheduleStore{}
		scheduler := &Scheduler{Store: store, Source: scheduleTestSource{}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			scheduler.Run(ctx)
		}()
		synctest.Wait()
		if checks, ticks := store.checks.Load(), store.ticks.Load(); checks != 1 || ticks != 0 {
			t.Fatalf("unready cycle checked %d and planned %d times", checks, ticks)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		cancel()
		<-done
		if store.checks.Load() != 2 || store.ticks.Load() != 1 || !reflect.DeepEqual(store.applied, []int64{2}) || !reflect.DeepEqual(store.failures, []int64{1}) {
			t.Fatalf("recovered scheduler state = %+v", store)
		}
	})
}
