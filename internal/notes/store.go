package notes

import (
	"context"
	"errors"
	"time"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/database"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore is the PostgreSQL Store.
type PGStore struct{ pool *pgxpool.Pool }

// NewPGStore wraps a pool.
func NewPGStore(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

const cols = `id, user_id, title, body, created_at, updated_at`

func scan(row pgx.Row) (Note, error) {
	var n Note
	err := row.Scan(&n.ID, &n.UserID, &n.Title, &n.Body, &n.CreatedAt, &n.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Note{}, ErrNotFound
	}
	return n, err
}

// Create inserts a note.
func (s *PGStore) Create(ctx context.Context, n Note) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO notes (`+cols+`) VALUES ($1, $2, $3, $4, $5, $6)`,
		n.ID, n.UserID, n.Title, n.Body, n.CreatedAt, n.UpdatedAt)
	return err
}

// Get returns owner's note.
func (s *PGStore) Get(ctx context.Context, owner, id string) (Note, error) {
	return scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM notes WHERE id = $1 AND user_id = $2`, id, owner))
}

// List returns owner's notes newest first.
func (s *PGStore) List(ctx context.Context, owner string, limit, offset int) ([]Note, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM notes WHERE user_id = $1
		ORDER BY created_at DESC, id DESC LIMIT $2 OFFSET $3`, owner, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Note{}
	for rows.Next() {
		n, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Update sets the non-nil fields.
func (s *PGStore) Update(ctx context.Context, owner, id string, title, body *string, at time.Time) (Note, error) {
	return scan(s.pool.QueryRow(ctx, `UPDATE notes SET
			title = COALESCE($3, title), body = COALESCE($4, body), updated_at = $5
		WHERE id = $1 AND user_id = $2 RETURNING `+cols, id, owner, title, body, at))
}

// Delete removes owner's note.
func (s *PGStore) Delete(ctx context.Context, owner, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM notes WHERE id = $1 AND user_id = $2`, id, owner)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// CreateOnce records eventID in the inbox and creates n in one transaction.
func (s *PGStore) CreateOnce(ctx context.Context, eventID string, n Note) (bool, error) {
	created := false
	err := database.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO processed_events (event_id) VALUES ($1) ON CONFLICT DO NOTHING`, eventID)
		if err != nil || tag.RowsAffected() == 0 {
			return err // duplicate delivery: nothing to do
		}
		if _, err := tx.Exec(ctx, `INSERT INTO notes (`+cols+`) VALUES ($1, $2, $3, $4, $5, $6)`,
			n.ID, n.UserID, n.Title, n.Body, n.CreatedAt, n.UpdatedAt); err != nil {
			return err
		}
		created = true
		return nil
	})
	return created && err == nil, err
}
