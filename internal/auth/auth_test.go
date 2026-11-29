package auth

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/apierr"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/authjwt"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/httpx"
	"github.com/gofiber/fiber/v3"
	"golang.org/x/crypto/bcrypt"
)

type memStore struct {
	mu    sync.Mutex
	users map[string]account
}

func (m *memStore) Create(_ context.Context, a account) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.users {
		if u.Email == a.Email {
			return ErrEmailTaken
		}
	}
	m.users[a.ID] = a
	return nil
}

func (m *memStore) ByEmail(_ context.Context, email string) (account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.users {
		if u.Email == email {
			return u, nil
		}
	}
	return account{}, ErrNotFound
}

func (m *memStore) ByID(_ context.Context, id string) (account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.users[id]; ok {
		return u, nil
	}
	return account{}, ErrNotFound
}

func newApp(t *testing.T) (*fiber.App, *memStore, *authjwt.Manager) {
	t.Helper()
	tokens, err := authjwt.New(strings.Repeat("s", 32), "auth", "api", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	store := &memStore{users: map[string]account{}}
	svc, err := NewService(store, tokens, bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	app := httpx.New(httpx.Options{Service: "auth", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	Routes(app, svc, tokens)
	return app, store, tokens
}

func call(t *testing.T, app *fiber.App, method, path, body, token string, out any) int {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

func TestRegisterLoginMe(t *testing.T) {
	app, store, _ := newApp(t)

	var reg Session
	if code := call(t, app, http.MethodPost, "/api/v1/auth/register", `{"email":"  Ada@Example.com ","password":"correct horse"}`, "", &reg); code != 201 {
		t.Fatalf("register status %d", code)
	}
	if reg.User.Email != "ada@example.com" || reg.AccessToken == "" || reg.TokenType != "Bearer" || reg.ExpiresIn != 60 {
		t.Fatalf("unexpected session %+v", reg)
	}
	stored := store.users[reg.User.ID]
	if bcrypt.CompareHashAndPassword([]byte(stored.PasswordHash), []byte("correct horse")) != nil {
		t.Fatal("password not stored as bcrypt hash")
	}

	var env apierr.Envelope
	if code := call(t, app, http.MethodPost, "/api/v1/auth/register", `{"email":"ada@example.com","password":"another one"}`, "", &env); code != 409 || env.Error.Code != "email_taken" {
		t.Fatalf("duplicate: %d %+v", code, env)
	}

	var login Session
	if code := call(t, app, http.MethodPost, "/api/v1/auth/login", `{"email":"ADA@example.com","password":"correct horse"}`, "", &login); code != 200 {
		t.Fatalf("login status %d", code)
	}
	var me struct{ User User }
	if code := call(t, app, http.MethodGet, "/api/v1/auth/me", "", login.AccessToken, &me); code != 200 || me.User.ID != reg.User.ID {
		t.Fatalf("me: %d %+v", code, me)
	}
	if strings.Contains(mustJSON(me), "password") {
		t.Fatal("me leaks password data")
	}
}

func TestLoginDoesNotRevealAccounts(t *testing.T) {
	app, _, _ := newApp(t)
	call(t, app, http.MethodPost, "/api/v1/auth/register", `{"email":"bob@example.com","password":"password-1"}`, "", nil)

	var wrong, unknown apierr.Envelope
	c1 := call(t, app, http.MethodPost, "/api/v1/auth/login", `{"email":"bob@example.com","password":"password-2"}`, "", &wrong)
	c2 := call(t, app, http.MethodPost, "/api/v1/auth/login", `{"email":"nobody@example.com","password":"password-2"}`, "", &unknown)
	if c1 != 401 || c2 != 401 || wrong.Error.Code != unknown.Error.Code || wrong.Error.Message != unknown.Error.Message {
		t.Fatalf("responses differ: %d %+v / %d %+v", c1, wrong, c2, unknown)
	}
}

func TestValidation(t *testing.T) {
	app, _, _ := newApp(t)
	cases := map[string]int{
		`{"email":"not-an-email","password":"password-1"}`:                422,
		`{"email":"Name <a@b.co>","password":"password-1"}`:               422,
		`{"email":"a@b.co","password":"short"}`:                           422,
		`{"email":"a@b.co","password":"` + strings.Repeat("p", 73) + `"}`: 422,
		`{"email":"a@b.co","password":"password-1","admin":true}`:         400,
		`not json`: 400,
	}
	for body, want := range cases {
		var env apierr.Envelope
		if code := call(t, app, http.MethodPost, "/api/v1/auth/register", body, "", &env); code != want {
			t.Errorf("%s: status %d want %d (%+v)", body, code, want, env)
		}
	}
}

func TestMeRejectsBadTokensAndDeletedUsers(t *testing.T) {
	app, store, tokens := newApp(t)
	if code := call(t, app, http.MethodGet, "/api/v1/auth/me", "", "", nil); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	ghost, _ := tokens.Issue("00000000-0000-0000-0000-000000000001", "", "")
	if code := call(t, app, http.MethodGet, "/api/v1/auth/me", "", ghost, nil); code != 401 {
		t.Fatalf("deleted user: %d", code)
	}
	_ = store
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
