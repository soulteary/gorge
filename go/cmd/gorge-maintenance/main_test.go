package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaintenanceRejectsInvalidCommandsBeforeDatabaseOperations(t *testing.T) {
	for _, role := range []string{"CACHE", "CONDUIT", "DAEMON", "DIFFERENTIAL", "MULTIMETER"} {
		t.Setenv("GORGE_MAINTENANCE_"+role+"_DSN", "")
	}
	t.Setenv("GORGE_MAINTENANCE_CACHE_DSN", "user:pass@tcp(127.0.0.1:1)/cache")
	old := os.Args
	t.Cleanup(func() { os.Args = old })
	dir := t.TempDir()
	badExport := filepath.Join(dir, "bad-export.json")
	if err := os.WriteFile(badExport, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"list extra argument", "list takes no arguments", []string{"list", "cache.general"}},
		{"serve extra argument", "serve takes no arguments", []string{"serve", "cache.general"}},
		{"missing import file", "import <PHP-export.json>", []string{"import"}},
		{"unavailable import file", "missing.json", []string{"import", filepath.Join(dir, "missing.json")}},
		{"invalid import file", "unexpected EOF", []string{"import", badExport}},
		{"missing resume owner", "resume <collector>", []string{"resume", "cache.general"}},
		{"invalid resume owner", "resume owner must be php or gorge", []string{"resume", "cache.general", "other"}},
		{"missing pause collector", "pause <collector>", []string{"pause"}},
		{"unknown dry-run collector", "unknown collector", []string{"dry-run", "unlisted"}},
		{"unknown run-once collector", "unknown collector", []string{"run-once", "unlisted"}},
		{"unknown command", "commands: serve, list", []string{"other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			os.Args = append([]string{"maintenance"}, tc.args...)
			if err := run(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run returned %v, want %q", err, tc.want)
			}
		})
	}
}

func TestStartupRequiresExplicitDatabaseAndToken(t *testing.T) {
	for _, role := range []string{"CACHE", "CONDUIT", "DAEMON"} {
		t.Setenv("GORGE_MAINTENANCE_"+role+"_DSN", "")
	}
	previous := os.Args
	defer func() { os.Args = previous }()
	os.Args = []string{"maintenance", "serve"}
	if err := run(); err == nil {
		t.Fatal("started without database configuration")
	}
	t.Setenv("GORGE_MAINTENANCE_CACHE_DSN", "user:pass@tcp(127.0.0.1:1)/cache")
	t.Setenv("GORGE_SERVICE_TOKEN", "")
	if err := run(); err == nil || !strings.Contains(strings.ToLower(err.Error()), "token") {
		t.Fatalf("empty status token accepted: %v", err)
	}
	t.Setenv("GORGE_MAINTENANCE_CACHE_DSN", "user:pass@tcp(127.0.0.1:1)/cache?multiStatements=true")
	if err := run(); err == nil {
		t.Fatal("multiStatements enabled")
	}
}
