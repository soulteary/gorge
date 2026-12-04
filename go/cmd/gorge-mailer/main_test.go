package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

const testMailerDSN = "fixture@tcp(127.0.0.1:1)/phorge"

func setMailerCommandConfig(t *testing.T, contents string) {
	t.Helper()
	for _, name := range []string{
		"GORGE_SERVICE_TOKEN", "GORGE_MAILER_DELIVERY_DSN", "GORGE_MAILER_DELIVERY_CONCURRENCY",
		"GORGE_MAILER_AUTHORIZATION_CONDUIT_URI", "GORGE_MAILER_AUTHORIZATION_CONDUIT_TOKEN",
	} {
		t.Setenv(name, "")
	}
	path := filepath.Join(t.TempDir(), "mailer.json")
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORGE_MAILER_CONFIG_FILE", path)
}

func TestMailerStartupRejectsInvalidDeliverySettings(t *testing.T) {
	for _, tc := range []struct {
		name, config, dsn, limit, uri, want string
	}{
		{"malformed file", "{", "", "", "", "failed to load config"},
		{"unknown backend", `{"mailers":[{"key":"test","type":"missing"}]}`, "", "", "", "failed to initialise mailers"},
		{"malformed database", `{"serviceToken":"fixture"}`, "invalid-dsn", "", "", "invalid delivery DSN"},
		{"anonymous delivery", "{}", testMailerDSN, "", "", "requires nonempty service token"},
		{"too many delivery workers", `{"serviceToken":"fixture"}`, testMailerDSN, "65", "", "delivery concurrency must be 1..64"},
		{"invalid authorization", `{"serviceToken":"fixture"}`, testMailerDSN, "2", "not a URI", "mail authorization configuration refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setMailerCommandConfig(t, tc.config)
			t.Setenv("GORGE_MAILER_DELIVERY_DSN", tc.dsn)
			t.Setenv("GORGE_MAILER_DELIVERY_CONCURRENCY", tc.limit)
			t.Setenv("GORGE_MAILER_AUTHORIZATION_CONDUIT_URI", tc.uri)
			err := run(func(*httpx.Server) error { t.Fatal("invalid mailer started serving"); return nil })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run returned %v, want %q", err, tc.want)
			}
		})
	}
}

func TestMailerStartupPreservesLivenessAndProtectsDeliveryRoutes(t *testing.T) {
	setMailerCommandConfig(t, `{"serviceToken":"fixture"}`)
	t.Setenv("GORGE_MAILER_DELIVERY_DSN", testMailerDSN)
	stopped := errors.New("test listener stopped")
	err := run(func(srv *httpx.Server) error {
		for _, tc := range []struct {
			path, token string
			status      int
		}{
			{"/healthz", "", http.StatusOK},
			{"/readyz", "", http.StatusServiceUnavailable},
			{"/api/mailer/delivery-capabilities", "", http.StatusUnauthorized},
			{"/api/mailer/mailers", "fixture", http.StatusOK},
		} {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("X-Service-Token", tc.token)
			resp, err := srv.App().Test(req)
			if err != nil {
				return err
			}
			if err := resp.Body.Close(); err != nil {
				return err
			}
			if resp.StatusCode != tc.status {
				return fmt.Errorf("%s returned %d, want %d", tc.path, resp.StatusCode, tc.status)
			}
		}
		return stopped
	})
	if !errors.Is(err, stopped) {
		t.Fatalf("run returned %v, want listener error", err)
	}
}
