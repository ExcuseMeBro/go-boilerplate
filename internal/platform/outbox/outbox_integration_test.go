package outbox_test

import (
	"context"
	"errors"
	"testing"
	"testing/fstest"

	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/database"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/database/dbtest"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/events"
	"github.com/ExcuseMeBro/go-boilerplate/internal/platform/outbox"
	"github.com/jackc/pgx/v5"
)

const schema = `CREATE TABLE outbox_events (
    event_id UUID PRIMARY KEY, event_type TEXT NOT NULL, aggregate_id TEXT NOT NULL,
    payload JSONB NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(), published_at TIMESTAMPTZ);`

type flaky struct {
	sent   []events.Event
	failAt int
}

func (f *flaky) Publish(_ context.Context, e events.Event) error {
	if len(f.sent) == f.failAt {
		f.failAt = -1
		return errors.New("broker down")
	}
	f.sent = append(f.sent, e)
	return nil
}

func TestRelayKeepsOrderAcrossFailuresAndIgnoresRollbacks(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	if _, err := database.Migrate(ctx, pool, "t", fstest.MapFS{"0001.sql": {Data: []byte(schema)}}); err != nil {
		t.Fatal(err)
	}
	for _, agg := range []string{"a", "b", "c"} {
		if err := database.InTx(ctx, pool, func(tx pgx.Tx) error {
			_, err := outbox.Append(ctx, tx, "thing.happened", agg, map[string]string{"agg": agg})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	// A rolled-back change must never produce an event.
	_ = database.InTx(ctx, pool, func(tx pgx.Tx) error {
		_, _ = outbox.Append(ctx, tx, "thing.happened", "rolled-back", nil)
		return errors.New("abort")
	})

	pub := &flaky{failAt: 1}
	relay := &outbox.Relay{Pool: pool, Publisher: pub}
	if n, err := relay.Flush(ctx); n != 1 || err == nil {
		t.Fatalf("first flush: n=%d err=%v", n, err)
	}
	if n, err := relay.Flush(ctx); n != 2 || err != nil {
		t.Fatalf("second flush: n=%d err=%v", n, err)
	}
	if n, _ := relay.Flush(ctx); n != 0 {
		t.Fatalf("nothing left to publish, got %d", n)
	}
	var order []string
	for _, e := range pub.sent {
		order = append(order, e.AggregateID)
	}
	if len(order) != 3 || order[0] != "a" || order[1] != "b" || order[2] != "c" {
		t.Fatalf("published order %v", order)
	}
}
