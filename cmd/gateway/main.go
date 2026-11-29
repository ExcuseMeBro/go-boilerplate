// Command gateway runs the public API gateway.
package main

import (
	"fmt"
	"os"

	"github.com/ExcuseMeBro/go-boilerplate/internal/gateway"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/config"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/lifecycle"
)

func main() { os.Exit(run()) }

func run() int {
	r := config.FromEnv()
	common := config.ReadCommon(r, "gateway", ":8080")
	authURL := r.URL("AUTH_URL", "http://localhost:8081")
	notesURL := r.URL("NOTES_URL", "http://localhost:8082")
	origins := r.List("CORS_ORIGINS", nil)
	rate := r.Int("RATE_LIMIT_PER_MINUTE", 120, 1, 100_000)
	authRate := r.Int("AUTH_RATE_LIMIT_PER_MINUTE", 20, 1, 100_000)
	proxies := r.List("TRUSTED_PROXIES", nil)
	timeout := r.Duration("UPSTREAM_TIMEOUT", 0)
	if err := r.Err(); err != nil {
		fmt.Fprintln(os.Stderr, "configuration error:\n"+err.Error())
		return 2
	}
	log := lifecycle.Logger(common.Service, common.LogLevel)
	ctx, stop := lifecycle.SignalContext()
	defer stop()

	app, err := gateway.New(gateway.Config{
		Routes: []gateway.Route{
			{Prefix: "/api/v1/auth", Upstreams: []string{authURL}, RatePerMinute: authRate},
			{Prefix: "/api/v1/notes", Upstreams: []string{notesURL}},
		},
		AllowedOrigins: origins,
		RatePerMinute:  rate,
		TrustedProxies: proxies,
		Timeout:        timeout,
		Logger:         log,
	})
	if err != nil {
		log.Error("gateway", "error", err)
		return 1
	}
	if err := lifecycle.Serve(ctx, log, app, common.HTTPAddr, common.ShutdownTimeout); err != nil {
		return 1
	}
	return 0
}
