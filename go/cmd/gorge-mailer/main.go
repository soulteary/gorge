// Command gorge-mailer serves the mailer domain: outbound email for Phorge,
// fanned out over whichever of the seven backends a deployment configured.
//
// Unlike render and diff it gets a process of its own, because it is the
// opposite of pure computation: it holds adapter state, it talks to SMTP
// servers and provider APIs, and it has a readiness condition worth reporting.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/soulteary/gorge/go/internal/mailer"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func main() {
	if err := run((*httpx.Server).Run); err != nil {
		fmt.Fprintf(os.Stderr, "gorge-mailer: %v\n", err)
		os.Exit(1)
	}
}

func run(serve func(*httpx.Server) error) error {
	cfg, err := mailer.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	dispatcher, err := mailer.NewDispatcher(cfg.Mailers, cfg.RetryPolicy())
	if err != nil {
		return fmt.Errorf("failed to initialise mailers: %w", err)
	}

	var delivery *mailer.DeliveryService
	if dsn := os.Getenv("GORGE_MAILER_DELIVERY_DSN"); dsn != "" {
		db, err := sql.Open("mysql", dsn)
		if err != nil {
			return errors.New("invalid delivery DSN")
		}
		defer func() {
			if err := db.Close(); err != nil {
				slog.Error("database close failed", "error", err)
			}
		}()
		delivery, err = configureDelivery(cfg, db)
		if err != nil {
			return err
		}
	}
	srv := httpx.New(httpx.Config{
		ListenAddr: cfg.ListenAddr,
		// Attachments arrive base64-encoded inside the JSON body, so the
		// platform's 2M default is not enough.
		BodyLimit: mailer.TransportBodyLimit,
		// Starting with no backends configured is not a fatal error — it is a
		// legitimate state to boot into while the configuration is still being
		// written — but it must not read as healthy, or orchestration keeps a
		// service in rotation that fails every message it accepts.
		Ready: func() error {
			if err := dispatcher.Ready(); err != nil {
				return err
			}
			if delivery != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				return delivery.Ready(ctx)
			}
			return nil
		},
	})

	mailer.RegisterRoutes(srv.App(), &mailer.Deps{
		Dispatcher: dispatcher,
		Token:      cfg.ServiceToken,
		BodyLimit:  cfg.BodyLimit,
		Delivery:   delivery,
	})

	if delivery != nil {
		recoveryCtx, stopRecovery := context.WithCancel(context.Background())
		done := make(chan struct{})
		defer func() {
			stopRecovery()
			<-done
		}()
		go func() {
			defer close(done)
			recoverDeliveries(recoveryCtx, delivery)
		}()
	}
	return serve(srv)
}

func configureDelivery(cfg *mailer.Config, db *sql.DB) (*mailer.DeliveryService, error) {
	nativeDispatcher, err := mailer.NewDispatcher(cfg.Mailers, mailer.RetryPolicy{})
	if err != nil {
		return nil, err
	}
	if cfg.ServiceToken == "" {
		return nil, errors.New("native delivery requires nonempty service token")
	}
	limit := 4
	if raw := os.Getenv("GORGE_MAILER_DELIVERY_CONCURRENCY"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 64 {
			return nil, errors.New("delivery concurrency must be 1..64")
		}
		limit = n
	}
	delivery := &mailer.DeliveryService{DB: db, Dispatcher: nativeDispatcher, Slots: make(chan struct{}, limit)}
	authorizationURI := os.Getenv("GORGE_MAILER_AUTHORIZATION_CONDUIT_URI")
	authorizationToken := os.Getenv("GORGE_MAILER_AUTHORIZATION_CONDUIT_TOKEN")
	if authorizationURI != "" || authorizationToken != "" {
		authorizer, err := mailer.NewAttemptAuthorizer(authorizationURI, authorizationToken)
		if err != nil {
			return nil, errors.New("mail authorization configuration refused")
		}
		delivery.AuthorizeAttempt = authorizer
	}
	return delivery, nil
}

func recoverDeliveries(ctx context.Context, delivery *mailer.DeliveryService) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			batch, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := delivery.Recover(batch)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Error("mail delivery recovery pending", "error", err)
			}
		}
	}
}
