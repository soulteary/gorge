package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
	"github.com/soulteary/gorge/go/internal/webhook"
)

type lifecycleStore struct {
	webhook.Store
	pollStarted, pollStopped chan struct{}
	pollOnce                 sync.Once
	closedAfterPoll          bool
	readyErr                 error
}

func (s *lifecycleStore) FetchClaimable(ctx context.Context, _ webhook.ClaimQuery) ([]*webhook.Request, error) {
	s.pollOnce.Do(func() {
		close(s.pollStarted)
		<-ctx.Done()
		close(s.pollStopped)
	})
	return nil, nil
}

func (s *lifecycleStore) Ready(context.Context) error { return s.readyErr }

func (s *lifecycleStore) Close() error {
	select {
	case <-s.pollStopped:
		s.closedAfterPoll = true
	default:
	}
	return nil
}

func TestWebhookStopsPollingBeforeClosingStore(t *testing.T) {
	t.Setenv("GORGE_WEBHOOK_POLL_INTERVAL_MS", "1")
	t.Setenv("GORGE_SERVICE_TOKEN", "fixture-token")
	store := &lifecycleStore{
		pollStarted: make(chan struct{}), pollStopped: make(chan struct{}), readyErr: errors.New("database unavailable"),
	}
	want := errors.New("listener stopped")
	err := run(func(cfg *webhook.Config) (webhook.Store, error) {
		if cfg.ServiceToken != "fixture-token" || cfg.PollIntervalMs != 1 {
			t.Fatalf("unexpected configuration: %#v", cfg)
		}
		return store, nil
	}, func(server *httpx.Server) error {
		select {
		case <-store.pollStarted:
		case <-time.After(5 * time.Second):
			return errors.New("dispatcher did not start polling")
		}
		assertWebhookProbe(t, server, "/healthz", http.StatusOK)
		assertWebhookProbe(t, server, "/readyz", http.StatusServiceUnavailable)
		assertWebhookProbe(t, server, "/api/webhook/stats", http.StatusUnauthorized)
		return want
	})
	if !errors.Is(err, want) || !store.closedAfterPoll {
		t.Fatalf("run error = %v, closed after poll = %t", err, store.closedAfterPoll)
	}
}

func assertWebhookProbe(t *testing.T, server *httpx.Server, path string, status int) {
	t.Helper()
	response, err := server.App().Test(httptest.NewRequest(http.MethodGet, path, nil))
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != status {
		t.Errorf("%s returned %d, want %d", path, response.StatusCode, status)
	}
}

func TestWebhookReturnsDatabaseConfigurationError(t *testing.T) {
	want := errors.New("invalid database settings")
	err := run(func(*webhook.Config) (webhook.Store, error) { return nil, want }, func(*httpx.Server) error {
		t.Fatal("served with an invalid store")
		return nil
	})
	if !errors.Is(err, want) {
		t.Fatalf("run error = %v, want %v", err, want)
	}
}
