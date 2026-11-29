package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/apierr"
	"github.com/gofiber/fiber/v3"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func do(t *testing.T, app *fiber.App, req *http.Request) (*http.Response, apierr.Envelope) {
	t.Helper()
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	var env apierr.Envelope
	body, _ := io.ReadAll(res.Body)
	_ = json.Unmarshal(body, &env)
	return res, env
}

func TestEnvelopeForUnknownRoutePanicAndInternalError(t *testing.T) {
	app := New(Options{Service: "test", Logger: quiet()})
	app.Get("/boom", func(fiber.Ctx) error { panic("secret detail") })
	app.Get("/fail", func(fiber.Ctx) error { return errors.New("db password leaked") })
	app.Use(NotFound)

	for path, want := range map[string]int{"/nope": 404, "/boom": 500, "/fail": 500} {
		res, env := do(t, app, httptest.NewRequest(http.MethodGet, path, nil))
		if res.StatusCode != want || env.Error.RequestID == "" || env.Error.RequestID != res.Header.Get(RequestIDHeader) {
			t.Fatalf("%s: status %d env %+v", path, res.StatusCode, env)
		}
		if strings.Contains(env.Error.Message, "secret") || strings.Contains(env.Error.Message, "password") {
			t.Fatalf("%s leaked internals: %+v", path, env)
		}
	}
}

func TestRequestIDTrust(t *testing.T) {
	good := "abcdef12-3456"
	for _, tc := range []struct {
		trust bool
		in    string
		keep  bool
	}{{true, good, true}, {false, good, false}, {true, "bad id\nInjected: 1", false}, {true, "short", false}} {
		app := New(Options{Service: "t", Logger: quiet(), TrustRequestID: tc.trust})
		app.Get("/", func(c fiber.Ctx) error { return c.SendString(RequestID(c)) })
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set(RequestIDHeader, tc.in)
		res, _ := do(t, app, req)
		got := res.Header.Get(RequestIDHeader)
		if (got == tc.in) != tc.keep || !ValidRequestID(got) {
			t.Fatalf("trust=%v in=%q got=%q", tc.trust, tc.in, got)
		}
	}
}

func TestReadiness(t *testing.T) {
	fail := true
	app := New(Options{Service: "t", Logger: quiet(), Checks: []Check{{Name: "db", Probe: func(context.Context) error {
		if fail {
			return errors.New("down")
		}
		return nil
	}}}})
	res, env := do(t, app, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if res.StatusCode != 503 || !env.Error.Retryable {
		t.Fatalf("expected 503 retryable, got %d %+v", res.StatusCode, env)
	}
	fail = false
	if res, _ = do(t, app, httptest.NewRequest(http.MethodGet, "/readyz", nil)); res.StatusCode != 200 {
		t.Fatalf("ready status %d", res.StatusCode)
	}
}

func TestDecodeJSON(t *testing.T) {
	app := New(Options{Service: "t", Logger: quiet(), BodyLimit: 64})
	app.Post("/", func(c fiber.Ctx) error {
		var v struct {
			Name string `json:"name"`
		}
		if err := DecodeJSON(c, &v); err != nil {
			return err
		}
		return c.SendString(v.Name)
	})
	cases := []struct {
		ctype, body string
		status      int
	}{
		{"application/json", `{"name":"ok"}`, 200},
		{"application/json; charset=utf-8", `{"name":"ok"}`, 200},
		{"text/plain", `{"name":"ok"}`, 415},
		{"application/json", `{"name":"ok","extra":1}`, 400},
		{"application/json", `{"name":"ok"}{"name":"x"}`, 400},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.ctype)
		res, env := do(t, app, req)
		if res.StatusCode != tc.status {
			t.Fatalf("%s %s: status %d %+v", tc.ctype, tc.body, res.StatusCode, env)
		}
	}
}

func TestBodyLimitAnswers413Envelope(t *testing.T) {
	app := New(Options{Service: "t", Logger: quiet(), BodyLimit: 64})
	app.Post("/", func(c fiber.Ctx) error { return c.SendStatus(200) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	defer func() { _ = app.Shutdown() }()

	res, err := http.Post("http://"+ln.Addr().String()+"/", "application/json", strings.NewReader(`{"name":"`+strings.Repeat("a", 100)+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var env apierr.Envelope
	_ = json.NewDecoder(res.Body).Decode(&env)
	if res.StatusCode != http.StatusRequestEntityTooLarge || env.Error.Code != "payload_too_large" {
		t.Fatalf("status %d env %+v", res.StatusCode, env)
	}
}
