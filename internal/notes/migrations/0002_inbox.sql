-- Inbox: ids of events already handled, so at-least-once delivery from the
-- bus is processed exactly once.
CREATE TABLE processed_events (
    event_id     UUID PRIMARY KEY,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
