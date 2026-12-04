package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/soulteary/gorge/go/internal/contracts"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
	"github.com/soulteary/gorge/go/internal/worker"
)

func TestWorkerRegistryYieldsMailTasksUntilNativeHandlersConfigured(t *testing.T) {
	client := worker.NewClient("https://queue.example", "fixture")
	registry, err := configureRegistry(&worker.Config{NotificationMode: "auto"}, client)
	if err != nil {
		t.Fatal(err)
	}
	for _, class := range []string{"GorgeMailDeliveryWorker", "GorgeMailSubmitWorker"} {
		handler, ok := registry.Get(class)
		if !ok {
			t.Fatalf("missing handler for %s", class)
		}
		var yield *worker.YieldError
		if err := handler(t.Context(), &contracts.Task{TaskClass: class}, json.RawMessage("{}")); !errors.As(err, &yield) || yield.Duration != 60 {
			t.Fatalf("%s returned %v, want a 60-second yield", class, err)
		}
	}
}

func TestWorkerStartupClosesMailDatabaseIfFeedOutboxCannotOpen(t *testing.T) {
	workerCommandConfig(t)
	t.Setenv("GORGE_WORKER_MAILER_URL", "https://mailer.example")
	t.Setenv("GORGE_WORKER_MAILER_TOKEN", "mail-fixture")
	t.Setenv("GORGE_WORKER_CONDUIT_URL", "https://conduit.example")
	t.Setenv("GORGE_WORKER_CONDUIT_TOKEN", "conduit-fixture")
	t.Setenv("GORGE_WORKER_FEED_POLICY_FILE", "fixture-policy")
	t.Setenv("GORGE_WORKER_MAIL_OUTBOX_DSN", "mail-fixture-dsn")
	t.Setenv("GORGE_WORKER_OUTBOX_DSN", "feed-fixture-dsn")
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectClose()
	open := func(dsn string) (*sql.DB, error) {
		switch dsn {
		case "mail-fixture-dsn":
			return db, nil
		case "feed-fixture-dsn":
			return nil, errors.New("feed connection initialization failed")
		default:
			t.Fatalf("unexpected database %q", dsn)
			return nil, nil
		}
	}
	err = run(t.Context(), open, func(*httpx.Server) error {
		t.Fatal("worker served with unavailable feed outbox")
		return nil
	})
	if err == nil || err.Error() != "invalid outbox configuration" {
		t.Fatalf("startup = %v, want sanitized outbox configuration error", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerMailOutboxConfigurationReturnsSanitizedError(t *testing.T) {
	secretError := errors.New("diagnostic included fixture credentials")
	cfg := &worker.Config{MailOutboxDSN: "fixture", MailerURL: "https://mailer.example"}
	db, err := openMailOutbox(cfg, func(dsn string) (*sql.DB, error) {
		if dsn != "fixture" {
			t.Errorf("opened %q", dsn)
		}
		return nil, secretError
	})
	if db != nil || err == nil || err.Error() != "invalid mail outbox DSN" || strings.Contains(err.Error(), "credentials") {
		t.Fatalf("openMailOutbox = %v, %v; want sanitized configuration error", db, err)
	}
}
