// Package httpx builds a Fiber app with the middleware every service shares:
// panic recovery, request ids, structured access logs, security headers, the
// canonical error envelope and liveness/readiness probes.
package httpx

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/apierr"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"
)

// RequestIDHeader carries the correlation id in both directions.
const RequestIDHeader = "X-Request-ID"

const requestIDKey = "request_id"

// Check is a readiness dependency such as a database ping.
type Check struct {
	Name  string
	Probe func(context.Context) error
}

// Options configures New.
type Options struct {
	Service string
	Logger  *slog.Logger
	// BodyLimit caps request bodies in bytes. Default 1 MiB.
	BodyLimit int
	// Checks run on GET /readyz; any failure answers 503.
	Checks []Check
	// TrustRequestID accepts a well-formed incoming X-Request-ID (set by the
	// gateway). Internet-facing apps generate their own instead.
	TrustRequestID bool
	// TrustedProxies are load balancer IPs/CIDRs allowed to set
	// X-Forwarded-For. Empty means c.IP() is the socket peer.
	TrustedProxies []string
}

// New returns a configured app. Register routes on it, then Listen.
func New(o Options) *fiber.App {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.BodyLimit == 0 {
		o.BodyLimit = 1 << 20
	}
	cfg := fiber.Config{
		AppName:      o.Service,
		BodyLimit:    o.BodyLimit,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
		ErrorHandler: errorHandler(o.Logger),
	}
	if len(o.TrustedProxies) > 0 {
		cfg.TrustProxy = true
		cfg.TrustProxyConfig = fiber.TrustProxyConfig{Proxies: o.TrustedProxies}
		cfg.ProxyHeader = fiber.HeaderXForwardedFor
	}
	app := fiber.New(cfg)
	app.Use(requestID(o.TrustRequestID))
	app.Use(recover.New())
	app.Use(accessLog(o.Logger))
	app.Use(securityHeaders)

	app.Get("/healthz", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"status": "ok", "service": o.Service})
	})
	app.Get("/readyz", func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), 2*time.Second)
		defer cancel()
		failed := []string{}
		for _, check := range o.Checks {
			if err := check.Probe(ctx); err != nil {
				o.Logger.Warn("readiness check failed", "check", check.Name, "error", err)
				failed = append(failed, check.Name)
			}
		}
		if len(failed) > 0 {
			return apierr.ErrUnavailable.WithDetails(fiber.Map{"failed": failed})
		}
		return c.JSON(fiber.Map{"status": "ready", "service": o.Service})
	})
	return app
}

// NotFound is the final handler: every unknown route gets the envelope.
func NotFound(c fiber.Ctx) error { return apierr.ErrNotFound }

// RequestID returns the request's correlation id.
func RequestID(c fiber.Ctx) string {
	id, _ := c.Locals(requestIDKey).(string)
	return id
}

// DecodeJSON strictly decodes the body into dst: JSON content type, one
// object, no unknown fields.
func DecodeJSON(c fiber.Ctx, dst any) error {
	if !bytes.HasPrefix(bytes.ToLower(c.Request().Header.ContentType()), []byte(fiber.MIMEApplicationJSON)) {
		return apierr.New(http.StatusUnsupportedMediaType, "unsupported_media_type", "content type must be application/json")
	}
	dec := json.NewDecoder(bytes.NewReader(c.Body()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return apierr.BadRequest("invalid_json", "request body is not valid JSON for this endpoint")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return apierr.BadRequest("invalid_json", "request body must contain a single JSON object")
	}
	return nil
}

// ValidRequestID accepts 8–64 visible characters from [A-Za-z0-9_-], so an
// untrusted id can never inject into a log line or a header.
func ValidRequestID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_') {
			return false
		}
	}
	return true
}

func newRequestID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func requestID(trust bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		id := c.Get(RequestIDHeader)
		if !trust || !ValidRequestID(id) {
			id = newRequestID()
		}
		c.Locals(requestIDKey, id)
		// Downstream proxies forward the request header, so normalize it too.
		c.Request().Header.Set(RequestIDHeader, id)
		c.Set(RequestIDHeader, id)
		return c.Next()
	}
}

func accessLog(log *slog.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		status := c.Response().StatusCode()
		if err != nil {
			status, _ = apierr.Render(err, "")
		}
		level := slog.LevelInfo
		if status >= 500 {
			level = slog.LevelError
		}
		log.LogAttrs(c.Context(), level, "http_request",
			slog.String("request_id", RequestID(c)),
			slog.String("method", c.Method()),
			slog.String("route", c.Route().Path),
			slog.Int("status", status),
			slog.Duration("duration", time.Since(start)),
		)
		return err
	}
}

func securityHeaders(c fiber.Ctx) error {
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("X-Frame-Options", "DENY")
	c.Set("Referrer-Policy", "no-referrer")
	c.Set("Cache-Control", "no-store")
	return c.Next()
}

func errorHandler(log *slog.Logger) fiber.ErrorHandler {
	return func(c fiber.Ctx, err error) error {
		var fe *fiber.Error
		if errors.As(err, &fe) {
			// Framework errors (body too large, method not allowed, …) keep
			// their status but get the canonical envelope.
			err = apierr.New(fe.Code, codeFor(fe.Code), "")
		}
		status, env := apierr.Render(err, RequestID(c))
		if status >= 500 {
			log.Error("request failed", "request_id", RequestID(c), "error", err)
		}
		return c.Status(status).JSON(env)
	}
}

func codeFor(status int) string {
	switch status {
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusRequestEntityTooLarge:
		return "payload_too_large"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusServiceUnavailable:
		return "unavailable"
	}
	if status >= 500 {
		return "internal"
	}
	return "bad_request"
}
