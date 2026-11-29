// Package lifecycle runs a service process: the HTTP server plus background
// workers, with graceful shutdown on SIGINT/SIGTERM.
package lifecycle

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Worker is a background loop that returns when ctx is cancelled.
type Worker func(ctx context.Context)

// Logger returns a JSON slog logger tagged with the service name.
func Logger(service, level string) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(strings.ToUpper(level)))
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: l})).With("service", service)
}

// SignalContext is cancelled on SIGINT or SIGTERM.
func SignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// Serve listens on addr and runs workers until ctx is cancelled or the server
// fails. On shutdown it stops accepting requests, waits up to timeout for
// in-flight ones, then stops the workers and waits for them.
func Serve(ctx context.Context, log *slog.Logger, app *fiber.App, addr string, timeout time.Duration, workers ...Worker) error {
	workCtx, stopWork := context.WithCancel(context.Background())
	defer stopWork()
	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Go(func() { w(workCtx) })
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- app.Listen(addr, fiber.ListenConfig{DisableStartupMessage: true})
	}()
	log.Info("service started", "addr", addr)

	var err error
	select {
	case err = <-serveErr:
		if err != nil {
			log.Error("http server failed", "error", err)
		}
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
		if shutErr := app.ShutdownWithContext(shutdownCtx); shutErr != nil {
			err = errors.Join(err, shutErr)
		}
		cancel()
	}
	stopWork()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
		err = errors.Join(err, errors.New("workers did not stop in time"))
	}
	log.Info("stopped")
	return err
}
