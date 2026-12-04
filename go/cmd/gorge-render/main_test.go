package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestRenderStartupWiresDiffOnlyWhenConfigured(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(strconv.FormatBool(enabled), func(t *testing.T) {
			t.Setenv("GORGE_CONFIG_FILE", "")
			t.Setenv("GORGE_SERVICE_TOKEN", "render-fixture")
			t.Setenv("GORGE_RENDER_ENABLE_DIFF", strconv.FormatBool(enabled))
			diffStatus := 404
			if enabled {
				diffStatus = 400
			}
			if err := run(func(srv *httpx.Server) error {
				for _, tc := range []struct {
					method, path, token string
					status              int
				}{
					{http.MethodGet, "/readyz", "", 200},
					{http.MethodGet, "/api/highlight/languages", "", 401},
					{http.MethodGet, "/api/highlight/languages", "render-fixture", 200},
					{http.MethodPost, "/api/diff/generate", "render-fixture", diffStatus},
				} {
					req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("{"))
					req.Header.Set("X-Service-Token", tc.token)
					req.Header.Set("Content-Type", "application/json")
					resp, err := srv.App().Test(req)
					if err != nil {
						return err
					}
					if err := resp.Body.Close(); err != nil {
						return err
					}
					if resp.StatusCode != tc.status {
						t.Fatalf("%s: HTTP %d, want %d", tc.path, resp.StatusCode, tc.status)
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRenderStartupRejectsUnreadableConfig(t *testing.T) {
	t.Setenv("GORGE_CONFIG_FILE", filepath.Join(t.TempDir(), "missing.json"))
	if err := run(func(*httpx.Server) error { t.Fatal("serve attempted with invalid settings"); return nil }); err == nil {
		t.Fatal("missing config accepted")
	}
}
