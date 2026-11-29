// Package outbox implements the transactional outbox: a service writes its
// domain change and the event in one database transaction, and a relay later
// publishes unpublished rows. No event is lost when the broker is down, and
// none is published for a change that rolled back.
//
// Each owning service creates the outbox_events table in its own migrations
// (see internal/auth/migrations/0002_outbox.sql).
package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/events"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Append records an event inside the caller's transaction and returns its id.
func Append(ctx context.Context, tx pgx.Tx, eventType, aggregateID string, payload any) (string, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	if eventType == "" || aggregateID == "" {
		return "", errors.New("outbox: event type and aggregate id are required")
	}
	id := uuid.NewString()
	_, err = tx.Exec(ctx, `INSERT INTO outbox_events (event_id, event_type, aggregate_id, payload) VALUES ($1, $2, $3, $4)`,
		id, eventType, aggregateID, body)
	return id, err
}

// Relay publishes pending rows in creation order.
type Relay struct {
	Pool      *pgxpool.Pool
	Publisher events.Publisher
	Logger    *slog.Logger
	Batch     int
	Interval  time.Duration
}

// Run polls until ctx is cancelled. Rows are locked with SKIP LOCKED, so any
// number of replicas can run the relay without publishing a row concurrently.
func (r *Relay) Run(ctx context.Context) {
	if r.Logger == nil {
		r.Logger = slog.Default()
	}
	if r.Interval == 0 {
		r.Interval = time.Second
	}
	t := time.NewTicker(r.Interval)
	defer t.Stop()
	for {
		for {
			n, err := r.Flush(ctx)
			if err != nil && ctx.Err() == nil {
				r.Logger.Warn("outbox flush failed", "error", err)
			}
			if err != nil || n < r.batch() {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (r *Relay) batch() int {
	if r.Batch <= 0 {
		return 100
	}
	return r.Batch
}

// Flush publishes one batch and returns how many rows it published. A row is
// marked published only after the broker accepted it; a crash in between
// republishes it, which consumers absorb by deduplicating on event id.
func (r *Relay) Flush(ctx context.Context) (int, error) {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `SELECT event_id, event_type, aggregate_id, payload, created_at
		FROM outbox_events WHERE published_at IS NULL
		ORDER BY created_at, event_id LIMIT $1 FOR UPDATE SKIP LOCKED`, r.batch())
	if err != nil {
		return 0, err
	}
	var pending []events.Event
	for rows.Next() {
		var e events.Event
		if err := rows.Scan(&e.ID, &e.Type, &e.AggregateID, &e.Payload, &e.OccurredAt); err != nil {
			rows.Close()
			return 0, err
		}
		pending = append(pending, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	published := make([]string, 0, len(pending))
	var publishErr error
	for _, e := range pending {
		if publishErr = r.Publisher.Publish(ctx, e); publishErr != nil {
			break // keep order: stop at the first failure
		}
		published = append(published, e.ID)
	}
	if len(published) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE outbox_events SET published_at = now() WHERE event_id = ANY($1::uuid[])`, published); err != nil {
			return 0, err
		}
		if err := tx.Commit(ctx); err != nil {
			return 0, err
		}
	}
	return len(published), publishErr
}
