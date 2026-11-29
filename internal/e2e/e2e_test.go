// Package e2e runs gateway, auth and notes in-process against real
// PostgreSQL and Redis, exercising the full path a client sees, including the
// outbox → Redis Streams → inbox event flow. Skipped unless
// TEST_DATABASE_URL and TEST_REDIS_URL are set.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ExcuseMeBro/go-boilerplate/internal/auth"
	"github.com/ExcuseMeBro/go-boilerplate/internal/gateway"
	"github.com/ExcuseMeBro/go-boilerplate/internal/notes"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/authjwt"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/database"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/database/dbtest"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/events"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/httpx"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/outbox"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/redisx"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

func listen(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	return "http://" + ln.Addr().String()
}

type client struct {
	t    *testing.T
	base string
}

func (c client) do(method, path, token string, body any, out any) int {
	c.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

func TestEndToEnd(t *testing.T) {
	redisURL := os.Getenv("TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("TEST_REDIS_URL not set")
	}
	authPool, notesPool := dbtest.Pool(t), dbtest.Pool(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	if _, err := database.Migrate(ctx, authPool, "auth", auth.Migrations()); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Migrate(ctx, notesPool, "notes", notes.Migrations()); err != nil {
		t.Fatal(err)
	}
	rdb, err := redisx.Open(ctx, redisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	stream := "e2e-" + uuid.NewString()
	t.Cleanup(func() { rdb.Del(context.Background(), stream) })
	bus := events.NewBus(rdb, stream, 0)

	tokens, _ := authjwt.New(strings.Repeat("e", 32), "auth", "api", time.Minute)

	authSvc, _ := auth.NewService(auth.NewPGStore(authPool), tokens, bcrypt.MinCost)
	authApp := httpx.New(httpx.Options{Service: "auth", Logger: log, TrustRequestID: true})
	auth.Routes(authApp, authSvc, tokens)
	authURL := listen(t, authApp)

	notesSvc := notes.NewService(notes.NewPGStore(notesPool))
	notesApp := httpx.New(httpx.Options{Service: "notes", Logger: log, TrustRequestID: true})
	notes.Routes(notesApp, notesSvc, tokens)
	notesURL := listen(t, notesApp)

	relay := &outbox.Relay{Pool: authPool, Publisher: bus, Logger: log, Interval: 50 * time.Millisecond}
	go relay.Run(ctx)
	go func() {
		_ = bus.Consume(ctx, events.ConsumerOptions{Group: "notes", Consumer: "e2e", Handler: notesSvc.HandleEvent, Logger: log, Block: 100 * time.Millisecond})
	}()

	gw, err := gateway.New(gateway.Config{
		Routes: []gateway.Route{
			{Prefix: "/api/v1/auth", Upstreams: []string{authURL}},
			{Prefix: "/api/v1/notes", Upstreams: []string{notesURL}},
		},
		Logger: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := client{t: t, base: listen(t, gw)}

	var session auth.Session
	if code := c.do(http.MethodPost, "/api/v1/auth/register", "", auth.Credentials{Email: "e2e@example.com", Password: "password-123"}, &session); code != 201 {
		t.Fatalf("register: %d", code)
	}
	if code := c.do(http.MethodPost, "/api/v1/auth/login", "", auth.Credentials{Email: "e2e@example.com", Password: "password-123"}, &session); code != 200 {
		t.Fatalf("login: %d", code)
	}

	// The welcome note arrives asynchronously via outbox → stream → inbox.
	var list struct{ Items []notes.Note }
	deadline := time.Now().Add(10 * time.Second)
	for {
		c.do(http.MethodGet, "/api/v1/notes", session.AccessToken, nil, &list)
		if len(list.Items) == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(list.Items) != 1 || !strings.HasPrefix(list.Items[0].Title, "Welcome") {
		t.Fatalf("welcome note not delivered: %+v", list.Items)
	}

	title := "From the gateway"
	var created notes.Note
	if code := c.do(http.MethodPost, "/api/v1/notes", session.AccessToken, notes.Input{Title: &title}, &created); code != 201 {
		t.Fatalf("create note: %d", code)
	}
	if code := c.do(http.MethodGet, "/api/v1/notes/"+created.ID, session.AccessToken, nil, nil); code != 200 {
		t.Fatalf("get note: %d", code)
	}

	// Redelivering the published event must not create a second welcome note.
	var published int
	_ = authPool.QueryRow(ctx, `SELECT count(*) FROM outbox_events WHERE published_at IS NOT NULL`).Scan(&published)
	if published != 1 {
		t.Fatalf("outbox published %d rows, want 1", published)
	}
	if _, err := authPool.Exec(ctx, `UPDATE outbox_events SET published_at = NULL`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	c.do(http.MethodGet, "/api/v1/notes", session.AccessToken, nil, &list)
	if len(list.Items) != 2 {
		t.Fatalf("duplicate delivery changed note count: %d", len(list.Items))
	}
}
