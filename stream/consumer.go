// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package stream

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/gsoultan/kelinci/core"
	"github.com/rabbitmq/rabbitmq-stream-go-client/pkg/amqp"
	rstream "github.com/rabbitmq/rabbitmq-stream-go-client/pkg/stream"
)

type consumerOptions struct {
	name           string
	startAt        core.StreamOffset
	startSet       bool
	initialCredits int16
	crcCheck       bool
	log            *slog.Logger
}

// ConsumerOption configures a Consumer.
type ConsumerOption func(*consumerOptions)

// WithConsumerName names the consumer, which is what makes the broker store
// its offset.
//
// A named consumer with no explicit start offset resumes from that stored
// offset. This is the difference from the AMQP path, where the offset is the
// caller's problem and needs a core.OffsetStore behind it.
func WithConsumerName(name string) ConsumerOption {
	return func(o *consumerOptions) { o.name = name }
}

// WithStartOffset overrides where reading begins, including for a named
// consumer that would otherwise resume.
func WithStartOffset(off core.StreamOffset) ConsumerOption {
	return func(o *consumerOptions) {
		o.startAt = off
		o.startSet = true
	}
}

// WithInitialCredits sets how many chunks the broker may send before waiting.
func WithInitialCredits(n int16) ConsumerOption {
	return func(o *consumerOptions) { o.initialCredits = n }
}

// WithCRCCheck verifies each chunk's checksum, trading throughput for the
// detection of corruption on the wire or on disk.
func WithCRCCheck() ConsumerOption {
	return func(o *consumerOptions) { o.crcCheck = true }
}

// WithConsumerLogger routes the consumer's logging.
func WithConsumerLogger(l *slog.Logger) ConsumerOption {
	return func(o *consumerOptions) { o.log = l }
}

// Consumer reads one stream.
type Consumer struct {
	env    *Environment
	stream string
	opts   consumerOptions
}

// NewConsumer prepares a consumer on streamName. Nothing is read until
// Consume is called.
func (e *Environment) NewConsumer(streamName string, opts ...ConsumerOption) (*Consumer, error) {
	if streamName == "" {
		return nil, errors.New("kelinci/stream: consumer needs a stream name")
	}

	o := consumerOptions{startAt: core.OffsetNext(), log: e.log}
	for _, opt := range opts {
		opt(&o)
	}
	o.log = orDiscard(o.log)

	return &Consumer{env: e, stream: streamName, opts: o}, nil
}

// Consume reads the stream until ctx is cancelled.
//
// Returning nil from the handler advances the stored offset; returning an
// error holds it where it is, so the message is read again on the next start
// rather than skipped silently. Once a message has failed, the offset stops
// advancing for the rest of the session — a checkpoint has to mean
// "everything up to here is done".
func (c *Consumer) Consume(ctx context.Context, h core.Handler) error {
	if h == nil {
		return errors.New("kelinci/stream: consume needs a handler")
	}

	// Ask the broker where this consumer got to, before deciding where to
	// start. Only a named consumer that was not given an explicit start has
	// anything to resume from.
	var (
		stored    uint64
		hasStored bool
	)
	if c.opts.name != "" && !c.opts.startSet {
		var err error
		if stored, hasStored, err = c.env.StoredOffset(c.opts.name, c.stream); err != nil {
			return err
		}
	}

	consumerOpts := rstream.NewConsumerOptions().
		SetOffset(c.offsetSpec(stored, hasStored)).
		SetCRCCheck(c.opts.crcCheck).
		SetClientProvidedName("kelinci-" + c.stream)

	if c.opts.name != "" {
		consumerOpts.SetConsumerName(c.opts.name)
		// Store after the handler succeeds, not on delivery. Automatic commit
		// would record progress for messages that were never processed.
		consumerOpts.SetManualCommit()
	}
	if c.opts.initialCredits > 0 {
		consumerOpts.SetInitialCredits(c.opts.initialCredits)
	}

	var (
		mu      sync.Mutex
		stalled bool
	)

	handler := func(cc rstream.ConsumerContext, msg *amqp.Message) {
		m := fromStreamMessage(msg)
		if off := cc.Consumer.GetOffset(); off >= 0 {
			m.Offset, m.HasOffset = uint64(off), true
		}

		err := invoke(ctx, m, h, c.opts.log)

		mu.Lock()
		defer mu.Unlock()

		if err != nil {
			stalled = true
			c.opts.log.Error("kelinci/stream: handler failed, offset held",
				"stream", c.stream, "offset", m.Offset, "error", err)
			return
		}
		if stalled || c.opts.name == "" {
			return
		}
		if err := cc.Consumer.StoreOffset(); err != nil {
			c.opts.log.Error("kelinci/stream: storing offset failed",
				"stream", c.stream, "offset", m.Offset, "error", err)
		}
	}

	consumer, err := c.env.env.NewConsumer(c.stream, handler, consumerOpts)
	if err != nil {
		return fmt.Errorf("kelinci/stream: consuming %q: %w", c.stream, err)
	}

	closed := consumer.NotifyClose()

	select {
	case <-ctx.Done():
		if err := consumer.Close(); err != nil && !errors.Is(err, rstream.AlreadyClosed) {
			return fmt.Errorf("kelinci/stream: closing consumer on %q: %w", c.stream, err)
		}
		return nil

	case ev := <-closed:
		if ev.Err != nil {
			return fmt.Errorf("kelinci/stream: consumer on %q closed: %w", c.stream, ev.Err)
		}
		return fmt.Errorf("kelinci/stream: consumer on %q closed: %s", c.stream, ev.Reason)
	}
}

// offsetSpec decides where reading starts, given whatever the broker has
// recorded for this consumer.
//
// It takes the stored offset rather than fetching it so that the decision
// stays testable without a broker; Consume does the query.
func (c *Consumer) offsetSpec(stored uint64, hasStored bool) rstream.OffsetSpecification {
	spec := rstream.OffsetSpecification{}

	// A named consumer that was not told otherwise resumes after its stored
	// offset — that is the reason to name it.
	//
	// LastConsumed() would do this in one call, but the client deprecated it
	// for being misleadingly named, and doing it explicitly makes the "+1"
	// visible: the offset is stored after the handler succeeds, so it is the
	// last message *handled* and reading resumes after it. That is the same
	// rule the AMQP path follows, which is worth keeping identical.
	//
	// With nothing stored there is nothing to resume from, so the configured
	// start applies.
	if c.opts.name != "" && !c.opts.startSet && hasStored {
		return spec.Offset(clampToInt64(stored + 1))
	}

	switch c.opts.startAt.Kind() {
	case core.OffsetKindFirst:
		return spec.First()
	case core.OffsetKindLast:
		return spec.Last()
	case core.OffsetKindAbsolute:
		return spec.Offset(clampToInt64(c.opts.startAt.Value()))
	case core.OffsetKindTimestamp:
		return spec.Timestamp(c.opts.startAt.Time().UnixMilli())
	default:
		return spec.Next()
	}
}
