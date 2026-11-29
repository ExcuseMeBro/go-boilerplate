// Command notes runs the notes service. `notes migrate` applies its schema.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/ExcuseMeBro/go-boilerplate/internal/notes"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/authjwt"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/config"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/database"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/events"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/httpx"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/lifecycle"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/redisx"
)

func main() { os.Exit(run()) }

func run() int {
	r := config.FromEnv()
	common := config.ReadCommon(r, "notes", ":8082")
	dbURL := r.Required("DATABASE_URL")
	migrateOnly := len(os.Args) > 1 && os.Args[1] == "migrate"

	var (
		jwtSettings authjwt.Settings
		redisURL    string
		stream      string
		group       string
		consumer    string
		autoMigrate bool
	)
	if !migrateOnly {
		hostname, _ := os.Hostname()
		jwtSettings = authjwt.ReadSettings(r)
		redisURL = r.String("REDIS_URL", "redis://localhost:6379/0")
		stream = r.String("EVENTS_STREAM", "events")
		group = r.String("EVENTS_GROUP", "notes")
		consumer = r.String("EVENTS_CONSUMER", "notes-"+hostname)
		autoMigrate = r.Bool("MIGRATE_ON_START", false)
	}
	if err := r.Err(); err != nil {
		fmt.Fprintln(os.Stderr, "configuration error:\n"+err.Error())
		return 2
	}
	log := lifecycle.Logger(common.Service, common.LogLevel)
	ctx, stop := lifecycle.SignalContext()
	defer stop()

	pool, err := database.Open(ctx, dbURL, database.PoolOptions{})
	if err != nil {
		log.Error("database", "error", err)
		return 1
	}
	defer pool.Close()

	if migrateOnly || autoMigrate {
		applied, err := database.Migrate(ctx, pool, "notes", notes.Migrations())
		if err != nil {
			log.Error("migrate failed", "error", err)
			return 1
		}
		log.Info("migrations applied", "count", len(applied), "versions", applied)
		if migrateOnly {
			return 0
		}
	}

	tokens, err := jwtSettings.Manager()
	if err != nil {
		log.Error("jwt", "error", err)
		return 1
	}
	rdb, err := redisx.Open(ctx, redisURL)
	if err != nil {
		log.Error("redis", "error", err)
		return 1
	}
	defer rdb.Close()

	svc := notes.NewService(notes.NewPGStore(pool))
	app := httpx.New(httpx.Options{
		Service:        common.Service,
		Logger:         log,
		TrustRequestID: true,
		Checks: []httpx.Check{
			{Name: "postgres", Probe: pool.Ping},
			{Name: "redis", Probe: func(ctx context.Context) error { return rdb.Ping(ctx).Err() }},
		},
	})
	notes.Routes(app, svc, tokens)
	app.Use(httpx.NotFound)

	bus := events.NewBus(rdb, stream, 0)
	consume := func(ctx context.Context) {
		if err := bus.Consume(ctx, events.ConsumerOptions{Group: group, Consumer: consumer, Handler: svc.HandleEvent, Logger: log}); err != nil {
			log.Error("event consumer stopped", "error", err)
		}
	}
	if err := lifecycle.Serve(ctx, log, app, common.HTTPAddr, common.ShutdownTimeout, consume); err != nil {
		return 1
	}
	return 0
}
