// Command gorge-file-storage serves the file storage domain: the bytes of
// Phorge's files, in a MySQL blob, on local disk or in an S3 bucket.
//
// It gets a process of its own for the same reason the mailer does — it holds
// external state and has a readiness condition worth reporting — and it is the
// first binary in the repository to open a database connection.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/soulteary/gorge/go/internal/filestorage"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func main() {
	if err := run((*httpx.Server).Run); err != nil {
		fmt.Fprintf(os.Stderr, "gorge-file-storage: %v\n", err)
		os.Exit(1)
	}
}

func run(serve func(*httpx.Server) error) error {
	cfg := filestorage.LoadFromEnv()

	router, err := filestorage.NewRouterFromConfig(cfg)
	if err != nil {
		return fmt.Errorf("failed to initialise the storage backends: %w", err)
	}

	defer func() {
		if err := router.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "gorge-file-storage: failed to close the storage backends: %v\n", err)
		}
	}()

	var uploads *filestorage.Uploads
	if cfg.UploadRoot != "" {
		if cfg.ServiceToken == "" {
			return errors.New("uploads require a service token")
		}
		uploads, err = filestorage.NewUploads(cfg.UploadRoot)
		if err != nil {
			return err
		}
	}
	deletionDB, err := openDeletionDatabase(cfg)
	if err != nil {
		return err
	}
	if deletionDB != nil {
		defer func() { _ = deletionDB.Close() }()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	defer func() {
		cancel()
		<-done
	}()
	go func() {
		defer close(done)
		runMaintenance(ctx, deletionDB, router, uploads)
	}()
	srv := httpx.New(httpx.Config{
		ListenAddr: cfg.ListenAddr,
		// The file arrives as the raw request body, so the platform's 2M
		// default would cap every upload at 2 MB. Phorge chunks anything over
		// 8 MB before it gets here.
		BodyLimit: filestorage.TransportBodyLimit,
		// Starting with no backend configured is not a fatal error — it is a
		// legitimate state to boot into while the configuration is still being
		// written — but it must not read as healthy, or orchestration keeps a
		// service in rotation that fails every file it is handed.
		Ready: func() error {
			if e := router.Ready(); e != nil {
				return e
			}
			if deletionDB != nil {
				ctx, c := context.WithTimeout(context.Background(), 5*time.Second)
				defer c()
				return deletionDB.PingContext(ctx)
			}
			return nil
		},
	})

	filestorage.RegisterRoutes(srv.App(), &filestorage.Deps{
		Router:          router,
		Token:           cfg.ServiceToken,
		Uploads:         uploads,
		DeletionEnabled: deletionDB != nil,
	})

	return serve(srv)
}

func openDeletionDatabase(cfg *filestorage.Config) (*sql.DB, error) {
	if cfg.DeletionDSN == "" {
		return nil, nil
	}
	if err := filestorage.ValidateDeletionDatabase(cfg.Namespace, cfg.DeletionDSN); err != nil {
		return nil, err
	}
	if cfg.ServiceToken == "" {
		return nil, errors.New("deletion consumer requires a service token")
	}
	return filestorage.OpenDB(cfg.DeletionDSN)
}

func runMaintenance(ctx context.Context, db *sql.DB, router *filestorage.Router, uploads *filestorage.Uploads) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if db != nil {
				batch, cancel := context.WithTimeout(ctx, 30*time.Second)
				err := filestorage.ProcessDeletion(batch, db, router, uploads)
				cancel()
				if err != nil {
					slog.Error("file deletion retry failed", "error", err)
				}
			}
			if uploads != nil {
				if err := uploads.SweepExpired(ctx, 100); err != nil {
					slog.Error("upload expiry failed", "error", err)
				}
			}
		}
	}
}
