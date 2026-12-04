package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/soulteary/gorge/go/internal/imagetransform"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestImageStartupRejectsInvalidConfiguration(t *testing.T) {
	t.Setenv("GORGE_IMAGE_MEME_FONT", "")
	for _, tc := range []struct {
		name, token, fontPath, want string
		openErr                     error
	}{
		{name: "missing service token", want: "requires GORGE_SERVICE_TOKEN"},
		{name: "missing image policy", token: "fixture", want: "initialization failed", openErr: os.ErrNotExist},
		{name: "missing custom font", token: "fixture", fontPath: filepath.Join(t.TempDir(), "missing.ttf"), want: "invalid meme font"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GORGE_SERVICE_TOKEN", tc.token)
			t.Setenv("GORGE_IMAGE_MEME_FONT", tc.fontPath)
			opened := false
			err := run(func(string, string, int, time.Duration) (*imagetransform.Service, error) {
				opened = true
				return &imagetransform.Service{}, tc.openErr
			}, func(*httpx.Server) error {
				t.Fatal("invalid configuration started HTTP server")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) || opened != (tc.token != "") {
				t.Fatalf("startup error = %v, opened image runtime = %t", err, opened)
			}
		})
	}
}

func TestImageStartupExposesAuthenticatedCapabilities(t *testing.T) {
	t.Setenv("GORGE_SERVICE_TOKEN", "fixture")
	t.Setenv("GORGE_IMAGE_BINARY", "image-fixture")
	t.Setenv("GORGE_IMAGE_POLICY_DIR", "/fixture/policy")
	t.Setenv("GORGE_IMAGE_CONCURRENCY", "3")
	t.Setenv("GORGE_IMAGE_TIMEOUT_SEC", "4")
	t.Setenv("GORGE_IMAGE_MEME_FONT", "")
	want := errors.New("http listener stopped")
	err := run(func(binary, policy string, concurrence int, timeout time.Duration) (*imagetransform.Service, error) {
		if binary != "image-fixture" || policy != "/fixture/policy" || concurrence != 3 || timeout != 4*time.Second {
			t.Fatalf("image runtime settings = %q %q %d %s", binary, policy, concurrence, timeout)
		}
		return &imagetransform.Service{BackendRevision: "fixture-v1"}, nil
	}, func(server *httpx.Server) error {
		assertImageCapabilities(t, server, "", http.StatusUnauthorized, "")
		assertImageCapabilities(t, server, "fixture", http.StatusOK, "fixture-v1")
		return want
	})
	if !errors.Is(err, want) {
		t.Fatalf("startup error = %v, want %v", err, want)
	}
}

func assertImageCapabilities(t *testing.T, server *httpx.Server, token string, status int, revision string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/image/capabilities", nil)
	if token != "" {
		req.Header.Set("X-Service-Token", token)
	}
	resp, err := server.App().Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != status {
		t.Errorf("capabilities status = %d, want %d", resp.StatusCode, status)
	}
	if revision == "" {
		return
	}
	var envelope struct {
		Data struct {
			BackendRevision string `json:"backendRevision"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data.BackendRevision != revision {
		t.Fatalf("backend revision = %q, want %q", envelope.Data.BackendRevision, revision)
	}
}
