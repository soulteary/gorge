package conduit

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestConduitConfigFileOverridesDefaultsAndKeepsEnvironmentToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conduit.json")
	const text = `{"upstreamURL":"http://local.example.test:8080","rateLimitBurst":11}`
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORGE_CONFIG_FILE", path)
	t.Setenv("GORGE_SERVICE_TOKEN", "fixture-token")
	t.Setenv("GORGE_CONDUIT_UPSTREAM_URL", "http://env.example.test:8080")
	cfg, err := Load()
	if err != nil || cfg == nil {
		t.Fatalf("load configured file = %v, %v", cfg, err)
	}
	if cfg.UpstreamURL != "http://local.example.test:8080" || cfg.ServiceToken != "fixture-token" || cfg.RateLimitBurst != 11 {
		t.Fatalf("unexpected file settings: upstream=%q burst=%d", cfg.UpstreamURL, cfg.RateLimitBurst)
	}
	if cfg.ListenAddr != DefaultListenAddr || !slices.Equal(cfg.RateLimitExempt, []string{"conduit.ping", "conduit.getcapabilities"}) {
		t.Fatalf("omitted values lost defaults: addr=%q exemptions=%v", cfg.ListenAddr, cfg.RateLimitExempt)
	}
}

func TestConduitConfigFileFailureDoesNotFallBackToEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "malformed.json")
	if err := os.WriteFile(path, []byte(`{"rateLimitBurst":`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORGE_CONFIG_FILE", path)
	if cfg, err := Load(); cfg != nil || err == nil {
		t.Fatalf("loading malformed configuration = %v, %v", cfg, err)
	}
}
