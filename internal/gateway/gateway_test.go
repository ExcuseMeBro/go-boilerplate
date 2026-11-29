package gateway

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/apierr"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/httpx"
)

func TestProxyRateLimitAndErrors(t *testing.T) {
	var seenID, seenPath, seenAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenID, seenPath, seenAuth = r.Header.Get(httpx.RequestIDHeader), r.URL.RequestURI(), r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	app, err := New(Config{
		Routes: []Route{
			{Prefix: "/api/v1/auth", Upstreams: []string{upstream.URL}, RatePerMinute: 2},
			{Prefix: "/api/v1/down", Upstreams: []string{"http://127.0.0.1:1"}},
		},
		AllowedOrigins: []string{"https://app.example.com"},
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me?x=1", nil)
	req.Header.Set(httpx.RequestIDHeader, "client-chosen-id")
	req.Header.Set("Authorization", "Bearer abc")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || seenPath != "/api/v1/auth/me?x=1" || seenAuth != "Bearer abc" {
		t.Fatalf("proxy: %d path=%q auth=%q", res.StatusCode, seenPath, seenAuth)
	}
	if seenID == "client-chosen-id" || seenID == "" || seenID != res.Header.Get(httpx.RequestIDHeader) {
		t.Fatalf("gateway must mint the request id: upstream=%q response=%q", seenID, res.Header.Get(httpx.RequestIDHeader))
	}

	_, _ = app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil))
	res, _ = app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil))
	var env apierr.Envelope
	_ = json.NewDecoder(res.Body).Decode(&env)
	if res.StatusCode != 429 || env.Error.Code != "rate_limited" || !env.Error.Retryable {
		t.Fatalf("rate limit: %d %+v", res.StatusCode, env)
	}

	res, _ = app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/down/x", nil))
	_ = json.NewDecoder(res.Body).Decode(&env)
	if res.StatusCode != 502 || env.Error.Code != "bad_gateway" {
		t.Fatalf("down upstream: %d %+v", res.StatusCode, env)
	}

	res, _ = app.Test(httptest.NewRequest(http.MethodGet, "/internal/admin", nil))
	if res.StatusCode != 404 {
		t.Fatalf("unrouted path: %d", res.StatusCode)
	}

	pre := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/login", nil)
	pre.Header.Set("Origin", "https://evil.example.com")
	pre.Header.Set("Access-Control-Request-Method", "POST")
	res, _ = app.Test(pre)
	if res.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS allowed an unlisted origin")
	}
}

func TestInvalidConfig(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("empty routes accepted")
	}
	if _, err := New(Config{Routes: []Route{{Prefix: "api", Upstreams: []string{"http://x"}}}}); err == nil {
		t.Fatal("relative prefix accepted")
	}
}
