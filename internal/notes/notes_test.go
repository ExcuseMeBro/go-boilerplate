package notes

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/apierr"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/authjwt"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/events"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/httpx"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

type memStore struct {
	mu        sync.Mutex
	notes     map[string]Note
	processed map[string]bool
}

func newMem() *memStore { return &memStore{notes: map[string]Note{}, processed: map[string]bool{}} }

func (m *memStore) Create(_ context.Context, n Note) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notes[n.ID] = n
	return nil
}

func (m *memStore) Get(_ context.Context, owner, id string) (Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[id]
	if !ok || n.UserID != owner {
		return Note{}, ErrNotFound
	}
	return n, nil
}

func (m *memStore) List(_ context.Context, owner string, limit, offset int) ([]Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Note{}
	for _, n := range m.notes {
		if n.UserID == owner {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if offset > len(out) {
		return []Note{}, nil
	}
	out = out[offset:]
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memStore) Update(_ context.Context, owner, id string, title, body *string, at time.Time) (Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[id]
	if !ok || n.UserID != owner {
		return Note{}, ErrNotFound
	}
	if title != nil {
		n.Title = *title
	}
	if body != nil {
		n.Body = *body
	}
	n.UpdatedAt = at
	m.notes[id] = n
	return n, nil
}

func (m *memStore) Delete(_ context.Context, owner, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notes[id]
	if !ok || n.UserID != owner {
		return ErrNotFound
	}
	delete(m.notes, id)
	return nil
}

func (m *memStore) CreateOnce(_ context.Context, eventID string, n Note) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.processed[eventID] {
		return false, nil
	}
	m.processed[eventID] = true
	m.notes[n.ID] = n
	return true, nil
}

type fixture struct {
	app          *fiber.App
	store        *memStore
	svc          *Service
	alice, bob   string
	aliceT, bobT string
}

func setup(t *testing.T) fixture {
	t.Helper()
	tokens, err := authjwt.New(strings.Repeat("k", 32), "auth", "api", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	store := newMem()
	svc := NewService(store)
	app := httpx.New(httpx.Options{Service: "notes", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	Routes(app, svc, tokens)
	f := fixture{app: app, store: store, svc: svc, alice: uuid.NewString(), bob: uuid.NewString()}
	f.aliceT, _ = tokens.Issue(f.alice, "", "")
	f.bobT, _ = tokens.Issue(f.bob, "", "")
	return f
}

func (f fixture) call(t *testing.T, method, path, body, token string, out any) int {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := f.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

func TestCRUD(t *testing.T) {
	f := setup(t)
	var n Note
	if code := f.call(t, http.MethodPost, "/api/v1/notes", `{"title":"  Plan  ","body":"ship it"}`, f.aliceT, &n); code != 201 || n.Title != "Plan" || n.UserID != f.alice {
		t.Fatalf("create: %d %+v", code, n)
	}
	var got Note
	if code := f.call(t, http.MethodGet, "/api/v1/notes/"+n.ID, "", f.aliceT, &got); code != 200 || got.ID != n.ID {
		t.Fatalf("get: %d", code)
	}
	var upd Note
	if code := f.call(t, http.MethodPatch, "/api/v1/notes/"+n.ID, `{"body":"shipped"}`, f.aliceT, &upd); code != 200 || upd.Body != "shipped" || upd.Title != "Plan" {
		t.Fatalf("patch: %d %+v", code, upd)
	}
	var list struct{ Items []Note }
	if code := f.call(t, http.MethodGet, "/api/v1/notes?limit=10", "", f.aliceT, &list); code != 200 || len(list.Items) != 1 {
		t.Fatalf("list: %d %+v", code, list)
	}
	if code := f.call(t, http.MethodDelete, "/api/v1/notes/"+n.ID, "", f.aliceT, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if code := f.call(t, http.MethodGet, "/api/v1/notes/"+n.ID, "", f.aliceT, nil); code != 404 {
		t.Fatalf("after delete: %d", code)
	}
}

func TestOwnershipIsolation(t *testing.T) {
	f := setup(t)
	var n Note
	f.call(t, http.MethodPost, "/api/v1/notes", `{"title":"secret"}`, f.aliceT, &n)
	for _, tc := range []struct{ method, body string }{
		{http.MethodGet, ""}, {http.MethodPatch, `{"title":"pwned"}`}, {http.MethodDelete, ""},
	} {
		var env apierr.Envelope
		if code := f.call(t, tc.method, "/api/v1/notes/"+n.ID, tc.body, f.bobT, &env); code != 404 || env.Error.Code != "note_not_found" {
			t.Fatalf("bob %s alice's note: %d %+v", tc.method, code, env)
		}
	}
	var list struct{ Items []Note }
	f.call(t, http.MethodGet, "/api/v1/notes", "", f.bobT, &list)
	if len(list.Items) != 0 {
		t.Fatal("bob sees alice's notes")
	}
	if f.store.notes[n.ID].Title != "secret" {
		t.Fatal("bob modified alice's note")
	}
}

func TestValidationAndAuth(t *testing.T) {
	f := setup(t)
	if code := f.call(t, http.MethodGet, "/api/v1/notes", "", "", nil); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	cases := []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, "/api/v1/notes", `{"body":"no title"}`, 422},
		{http.MethodPost, "/api/v1/notes", `{"title":"   "}`, 422},
		{http.MethodPost, "/api/v1/notes", `{"title":"` + strings.Repeat("t", 201) + `"}`, 422},
		{http.MethodPost, "/api/v1/notes", `{"title":"x","user_id":"someone"}`, 400},
		{http.MethodPatch, "/api/v1/notes/" + uuid.NewString(), `{}`, 422},
		{http.MethodGet, "/api/v1/notes/not-a-uuid", "", 404},
		{http.MethodGet, "/api/v1/notes?limit=0", "", 422},
		{http.MethodGet, "/api/v1/notes?limit=abc", "", 422},
	}
	for _, tc := range cases {
		if code := f.call(t, tc.method, tc.path, tc.body, f.aliceT, nil); code != tc.want {
			t.Errorf("%s %s %s: %d want %d", tc.method, tc.path, tc.body, code, tc.want)
		}
	}
}

func TestWelcomeEventIsIdempotent(t *testing.T) {
	f := setup(t)
	payload, _ := json.Marshal(events.UserRegistered{UserID: f.alice, Email: "a@b.co"})
	e := events.Event{ID: uuid.NewString(), Type: events.TypeUserRegistered, AggregateID: f.alice, Payload: payload}
	for range 3 {
		if err := f.svc.HandleEvent(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.svc.HandleEvent(context.Background(), events.Event{ID: uuid.NewString(), Type: "something.else"}); err != nil {
		t.Fatal(err)
	}
	var list struct{ Items []Note }
	f.call(t, http.MethodGet, "/api/v1/notes", "", f.aliceT, &list)
	if len(list.Items) != 1 || !strings.HasPrefix(list.Items[0].Title, "Welcome") {
		t.Fatalf("expected exactly one welcome note, got %+v", list.Items)
	}
}
