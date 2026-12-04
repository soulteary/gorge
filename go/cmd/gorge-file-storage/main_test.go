package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func resetStorageEnvironment(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"GORGE_FILE_MYSQL_HOST", "GORGE_FILE_LOCAL_DISK_PATH", "GORGE_FILE_S3_BUCKET",
		"GORGE_FILE_DELETION_DSN", "GORGE_FILE_UPLOAD_ROOT", "GORGE_SERVICE_TOKEN",
	} {
		t.Setenv(name, "")
	}
	t.Setenv("GORGE_FILE_NAMESPACE", "phorge")
}

func TestStorageStartupRejectsInvalidDependencies(t *testing.T) {
	resetStorageEnvironment(t)
	badRoot := filepath.Join(t.TempDir(), "existing-file")
	if err := os.WriteFile(badRoot, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, setting, value, token, want string
	}{
		{"non-directory storage", "GORGE_FILE_LOCAL_DISK_PATH", badRoot, "", "initialise the storage backends"},
		{"anonymous uploads", "GORGE_FILE_UPLOAD_ROOT", t.TempDir(), "", "uploads require a service token"},
		{"non-directory uploads", "GORGE_FILE_UPLOAD_ROOT", badRoot, "fixture", "not a directory"},
		{"wrong deletion namespace", "GORGE_FILE_DELETION_DSN", "fixture@tcp(127.0.0.1:1)/other_file", "fixture", "must match the configured file namespace"},
		{"anonymous deletions", "GORGE_FILE_DELETION_DSN", "fixture@tcp(127.0.0.1:1)/phorge_file", "", "deletion consumer requires a service token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.setting, tc.value)
			t.Setenv("GORGE_SERVICE_TOKEN", tc.token)
			err := run(func(*httpx.Server) error { t.Fatal("invalid storage started serving"); return nil })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run returned %v, want %q", err, tc.want)
			}
		})
	}
}

func TestStorageStartupRegistersReadinessAndLifecycleRoutes(t *testing.T) {
	resetStorageEnvironment(t)
	t.Setenv("GORGE_SERVICE_TOKEN", "fixture")
	for _, tc := range []struct {
		name  string
		ready int
	}{
		{"unconfigured", http.StatusServiceUnavailable},
		{"local disk", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.ready == http.StatusOK {
				t.Setenv("GORGE_FILE_LOCAL_DISK_PATH", t.TempDir())
				t.Setenv("GORGE_FILE_UPLOAD_ROOT", t.TempDir())
			}
			stopped := errors.New("test listener stopped")
			err := run(func(srv *httpx.Server) error {
				assertStorageStatus(t, srv, "/healthz", "", http.StatusOK)
				assertStorageStatus(t, srv, "/readyz", "", tc.ready)
				assertStorageStatus(t, srv, "/api/file/lifecycle/meta", "", http.StatusUnauthorized)
				assertStorageStatus(t, srv, "/api/file/lifecycle/meta", "fixture", http.StatusOK)
				return stopped
			})
			if !errors.Is(err, stopped) {
				t.Fatalf("run returned %v, want listener error", err)
			}
		})
	}
}

func assertStorageStatus(t *testing.T, srv *httpx.Server, path, token string, want int) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("X-Service-Token", token)
	}
	resp, err := srv.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want {
		t.Fatalf("%s returned %d, want %d", path, resp.StatusCode, want)
	}
}
