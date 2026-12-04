// Command gorge-worker is Phorge's taskmaster daemon as a standalone process.
// It leases tasks from gorge-taskqueue over HTTP, runs them — natively or by
// delegating back to Phorge through Conduit — and reports each result.
//
// Like gorge-webhook its real work is a background loop rather than an inbound
// request; the HTTP listener exists so orchestration has something to probe and
// a Phorge setup check has somewhere to read the consumer's state from.
// Stopping the listener stops leasing, so a failed listener takes the process
// down instead of leaving the loop running blind.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/soulteary/gorge/go/internal/contracts"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
	"github.com/soulteary/gorge/go/internal/worker"
	"github.com/soulteary/gorge/go/internal/worker/handlers"
	"github.com/soulteary/gorge/go/internal/worker/outbox"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := run(ctx, openMySQL, (*httpx.Server).Run)
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "gorge-worker: %v\n", err)
		os.Exit(1)
	}
}

func openMySQL(dsn string) (*sql.DB, error) { return sql.Open("mysql", dsn) }

func run(parent context.Context, open func(string) (*sql.DB, error), serve func(*httpx.Server) error) error {
	cfg := worker.LoadFromEnv()
	if err := cfg.Validate(); err != nil {
		return err
	}
	client := worker.NewClient(cfg.TaskQueueURL, cfg.TaskQueueToken)
	registry, err := configureRegistry(cfg, client)
	if err != nil {
		return err
	}
	mailDB, err := openMailOutbox(cfg, open)
	if err != nil {
		return err
	}
	if mailDB != nil {
		defer closeDatabase(mailDB)
	}
	var outboxDB *sql.DB
	if cfg.OutboxDSN != "" {
		outboxDB, err = open(cfg.OutboxDSN)
		if err != nil {
			return errors.New("invalid outbox configuration")
		}
		defer closeDatabase(outboxDB)
	}

	consumer := worker.NewConsumer(client, registry, cfg)
	checkReady := func(ctx context.Context) error {
		return checkReadiness(ctx, cfg, client, outboxDB, mailDB)
	}
	srv := httpx.New(httpx.Config{
		ListenAddr: cfg.ListenAddr,
		Ready: func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return checkReady(ctx)
		},
	})
	worker.RegisterRoutes(srv.App(), &worker.Deps{
		Consumer: consumer, Token: cfg.ServiceToken, NotificationStats: handlers.NotificationStats,
	})
	stop := startWorkerLoops(parent, cfg, consumer, client, outboxDB, mailDB, checkReady)
	defer stop()
	return serve(srv)
}

func configureRegistry(cfg *worker.Config, client *worker.Client) (*worker.Registry, error) {
	registry := worker.NewRegistry()
	unavailableMail := func(context.Context, *contracts.Task, json.RawMessage) error {
		return &worker.YieldError{Duration: 60, Msg: "native mail handler unavailable"}
	}
	registry.Register("GorgeMailDeliveryWorker", unavailableMail)
	registry.Register("GorgeMailSubmitWorker", unavailableMail)
	handlers.RegisterWithFeedPolicy(registry, cfg.ConduitURL, cfg.ConduitToken, cfg.FeedPolicyFile, client)
	if err := handlers.RegisterNotificationMode(registry, cfg.NotificationPolicyFile, cfg.NotificationMode); err != nil {
		return nil, err
	}
	if cfg.MailerURL != "" {
		if cfg.ConduitURL == "" || cfg.ConduitToken == "" || cfg.MailerToken == "" || cfg.FeedPolicyFile == "" {
			return nil, errors.New("native mail requires conduit, nonempty service tokens and execution policy")
		}
		conduit := handlers.NewConduitClient(cfg.ConduitURL, cfg.ConduitToken)
		registry.Register("GorgeMailDeliveryWorker", handlers.NewMailPreparationHandler(conduit, cfg.MailerURL, cfg.MailerToken))
		registry.Register("GorgeMailSubmitWorker", handlers.NewMailSubmitHandler(conduit, cfg.MailerURL, cfg.MailerToken, cfg.FeedPolicyFile))
	}
	return registry, nil
}

