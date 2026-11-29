// Package notes is an example domain service: per-user notes behind JWT
// auth. It owns its own database and reacts to user.registered events by
// creating a welcome note, using an inbox table for exactly-once handling.
package notes

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/apierr"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/events"
	"github.com/google/uuid"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Migrations returns the embedded migration files at the FS root.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err)
	}
	return sub
}

// Note is a user's note.
type Note struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ErrNotFound is returned when a note does not exist or is not the caller's.
var ErrNotFound = errors.New("notes: not found")

// Store persists notes. Every method is scoped by owner: another user's note
// is indistinguishable from a missing one.
type Store interface {
	Create(ctx context.Context, n Note) error
	Get(ctx context.Context, owner, id string) (Note, error)
	List(ctx context.Context, owner string, limit, offset int) ([]Note, error)
	Update(ctx context.Context, owner, id string, title, body *string, at time.Time) (Note, error)
	Delete(ctx context.Context, owner, id string) error
	// CreateOnce creates n unless eventID was already processed; it reports
	// whether it created the note.
	CreateOnce(ctx context.Context, eventID string, n Note) (bool, error)
}

// Service implements the use cases.
type Service struct {
	store Store
	now   func() time.Time
}

// NewService builds the service.
func NewService(store Store) *Service { return &Service{store: store, now: time.Now} }

// Input is the create/update body. Pointers distinguish "absent" in PATCH.
type Input struct {
	Title *string `json:"title"`
	Body  *string `json:"body"`
}

const (
	maxTitle = 200
	maxBody  = 10_000
)

func validate(in Input, partial bool) map[string]string {
	fields := map[string]string{}
	if in.Title == nil {
		if !partial {
			fields["title"] = "is required"
		}
	} else if t := strings.TrimSpace(*in.Title); t == "" || utf8.RuneCountInString(t) > maxTitle {
		fields["title"] = "must be 1 to 200 characters"
	}
	if in.Body != nil && utf8.RuneCountInString(*in.Body) > maxBody {
		fields["body"] = "must be at most 10000 characters"
	}
	if partial && in.Title == nil && in.Body == nil {
		fields["_"] = "provide title or body"
	}
	return fields
}

func validID(id string) bool { _, err := uuid.Parse(id); return err == nil }

var errNoteNotFound = apierr.New(404, "note_not_found", "note not found")

// Create adds a note for owner.
func (s *Service) Create(ctx context.Context, owner string, in Input) (Note, error) {
	if f := validate(in, false); len(f) > 0 {
		return Note{}, apierr.Validation(f)
	}
	now := s.now().UTC()
	n := Note{ID: uuid.NewString(), UserID: owner, Title: strings.TrimSpace(*in.Title), CreatedAt: now, UpdatedAt: now}
	if in.Body != nil {
		n.Body = *in.Body
	}
	return n, s.store.Create(ctx, n)
}

// Get returns one of owner's notes.
func (s *Service) Get(ctx context.Context, owner, id string) (Note, error) {
	if !validID(id) {
		return Note{}, errNoteNotFound
	}
	n, err := s.store.Get(ctx, owner, id)
	if errors.Is(err, ErrNotFound) {
		return Note{}, errNoteNotFound
	}
	return n, err
}

// List returns owner's notes, newest first.
func (s *Service) List(ctx context.Context, owner string, limit, offset int) ([]Note, error) {
	if limit < 1 || limit > 100 || offset < 0 || offset > 10_000 {
		return nil, apierr.Validation(map[string]string{"limit": "1..100", "offset": "0..10000"})
	}
	return s.store.List(ctx, owner, limit, offset)
}

// Update changes the provided fields of owner's note.
func (s *Service) Update(ctx context.Context, owner, id string, in Input) (Note, error) {
	if !validID(id) {
		return Note{}, errNoteNotFound
	}
	if f := validate(in, true); len(f) > 0 {
		return Note{}, apierr.Validation(f)
	}
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		in.Title = &t
	}
	n, err := s.store.Update(ctx, owner, id, in.Title, in.Body, s.now().UTC())
	if errors.Is(err, ErrNotFound) {
		return Note{}, errNoteNotFound
	}
	return n, err
}

// Delete removes owner's note.
func (s *Service) Delete(ctx context.Context, owner, id string) error {
	if !validID(id) {
		return errNoteNotFound
	}
	err := s.store.Delete(ctx, owner, id)
	if errors.Is(err, ErrNotFound) {
		return errNoteNotFound
	}
	return err
}

// HandleEvent is the bus handler. Unknown event types are acknowledged and
// ignored, so new producers never block this consumer.
func (s *Service) HandleEvent(ctx context.Context, e events.Event) error {
	if e.Type != events.TypeUserRegistered {
		return nil
	}
	var p events.UserRegistered
	if err := json.Unmarshal(e.Payload, &p); err != nil || !validID(p.UserID) || !validID(e.ID) {
		return nil // malformed: retrying cannot help
	}
	now := s.now().UTC()
	_, err := s.store.CreateOnce(ctx, e.ID, Note{
		ID:        uuid.NewString(),
		UserID:    p.UserID,
		Title:     "Welcome 👋",
		Body:      "This note was created by the notes service when it received your user.registered event.",
		CreatedAt: now,
		UpdatedAt: now,
	})
	return err
}
