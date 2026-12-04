package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestDatabaseAPIBootRejectsInvalidClusterFile(t *testing.T) {
	t.Setenv("GORGE_DB_CONFIG_FILE", filepath.Join(t.TempDir(), "missing.json"))
	err := run(func(*httpx.Server) error { t.Fatal("started before validating the topology"); return nil })
	if err == nil || !strings.Contains(err.Error(), "failed to load the cluster configuration") {
		t.Fatalf("startup = %v", err)
	}
}

func TestDatabaseAPIReportsTopologyWithoutConnecting(t *testing.T) {
	t.Setenv("GORGE_SERVICE_TOKEN", "fixture")
	t.Setenv("GORGE_DB_NAMESPACE", "single")
	t.Setenv("GORGE_DB_MYSQL_HOST", "127.0.0.1")
	for _, tc := range []struct {
		mode, namespace string
	}{
		{"single-node", "single"}, {"file", "from-file"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			path := ""
			if tc.mode == "file" {
				path = filepath.Join(t.TempDir(), "cluster.json")
				cfg := `{"storage.default-namespace":"from-file","cluster.databases":[{"host":"unused.example.test","role":"master"}]}`
				if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("GORGE_DB_CONFIG_FILE", path)
			stopped := errors.New("listener stopped")
			err := run(func(srv *httpx.Server) error {
				assertDatabaseAPIStartupResponse(t, srv, "/healthz", "", http.StatusOK)
				assertDatabaseAPIStartupResponse(t, srv, "/api/db/meta", "", http.StatusUnauthorized)
				body := assertDatabaseAPIStartupResponse(t, srv, "/api/db/meta", "fixture", http.StatusOK)
				if !strings.Contains(body, `"topologySource":"`+tc.mode+`"`) || !strings.Contains(body, `"namespace":"`+tc.namespace+`"`) {
					t.Fatalf("metadata = %s", body)
				}
				return stopped
			})
			if !errors.Is(err, stopped) {
				t.Fatalf("run = %v, want listener error", err)
			}
		})
	}
}

func assertDatabaseAPIStartupResponse(t *testing.T, srv *httpx.Server, path, token string, status int) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("X-Service-Token", token)
	resp, err := srv.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status {
		t.Fatalf("%s = %d %s, want %d: %v", path, resp.StatusCode, body, status, err)
	}
	return string(body)
}
