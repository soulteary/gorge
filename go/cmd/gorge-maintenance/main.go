// gorge-maintenance executes only fixed, policy-controlled cleanup templates.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/soulteary/gorge/go/internal/maintenance/cleanup"
	"github.com/soulteary/gorge/go/internal/platform/httpx"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	return runMaintenance(os.Args[1:], os.Stdout, sql.Open, (*httpx.Server).Run)
}

func runMaintenance(args []string, output io.Writer, open func(string, string) (*sql.DB, error), serve func(*httpx.Server) error) error {
	store := &cleanup.Store{DBs: map[string]*sql.DB{}}
	for _, role := range []string{"cache", "conduit", "daemon", "differential", "multimeter"} {
		dsn := os.Getenv("GORGE_MAINTENANCE_" + strings.ToUpper(role) + "_DSN")
		if dsn == "" {
			continue
		}
		cfg, err := mysql.ParseDSN(dsn)
		if err != nil {
			return fmt.Errorf("invalid %s DSN", role)
		}
		if cfg.DBName == "" || cfg.MultiStatements {
			return fmt.Errorf("%s requires target database and disabled multiStatements", role)
		}
		cfg.Timeout = 3 * time.Second
		cfg.ReadTimeout = 3 * time.Second
		cfg.WriteTimeout = 3 * time.Second
		db, err := open("mysql", cfg.FormatDSN())
		if err != nil {
			return fmt.Errorf("invalid %s database", role)
		}
		db.SetMaxOpenConns(3)
		db.SetMaxIdleConns(2)
		db.SetConnMaxLifetime(5 * time.Minute)
		defer func() { _ = db.Close() }()
		store.DBs[role] = db
	}
	if len(store.DBs) == 0 {
		return fmt.Errorf("configure GORGE_MAINTENANCE_<CACHE|CONDUIT|DAEMON|DIFFERENTIAL|MULTIMETER>_DSN")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	if len(args) == 0 {
		args = []string{"serve"}
	}
	if args[0] != "serve" {
		bounded, done := context.WithTimeout(ctx, 40*time.Second)
		defer done()
		return runCleanupCommand(bounded, store, args, json.NewEncoder(output))
	}
	if len(args) != 1 {
		return fmt.Errorf("serve takes no arguments")
	}
	token := os.Getenv("GORGE_SERVICE_TOKEN")
	if token == "" {
		return fmt.Errorf("nonempty GORGE_SERVICE_TOKEN required")
	}
	addr := os.Getenv("GORGE_LISTEN_ADDR")
	if addr == "" {
		addr = ":8200"
	}
	srv := httpx.New(httpx.Config{ListenAddr: addr, Ready: func() error {
		probe, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		return store.Ready(probe)
	}})
	cleanup.RegisterRoutes(srv.App(), store, token)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); store.Run(ctx) }()
	err := serve(srv)
	cancel()
	wg.Wait()
	return err
}

func runCleanupCommand(ctx context.Context, store *cleanup.Store, args []string, enc *json.Encoder) error {
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return fmt.Errorf("list takes no arguments")
		}
		states := []cleanup.State{}
		for _, spec := range cleanup.Specs() {
			if store.DBs[spec.Role] == nil {
				continue
			}
			st, err := store.Status(ctx, spec.ID)
			if err != nil {
				return err
			}
			states = append(states, st)
		}
		return enc.Encode(states)
	case "import":
		if len(args) != 2 {
			return fmt.Errorf("import <PHP-export.json>")
		}
		return importCleanupPolicies(ctx, store, args[1], enc)
	case "pause", "resume", "dry-run", "run-once":
		return runCollectorCommand(ctx, store, args, enc)
	default:
		return fmt.Errorf("commands: serve, list, import, dry-run, run-once, pause, resume")
	}
}

func importCleanupPolicies(ctx context.Context, store *cleanup.Store, path string, enc *json.Encoder) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	export, err := cleanup.Decode(f)
	if err != nil {
		return err
	}
	for _, p := range export.Policies {
		if err = store.ValidateSchema(ctx, p.ID); err != nil {
			return err
		}
	}
	for _, p := range export.Policies {
		if err = store.Import(ctx, p); err != nil {
			return fmt.Errorf("%s import failed (earlier collectors may already be imported): %w", p.ID, err)
		}
		if err = enc.Encode(map[string]string{"imported": p.ID}); err != nil {
			return err
		}
	}
	return nil
}

func runCollectorCommand(ctx context.Context, store *cleanup.Store, args []string, enc *json.Encoder) error {
	if args[0] == "resume" {
		if len(args) != 3 {
			return fmt.Errorf("resume <collector> <php|gorge>")
		}
		if args[2] != "php" && args[2] != "gorge" {
			return fmt.Errorf("resume owner must be php or gorge")
		}
		if err := store.ValidateSchema(ctx, args[1]); err != nil {
			return err
		}
		return store.SetOwner(ctx, args[1], args[2])
	}
	if len(args) != 2 {
		return fmt.Errorf("%s <collector>", args[0])
	}
	switch args[0] {
	case "pause":
		return store.SetOwner(ctx, args[1], "paused")
	case "dry-run":
		if err := store.ValidateSchema(ctx, args[1]); err != nil {
			return err
		}
		ids, err := store.DryRun(ctx, args[1])
		if err != nil {
			return err
		}
		return enc.Encode(map[string]any{"collector": args[1], "sampleIDs": ids, "boundedSample": true})
	default: // run-once
		n, err := store.RunOnce(ctx, args[1])
		if err != nil {
			return err
		}
		return enc.Encode(map[string]any{"collector": args[1], "deleted": n})
	}
}
