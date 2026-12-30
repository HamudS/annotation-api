// Command annotation-api runs the annotation agreement service.
//
//	annotation-api        start the server
//	annotation-api demo   add a project with made-up sample data
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/HamudS/annotation-api/internal/api"
	"github.com/HamudS/annotation-api/internal/demo"
	"github.com/HamudS/annotation-api/internal/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "annotation-api:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "demo" {
		return errors.New("usage: annotation-api [demo]")
	}
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return errors.New("DATABASE_URL is not set")
	}
	db, err := store.Open(ctx, databaseURL)
	if err != nil {
		return fmt.Errorf("connect to the database: %w", err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		return fmt.Errorf("prepare the database: %w", err)
	}

	if len(args) == 1 {
		key, err := demo.Load(ctx, db, time.Now())
		if err != nil {
			return fmt.Errorf("add the sample data: %w", err)
		}
		fmt.Printf("Sample data is ready. Open the dashboard with:\n\n  project  %s\n  key      %s\n\n", demo.Project, key)
		return nil
	}

	adminKey := os.Getenv("ADMIN_KEY")
	if len(adminKey) < 16 {
		return errors.New("ADMIN_KEY is not set, or is shorter than 16 characters")
	}
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	return serve(ctx, addr, api.New(db, adminKey, slog.New(slog.NewJSONHandler(os.Stderr, nil)), time.Now))
}

func serve(ctx context.Context, addr string, handler http.Handler) error {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	slog.Info("listening", "addr", listener.Addr().String())

	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	// Requests that are already running get time to finish.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	return server.Shutdown(ctx)
}
