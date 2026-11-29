// Package events moves domain events between services over Redis Streams.
//
// Delivery is at-least-once: a publisher may send an event twice (for example
// after a crash between publish and bookkeeping), so every consumer must be
// idempotent on Event.ID. See internal/notes for the inbox pattern.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Event is the wire format shared by every service.
type Event struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	AggregateID string          `json:"aggregate_id"`
	Payload     json.RawMessage `json:"payload"`
	OccurredAt  time.Time       `json:"occurred_at"`
}

// Event types. Keep names past-tense and versioned by payload shape.
const (
	TypeUserRegistered = "user.registered"
)

// UserRegistered is the payload of TypeUserRegistered.
type UserRegistered struct {
	UserID string `json:"user_id"`
	Email  string `json:"email"`
}

// Publisher sends events. The outbox relay is its only production caller.
type Publisher interface {
	Publish(ctx context.Context, e Event) error
}

// Bus publishes to and consumes from one Redis stream.
type Bus struct {
	rdb    *redis.Client
	stream string
	maxLen int64
}

// NewBus wraps a Redis client. The stream is trimmed to roughly maxLen entries.
func NewBus(rdb *redis.Client, stream string, maxLen int64) *Bus {
	if maxLen <= 0 {
		maxLen = 100_000
	}
	return &Bus{rdb: rdb, stream: stream, maxLen: maxLen}
}

// Publish appends the event to the stream.
func (b *Bus) Publish(ctx context.Context, e Event) error {
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return b.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: b.stream,
		MaxLen: b.maxLen,
		Approx: true,
		Values: map[string]any{"type": e.Type, "event": body},
	}).Err()
}

// Handler processes one event. Returning an error leaves it pending so it is
// redelivered; returning nil acknowledges it.
type Handler func(ctx context.Context, e Event) error

// ConsumerOptions configures a consumer group member.
type ConsumerOptions struct {
	Group    string
	Consumer string
	Handler  Handler
	Logger   *slog.Logger
	// Block is the XREADGROUP wait. Default 5s.
	Block time.Duration
	// ClaimIdle reclaims messages another member left pending this long. Default 1m.
	ClaimIdle time.Duration
}

// Consume runs until ctx is cancelled. It first drains this member's own
// pending messages, then reclaims stale ones and reads new ones.
func (b *Bus) Consume(ctx context.Context, o ConsumerOptions) error {
	if o.Group == "" || o.Consumer == "" || o.Handler == nil {
		return errors.New("events: group, consumer and handler are required")
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Block == 0 {
		o.Block = 5 * time.Second
	}
	if o.ClaimIdle == 0 {
		o.ClaimIdle = time.Minute
	}
	if err := b.rdb.XGroupCreateMkStream(ctx, b.stream, o.Group, "0").Err(); err != nil &&
		!strings.HasPrefix(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("events: create group: %w", err)
	}

	pendingStart := "0"
	for ctx.Err() == nil {
		// 1. Our own pending entries (a previous run crashed mid-handler).
		if pendingStart != "" {
			msgs, err := b.read(ctx, o, pendingStart)
			if err != nil {
				b.backoff(ctx, o, err)
				continue
			}
			if len(msgs) == 0 {
				pendingStart = ""
			} else {
				pendingStart = msgs[len(msgs)-1].ID
				b.handle(ctx, o, msgs)
			}
			continue
		}
		// 2. Entries a dead member left behind.
		claimed, _, err := b.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{
			Stream: b.stream, Group: o.Group, Consumer: o.Consumer,
			MinIdle: o.ClaimIdle, Start: "0-0", Count: 32,
		}).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			b.backoff(ctx, o, err)
			continue
		}
		b.handle(ctx, o, claimed)
		// 3. New entries.
		msgs, err := b.read(ctx, o, ">")
		if err != nil {
			b.backoff(ctx, o, err)
			continue
		}
		b.handle(ctx, o, msgs)
	}
	return nil
}

func (b *Bus) read(ctx context.Context, o ConsumerOptions, start string) ([]redis.XMessage, error) {
	block := o.Block
	if start != ">" {
		block = -1 // pending reads never block
	}
	res, err := b.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: o.Group, Consumer: o.Consumer,
		Streams: []string{b.stream, start}, Count: 32, Block: block,
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(res) == 0 {
		return nil, nil
	}
	return res[0].Messages, nil
}

func (b *Bus) handle(ctx context.Context, o ConsumerOptions, msgs []redis.XMessage) {
	for _, m := range msgs {
		raw, _ := m.Values["event"].(string)
		var e Event
		if err := json.Unmarshal([]byte(raw), &e); err != nil || e.ID == "" || e.Type == "" {
			// A malformed entry can never succeed: acknowledge it so it does
			// not block the group, and log it for investigation.
			o.Logger.Error("dropping malformed event", "stream_id", m.ID)
			_ = b.rdb.XAck(ctx, b.stream, o.Group, m.ID).Err()
			continue
		}
		if err := o.Handler(ctx, e); err != nil {
			o.Logger.Warn("event handler failed; will retry", "event_id", e.ID, "type", e.Type, "error", err)
			continue
		}
		if err := b.rdb.XAck(ctx, b.stream, o.Group, m.ID).Err(); err != nil {
			o.Logger.Warn("event ack failed; will be redelivered", "event_id", e.ID, "error", err)
		}
	}
}

func (b *Bus) backoff(ctx context.Context, o ConsumerOptions, err error) {
	if ctx.Err() != nil {
		return
	}
	o.Logger.Warn("event consumer error", "error", err)
	t := time.NewTimer(time.Second)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
