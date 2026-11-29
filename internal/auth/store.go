package auth

import (
	"context"
	"errors"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/database"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/events"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/outbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore is the PostgreSQL Store.
type PGStore struct{ pool *pgxpool.Pool }

// NewPGStore wraps a pool.
func NewPGStore(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

// Create inserts the account and its user.registered event atomically.
func (s *PGStore) Create(ctx context.Context, a account) error {
	return database.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO users (id, email, password_hash, created_at) VALUES ($1, $2, $3, $4)`,
			a.ID, a.Email, a.PasswordHash, a.CreatedAt)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrEmailTaken
		}
		if err != nil {
			return err
		}
		_, err = outbox.Append(ctx, tx, events.TypeUserRegistered, a.ID, events.UserRegistered{UserID: a.ID, Email: a.Email})
		return err
	})
}

// ByEmail finds an account by normalised email.
func (s *PGStore) ByEmail(ctx context.Context, email string) (account, error) {
	return s.one(ctx, `SELECT id, email, created_at, password_hash FROM users WHERE email = $1`, email)
}

// ByID finds an account by id.
func (s *PGStore) ByID(ctx context.Context, id string) (account, error) {
	return s.one(ctx, `SELECT id, email, created_at, password_hash FROM users WHERE id = $1`, id)
}

func (s *PGStore) one(ctx context.Context, q string, arg string) (account, error) {
	var a account
	err := s.pool.QueryRow(ctx, q, arg).Scan(&a.ID, &a.Email, &a.CreatedAt, &a.PasswordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return account{}, ErrNotFound
	}
	return a, err
}
