package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func TestSearchStartupPropagatesConfigAndBackendErrors(t *testing.T) {
	for _, tc := range []struct {
		name, config, want string
	}{
		{"missing config", "", "failed to load config"},
		{"invalid config", `{oops`, "failed to load config"},
		{"invalid backend options", `{"backends":[{"type":"test","options":{"fail":"bad-operation"}}]}`, "failed to initialise backends"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.config == "" {
				t.Setenv("GORGE_SEARCH_CONFIG_FILE", filepath.Join(t.TempDir(), "missing.json"))
			} else {
				writeSearchCommandConfig(t, tc.config)
			}
			err := run(func(*httpx.Server) error {
				t.Fatal("server started with invalid configuration")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("startup error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestSearchStartupReturnsServingError(t *testing.T) {
	writeSearchCommandConfig(t, `{"listenAddr":"127.0.0.1:0"}`)
	want := errors.New("fixture server stopped")
	if err := run(func(*httpx.Server) error { return want }); !errors.Is(err, want) {
		t.Fatalf("run error = %v, want %v", err, want)
	}
}
