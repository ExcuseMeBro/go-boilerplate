-- Transactional outbox (see internal/platform/outbox). Read by the relay that
-- publishes to Redis Streams.
CREATE TABLE outbox_events (
    event_id     UUID PRIMARY KEY,
    event_type   TEXT NOT NULL CHECK (event_type <> ''),
    aggregate_id TEXT NOT NULL CHECK (aggregate_id <> ''),
    payload      JSONB NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at TIMESTAMPTZ
);
CREATE INDEX outbox_events_unpublished ON outbox_events (created_at) WHERE published_at IS NULL;
