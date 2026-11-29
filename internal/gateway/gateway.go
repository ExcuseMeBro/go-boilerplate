// Package gateway is the single public entry point. It assigns request ids,
// applies CORS and per-client rate limits, and reverse-proxies each route
// prefix to the service that owns it. Services stay on the private network.
package gateway

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/apierr"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/httpx"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/gofiber/fiber/v3/middleware/proxy"
)

// Route maps a path prefix to upstream origins (round-robin).
type Route struct {
	Prefix    string
	Upstreams []string
	// RatePerMinute overrides the default per-client limit for this prefix.
	RatePerMinute int
}

// Config configures the gateway.
type Config struct {
	Routes         []Route
	AllowedOrigins []string
	RatePerMinute  int
	TrustedProxies []string
	Timeout        time.Duration
	Logger         *slog.Logger
}

var errBadGateway = apierr.New(http.StatusBadGateway, "bad_gateway", "upstream service unavailable")

// New builds the gateway app.
func New(cfg Config) (*fiber.App, error) {
	if len(cfg.Routes) == 0 {
		return nil, errors.New("gateway: no routes")
	}
	if cfg.RatePerMinute <= 0 {
		cfg.RatePerMinute = 120
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	app := httpx.New(httpx.Options{
		Service:        "gateway",
		Logger:         cfg.Logger,
		TrustedProxies: cfg.TrustedProxies,
		// The gateway is internet-facing: it always generates the request id.
		TrustRequestID: false,
	})
	if len(cfg.AllowedOrigins) > 0 {
		app.Use(cors.New(cors.Config{
			AllowOrigins:  cfg.AllowedOrigins,
			AllowMethods:  []string{"GET", "POST", "PATCH", "PUT", "DELETE", "OPTIONS"},
			AllowHeaders:  []string{"Authorization", "Content-Type", httpx.RequestIDHeader},
			ExposeHeaders: []string{httpx.RequestIDHeader},
			MaxAge:        600,
		}))
	}

	for _, r := range cfg.Routes {
		if !strings.HasPrefix(r.Prefix, "/") || len(r.Upstreams) == 0 {
			return nil, errors.New("gateway: invalid route " + r.Prefix)
		}
		rate := r.RatePerMinute
		if rate <= 0 {
			rate = cfg.RatePerMinute
		}
		forward := proxy.Balancer(proxy.Config{
			Servers: r.Upstreams,
			Timeout: cfg.Timeout,
			// Upstreams are private service addresses by design.
			SecurityPolicy:      &proxy.SecurityPolicy{AllowPrivateIPs: true},
			MaxResponseBodySize: 10 << 20,
		})
		handler := []any{
			limiter.New(limiter.Config{
				Max:          rate,
				Expiration:   time.Minute,
				KeyGenerator: func(c fiber.Ctx) string { return r.Prefix + "|" + c.IP() },
				LimitReached: func(fiber.Ctx) error { return apierr.ErrRateLimited },
			}),
			func(c fiber.Ctx) error {
				err := forward(c)
				// The proxied response replaces our headers; keep the id the
				// gateway minted so clients can always quote it.
				c.Set(httpx.RequestIDHeader, httpx.RequestID(c))
				if err != nil {
					var typed *apierr.Error
					if errors.As(err, &typed) {
						return err
					}
					cfg.loggerOrDefault().Warn("upstream request failed", "prefix", r.Prefix, "request_id", httpx.RequestID(c), "error", err)
					return errBadGateway
				}
				return nil
			},
		}
		app.All(r.Prefix, handler[0], handler[1:]...)
		app.All(r.Prefix+"/*", handler[0], handler[1:]...)
	}
	app.Use(httpx.NotFound)
	return app, nil
}

func (c Config) loggerOrDefault() *slog.Logger {
	if c.Logger != nil {
		return c.Logger
	}
	return slog.Default()
}
