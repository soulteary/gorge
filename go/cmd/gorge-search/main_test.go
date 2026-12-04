package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func writeSearchCommandConfig(t *testing.T, contents string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "search.json")
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORGE_SEARCH_CONFIG_FILE", path)
}

func TestSearchStartupCanReportLiveButNotReadyWithoutBackends(t *testing.T) {
	writeSearchCommandConfig(t, `{"listenAddr":"127.0.0.1:0","serviceToken":"search-fixture"}`)
	if err := run(func(srv *httpx.Server) error {
		for _, tc := range []struct {
			method, path string
			status       int
		}{
			{http.MethodGet, "/healthz", 200},
			{http.MethodGet, "/readyz", 503},
			{http.MethodPost, "/api/search/query", 401},
			{http.MethodGet, "/api/search/projections/capabilities", 404},
		} {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.status == http.StatusNotFound {
				req.Header.Set("X-Service-Token", "search-fixture")
			}
			resp, err := srv.App().Test(req)
			if err != nil {
				return err
			}
			if err := resp.Body.Close(); err != nil {
				return err
			}
			if resp.StatusCode != tc.status {
				t.Fatalf("%s %s returned %d, want %d", tc.method, tc.path, resp.StatusCode, tc.status)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSearchStartupRejectsInvalidProjectionBeforeServing(t *testing.T) {
	writeSearchCommandConfig(t, `{"projection":{"namespace":"default"}}`)
	if err := run(func(*httpx.Server) error { t.Fatal("server started before projection validation"); return nil }); err == nil || !strings.Contains(err.Error(), "control DSN and service token") {
		t.Fatalf("startup result = %v", err)
	}
}
