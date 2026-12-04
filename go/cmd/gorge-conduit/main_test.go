package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestGatewayStartupAppliesAuthenticationAndRateLimit(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/maniphest.search" {
			t.Errorf("upstream path = %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"data":[]},"error_code":null,"error_info":null}`))
	}))
	t.Cleanup(upstream.Close)
	t.Setenv("GORGE_CONFIG_FILE", "")
	t.Setenv("GORGE_SERVICE_TOKEN", "gateway-fixture")
	t.Setenv("GORGE_CONDUIT_UPSTREAM_URL", upstream.URL)
	t.Setenv("GORGE_CONDUIT_RATE_LIMIT_RPS", "1")
	t.Setenv("GORGE_CONDUIT_RATE_LIMIT_BURST", "1")
	if err := run(func(srv *httpx.Server) error {
		for _, tc := range []struct {
			token  string
			status int
		}{{"", 401}, {"gateway-fixture", 200}, {"gateway-fixture", 429}} {
			req := httptest.NewRequest(http.MethodPost, "/api/maniphest.search", strings.NewReader("params=%7B%7D"))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("X-Service-Token", tc.token)
			resp, err := srv.App().Test(req)
			if err != nil {
				return err
			}
			if err := resp.Body.Close(); err != nil {
				return err
			}
			if resp.StatusCode != tc.status {
				t.Fatalf("gateway HTTP %d, want %d", resp.StatusCode, tc.status)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", calls.Load())
	}
}

func TestGatewayStartupPropagatesConfigurationAndListenerErrors(t *testing.T) {
	t.Setenv("GORGE_CONFIG_FILE", filepath.Join(t.TempDir(), "missing.json"))
	if err := run(func(*httpx.Server) error { t.Fatal("serve attempted with invalid configuration"); return nil }); err == nil || !strings.Contains(err.Error(), "failed to load config") {
		t.Fatalf("startup result = %v", err)
	}
	t.Setenv("GORGE_CONFIG_FILE", "")
	bindFailure := errors.New("listener unavailable")
	if err := run(func(*httpx.Server) error { return bindFailure }); !errors.Is(err, bindFailure) {
		t.Fatalf("listener result = %v", err)
	}
}
