package main

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gofiber/fiber/v3"

	"github.com/soulteary/gorge/go/internal/platform/httpx"
	"github.com/soulteary/gorge/go/internal/worker"
)

func workerCommandConfig(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"CONDUIT_URL", "CONDUIT_TOKEN", "FEED_POLICY_FILE", "MAILER_URL", "MAILER_TOKEN",
		"MAIL_OUTBOX_DSN", "OUTBOX_DSN", "NOTIFICATION_POLICY_FILE", "POLL_INTERVAL_MS",
	} {
		t.Setenv("GORGE_WORKER_"+k, "")
	}
	t.Setenv("GORGE_WORKER_NOTIFICATION_MODE", "auto")
	t.Setenv("GORGE_SERVICE_TOKEN", "worker-fixture")
}

func TestWorkerCommandRefusesInvalidDependenciesAtStartup(t *testing.T) {
	workerCommandConfig(t)
	for _, tc := range []struct {
		key, value, want string
	}{
		{"POLL_INTERVAL_MS", "-1", "POLL_INTERVAL_MS must be positive"},
		{"NOTIFICATION_MODE", "missing", "invalid notification execution mode"},
		{"MAILER_URL", "http://example.test", "native mail requires conduit"},
		{"MAIL_OUTBOX_DSN", "fixture", "mail outbox requires native handlers"},
		{"OUTBOX_DSN", "fixture", "invalid outbox configuration"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			t.Setenv("GORGE_WORKER_"+tc.key, tc.value)
			open := func(dsn string) (*sql.DB, error) {
				if tc.key != "OUTBOX_DSN" || dsn != tc.value {
					t.Fatalf("opened unexpected database %q", dsn)
				}
				return nil, errors.New("invalid outbox")
			}
			err := run(t.Context(), open, func(*httpx.Server) error {
				t.Fatal("invalid worker started serving")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run returned %v, want %q", err, tc.want)
			}
		})
	}
}

func TestWorkerCommandReportsReadinessAndProtectsStats(t *testing.T) {
	workerCommandConfig(t)
	queue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Service-Token") != "queue-fixture" {
			http.Error(w, "unexpected token", http.StatusUnauthorized)
			return
		}
		switch req.URL.Path {
		case "/api/queue/meta":
			_, _ = io.WriteString(w, `{"data":{"executionVersion":1,"leaseOutcomes":true}}`)
		case "/api/queue/lease":
			_, _ = io.WriteString(w, `{"data":[]}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer queue.Close()
	t.Setenv("GORGE_WORKER_TASK_QUEUE_URL", queue.URL)
	t.Setenv("GORGE_WORKER_TASK_QUEUE_TOKEN", "queue-fixture")
	stopped := errors.New("listener stopped")
	err := run(t.Context(), openMySQL, func(srv *httpx.Server) error {
		for _, tc := range []struct {
			path, token, text string
			status            int
		}{
			{"/healthz", "", "", http.StatusOK},
			{"/readyz", "", "", http.StatusOK},
			{"/api/worker/stats", "", "", http.StatusUnauthorized},
			{"/api/worker/stats", "worker-fixture", "GorgeMailDeliveryWorker", http.StatusOK},
			{"/api/worker/notification-stats", "worker-fixture", "suppressed", http.StatusOK},
		} {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("X-Service-Token", tc.token)
			resp, err := srv.App().Test(req, fiber.TestConfig{Timeout: 7 * time.Second, FailOnTimeout: true})
			if err != nil {
				return err
			}
			body, err := io.ReadAll(resp.Body)
			closeErr := resp.Body.Close()
			if err != nil || closeErr != nil {
				return errors.Join(err, closeErr)
			}
			if resp.StatusCode != tc.status || !strings.Contains(string(body), tc.text) {
				t.Errorf("%s returned %d %s, want %d with %q", tc.path, resp.StatusCode, body, tc.status, tc.text)
			}
		}
		return stopped
	})
	if !errors.Is(err, stopped) {
		t.Fatalf("run returned %v, want listener error", err)
	}
}

func TestWorkerReadinessReportsTheFailedPolicy(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/queue/meta":
			_, _ = io.WriteString(w, `{"data":{"executionVersion":1,"leaseOutcomes":true}}`)
		case "/api/worker.execute":
			_, _ = io.WriteString(w, `{"result":{"executionVersion":1,"result":"capabilities"},"error_code":null,"error_info":null}`)
		case "/api/mailer/delivery-capabilities":
			_, _ = io.WriteString(w, `{"data":{"schemaVersion":1,"recovery":true}}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer service.Close()
	client := worker.NewClient(service.URL, "")
	dir := t.TempDir()
	feed := filepath.Join(dir, "feed.json")
	if err := os.WriteFile(feed, []byte(`{"silent":false,"uris":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	notification := filepath.Join(dir, "notification.json")
	if err := os.WriteFile(notification, []byte(`{"version":1,"mode":"off","instance":"fixture","endpoints":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := &worker.Config{ConduitURL: service.URL, ConduitToken: "fixture", MailerURL: service.URL, MailerToken: "fixture", FeedPolicyFile: feed, NotificationMode: "native", NotificationPolicyFile: notification}
	if err := checkReadiness(t.Context(), cfg, client, nil, nil); err != nil {
		t.Fatalf("all policies and services valid: %v", err)
	}
	if err := os.Remove(feed); err != nil {
		t.Fatal(err)
	}
	if err := checkReadiness(t.Context(), cfg, client, nil, nil); err == nil || !strings.Contains(err.Error(), "feed policy unavailable") {
		t.Fatalf("missing feed policy: %v", err)
	}
	cfg.FeedPolicyFile = ""
	if err := os.Remove(notification); err != nil {
		t.Fatal(err)
	}
	if err := checkReadiness(t.Context(), cfg, client, nil, nil); err == nil || !strings.Contains(err.Error(), "notification policy unavailable") {
		t.Fatalf("missing notification policy: %v", err)
	}
}

func TestWorkerMailSchemaReportsMissingProjection(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectQuery("SELECT eventID FROM metamta_gorgeoutbox").WillReturnRows(sqlmock.NewRows([]string{"eventID"})).RowsWillBeClosed()
	mock.ExpectQuery("SELECT deliveryID,projectionAttempts,projectionNextAttempt FROM gorge_mail_delivery").WillReturnError(errors.New("table missing"))
	mock.ExpectClose()
	if err := checkMailSchema(t.Context(), db); err == nil || err.Error() != "mail projection schema unavailable" {
		t.Fatalf("projection schema reported %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
