package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestNotificationStartupSeparatesClientAndAdminPorts(t *testing.T) {
	config := `{
		"servers": [{"type":"client","port":22280,"listen":"127.0.0.1"},{"type":"admin","port":22281,"listen":"127.0.0.1"}],
		"cluster": [{"host":"127.0.0.1","port":22282,"protocol":"http"}]
	}`
	path := filepath.Join(t.TempDir(), "notification.json")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORGE_NOTIFICATION_CONFIG_FILE", path)
	var stderr bytes.Buffer
	if err := run(&stderr, func(servers ...*httpx.Server) error {
		if len(servers) != 2 {
			return fmt.Errorf("startup configured %d ports", len(servers))
		}
		for _, tc := range []struct {
			index  int
			path   string
			status int
		}{
			{0, "/", 501}, {1, "/", 200}, {1, "/status/", 200},
		} {
			resp, err := servers[tc.index].App().Test(httptest.NewRequest(http.MethodGet, tc.path, nil))
			if err != nil {
				return err
			}
			if err := resp.Body.Close(); err != nil {
				return err
			}
			if resp.StatusCode != tc.status {
				return fmt.Errorf("port %d %s returned %d, want %d", tc.index, tc.path, resp.StatusCode, tc.status)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stderr.String(), "gorge-notification: fingerprint ") {
		t.Fatalf("startup log = %q", stderr.String())
	}
}

func TestNotificationStartupRejectsUnreadableConfig(t *testing.T) {
	t.Setenv("GORGE_NOTIFICATION_CONFIG_FILE", filepath.Join(t.TempDir(), "missing.json"))
	if err := run(io.Discard, func(...*httpx.Server) error { t.Fatal("serve attempted without configuration"); return nil }); err == nil {
		t.Fatal("missing config accepted")
	}
}