func openMailOutbox(cfg *worker.Config, open func(string) (*sql.DB, error)) (*sql.DB, error) {
	if cfg.MailOutboxDSN == "" {
		return nil, nil
	}
	if cfg.MailerURL == "" {
		return nil, errors.New("mail outbox requires native handlers")
	}
	db, err := open(cfg.MailOutboxDSN)
	if err != nil {
		return nil, errors.New("invalid mail outbox DSN")
	}
	return db, nil
}

func closeDatabase(db *sql.DB) {
	if err := db.Close(); err != nil {
		slog.Error("database close failed", "error", err)
	}
}

func checkReadiness(ctx context.Context, cfg *worker.Config, client *worker.Client, outboxDB, mailDB *sql.DB) error {
	if err := client.RequireExecutionProtocol(ctx); err != nil {
		return err
	}
	if cfg.ConduitURL != "" {
		if err := handlers.ValidateExecutionService(ctx, cfg.ConduitURL, cfg.ConduitToken); err != nil {
			return err
		}
	}
	if cfg.NotificationPolicyFile != "" && cfg.NotificationMode != "delegated" && cfg.NotificationMode != "shadow" {
		if err := handlers.ValidateNotificationPolicy(cfg.NotificationPolicyFile); err != nil {
			return err
		}
	}
	if cfg.FeedPolicyFile != "" {
		if err := handlers.ValidateFeedPolicy(cfg.FeedPolicyFile); err != nil {
			return err
		}
	}
	if outboxDB != nil {
		if err := checkSchema(ctx, outboxDB, "SELECT eventID FROM feed_gorgeoutbox LIMIT 1", "outbox schema unavailable"); err != nil {
			return err
		}
	}
	if err := checkMailSchema(ctx, mailDB); err != nil {
		return err
	}
	if cfg.MailerURL != "" {
		return handlers.ValidateMailDeliveryService(ctx, cfg.MailerURL, cfg.MailerToken)
	}
	return nil
}

func checkMailSchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	if err := checkSchema(ctx, db, "SELECT eventID FROM metamta_gorgeoutbox LIMIT 1", "mail outbox schema unavailable"); err != nil {
		return err
	}
	return checkSchema(ctx, db, "SELECT deliveryID,projectionAttempts,projectionNextAttempt FROM gorge_mail_delivery LIMIT 1", "mail projection schema unavailable")
}

func checkSchema(ctx context.Context, db *sql.DB, query, failure string) error {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return errors.New(failure)
	}
	return rows.Close()
}

func startWorkerLoops(parent context.Context, cfg *worker.Config, consumer *worker.Consumer, client *worker.Client, outboxDB, mailDB *sql.DB, checkReady func(context.Context) error) func() {
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup
	if outboxDB != nil {
		workers.Go(func() { (&outbox.Relay{DB: outboxDB, Queue: client}).Run(ctx) })
	}
	if mailDB != nil {
		workers.Go(func() { (&outbox.Relay{DB: mailDB, Queue: client, Table: "metamta_gorgeoutbox"}).Run(ctx) })
		workers.Go(func() { projectMailResults(ctx, mailDB, cfg) })
	}
	workers.Go(func() {
		if worker.WaitForExecution(ctx, 2*time.Second, checkReady) {
			consumer.Run(ctx)
		}
	})
	// Let in-flight result writes drain before closing their database handles.
	return func() {
		cancel()
		workers.Wait()
	}
}

func projectMailResults(ctx context.Context, db *sql.DB, cfg *worker.Config) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			report, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := handlers.ProjectMailResultsOnce(report, db, handlers.NewConduitClient(cfg.ConduitURL, cfg.ConduitToken))
			cancel()
			if err != nil {
				slog.Error("mail result projection pending", "error", err)
			}
		}
	}
}
