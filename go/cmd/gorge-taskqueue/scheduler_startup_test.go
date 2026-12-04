package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestTaskQueueSchedulerKeepsLivenessWithUnavailableStorage(t *testing.T) {
	// Reserve a local endpoint without serving MySQL. Connections stay local
	// and close immediately so readiness does not depend on a free port.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	defer func() { _ = listener.Close(); <-accepted }()
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	t.Setenv("GORGE_TASKQUEUE_BACKEND", "mysql")
	t.Setenv("GORGE_TASKQUEUE_MYSQL_HOST", "127.0.0.1")
	t.Setenv("GORGE_TASKQUEUE_MYSQL_PORT", port)
	t.Setenv("GORGE_TASKQUEUE_SCHEDULER_ENABLED", "true")
	t.Setenv("GORGE_TASKQUEUE_SCHEDULER_CONDUIT_URI", "http://"+listener.Addr().String())
	t.Setenv("GORGE_TASKQUEUE_SCHEDULER_CONDUIT_TOKEN", "fixture-token")
	stopped := errors.New("stop the fixture server")
	runErr := run(newStore, func(srv *httpx.Server) error {
		expectSchedulerHTTPStatus(t, srv, "/healthz", http.StatusOK)
		expectSchedulerHTTPStatus(t, srv, "/readyz", http.StatusServiceUnavailable)
		return stopped
	})
	if !errors.Is(runErr, stopped) {
		t.Fatalf("startup returned %v, want %v", runErr, stopped)
	}
}

func expectSchedulerHTTPStatus(t *testing.T, srv *httpx.Server, path string, want int) {
	t.Helper()
	r, err := srv.App().Test(httptest.NewRequest(http.MethodGet, path, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != want {
		t.Fatalf("%s returned %d, want %d", path, r.StatusCode, want)
	}
}
