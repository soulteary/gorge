package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
	"github.com/soulteary/gorge/go/internal/taskqueue"
)

type queueStartupStore struct {
	taskqueue.Store
	ready  error
	closed bool
}

func (s *queueStartupStore) Ready(context.Context) error { return s.ready }
func (s *queueStartupStore) Close() error {
	s.closed = true
	return nil
}

func TestTaskQueueStartupClosesStoreAfterServing(t *testing.T) {
	t.Setenv("GORGE_TASKQUEUE_BACKEND", "redis")
	t.Setenv("GORGE_TASKQUEUE_SCHEDULER_ENABLED", "false")
	t.Setenv("GORGE_SERVICE_TOKEN", "fixture")
	store := &queueStartupStore{ready: errors.New("Redis unavailable")}
	stopped := errors.New("listener stopped")
	err := run(func(cfg *taskqueue.Config) (taskqueue.Store, error) {
		if cfg.Backend != "redis" {
			t.Fatalf("opened backend %s", cfg.Backend)
		}
		return store, nil
	}, func(srv *httpx.Server) error {
		for _, tc := range []struct {
			path   string
			status int
		}{
			{"/healthz", http.StatusOK},
			{"/readyz", http.StatusServiceUnavailable},
			{"/api/queue/meta", http.StatusUnauthorized},
		} {
			resp, err := srv.App().Test(httptest.NewRequest(http.MethodGet, tc.path, nil))
			if err != nil {
				return err
			}
			if err := resp.Body.Close(); err != nil {
				return err
			}
			if resp.StatusCode != tc.status {
				t.Errorf("%s returned %d, want %d", tc.path, resp.StatusCode, tc.status)
			}
		}
		return stopped
	})
	if !errors.Is(err, stopped) || !store.closed {
		t.Fatalf("run returned %v, closed=%v", err, store.closed)
	}
}

func TestTaskQueueStartupRejectsInvalidSchedulerAndBackend(t *testing.T) {
	t.Setenv("GORGE_TASKQUEUE_BACKEND", "redis")
	t.Setenv("GORGE_TASKQUEUE_SCHEDULER_ENABLED", "true")
	serve := func(*httpx.Server) error { t.Fatal("invalid queue started serving"); return nil }
	store := &queueStartupStore{}
	err := run(func(*taskqueue.Config) (taskqueue.Store, error) { return store, nil }, serve)
	if err == nil || !strings.Contains(err.Error(), "scheduler requires MySQL") || !store.closed {
		t.Fatalf("run returned %v, closed=%v", err, store.closed)
	}
	broken := errors.New("bad backend settings")
	err = run(func(*taskqueue.Config) (taskqueue.Store, error) { return nil, broken }, serve)
	if !errors.Is(err, broken) {
		t.Fatalf("opening the backend returned %v, want %v", err, broken)
	}
}
