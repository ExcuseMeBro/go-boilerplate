// Package config reads typed, validated settings from the environment.
//
// Every service builds its own Config from a Reader, so each binary fails fast
// at startup on a missing or malformed value instead of misbehaving later.
// Secrets are never echoed back in error messages.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// LookupFunc matches os.LookupEnv; tests pass a map-backed function.
type LookupFunc func(string) (string, bool)

// Reader accumulates every problem so one startup reports all of them.
type Reader struct {
	lookup LookupFunc
	errs   []error
}

// FromEnv reads the process environment.
func FromEnv() *Reader { return New(os.LookupEnv) }

// New reads from lookup.
func New(lookup LookupFunc) *Reader { return &Reader{lookup: lookup} }

// Err returns every collected problem, or nil.
func (r *Reader) Err() error { return errors.Join(r.errs...) }

func (r *Reader) fail(key, reason string) {
	r.errs = append(r.errs, fmt.Errorf("%s: %s", key, reason))
}

func (r *Reader) raw(key string) (string, bool) {
	v, ok := r.lookup(key)
	v = strings.TrimSpace(v)
	return v, ok && v != ""
}

// String returns the value or def.
func (r *Reader) String(key, def string) string {
	if v, ok := r.raw(key); ok {
		return v
	}
	return def
}

// Required returns the value or records an error.
func (r *Reader) Required(key string) string {
	v, ok := r.raw(key)
	if !ok {
		r.fail(key, "is required")
	}
	return v
}

// Secret is Required with a minimum length. The value is never printed.
func (r *Reader) Secret(key string, minLen int) string {
	v := r.Required(key)
	if v != "" && len(v) < minLen {
		r.fail(key, fmt.Sprintf("must be at least %d bytes", minLen))
	}
	return v
}

// Int returns an integer within [min, max], or def when unset.
func (r *Reader) Int(key string, def, minV, maxV int) int {
	v, ok := r.raw(key)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < minV || n > maxV {
		r.fail(key, fmt.Sprintf("must be an integer in [%d, %d]", minV, maxV))
		return def
	}
	return n
}

// Duration returns a positive Go duration ("15m", "2s"), or def when unset.
func (r *Reader) Duration(key string, def time.Duration) time.Duration {
	v, ok := r.raw(key)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		r.fail(key, "must be a positive duration such as 30s or 15m")
		return def
	}
	return d
}

// Bool accepts true/false/1/0, or def when unset.
func (r *Reader) Bool(key string, def bool) bool {
	v, ok := r.raw(key)
	if !ok {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		r.fail(key, "must be true or false")
		return def
	}
	return b
}

// URL returns an absolute http(s) URL without a path, query or credentials.
// It is meant for internal upstream origins such as http://auth:8081.
func (r *Reader) URL(key, def string) string {
	v := r.String(key, def)
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		r.fail(key, "must be an http(s) origin such as http://host:port")
		return def
	}
	return strings.TrimSuffix(v, "/")
}

// List splits a comma-separated value, dropping empty items.
func (r *Reader) List(key string, def []string) []string {
	v, ok := r.raw(key)
	if !ok {
		return def
	}
	var out []string
	for _, item := range strings.Split(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// Common holds the settings every service shares.
type Common struct {
	Service         string
	Env             string
	HTTPAddr        string
	LogLevel        string
	ShutdownTimeout time.Duration
}

// ReadCommon reads the shared settings; defaultAddr differs per service.
func ReadCommon(r *Reader, service, defaultAddr string) Common {
	c := Common{
		Service:         service,
		Env:             r.String("APP_ENV", "development"),
		HTTPAddr:        r.String("HTTP_ADDR", defaultAddr),
		LogLevel:        r.String("LOG_LEVEL", "info"),
		ShutdownTimeout: r.Duration("SHUTDOWN_TIMEOUT", 10*time.Second),
	}
	switch c.Env {
	case "development", "test", "production":
	default:
		r.fail("APP_ENV", "must be development, test or production")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		r.fail("LOG_LEVEL", "must be debug, info, warn or error")
	}
	return c
}

// Production reports whether the service runs in production.
func (c Common) Production() bool { return c.Env == "production" }
