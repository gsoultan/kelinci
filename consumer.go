// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gsoultan/kelinci/core"
	"github.com/rabbitmq/amqp091-go"
)

const argStreamOffset = "x-stream-offset"

// defaultPrefetch bounds how many messages the broker may have in flight to
// one consumer.
//
// The previous consumer never called basic.qos at all. With manual acks that
// means RabbitMQ pushes the entire ready backlog at once, so a queue that had
// built up while a service was down arrived in memory all together — and, with
// a goroutine spawned per delivery, as that many goroutines. A default is used
// rather than zero because "unbounded" is not a reasonable thing to opt into
// by accident.
const defaultPrefetch = 100

var consumerTagSeq atomic.Uint64

// Consumer reads one queue or stream. It satisfies core.Consumer, so an
// application can hold it alongside a kelinci/stream consumer without knowing
// which transport it got.
var _ core.Consumer = (*Consumer)(nil)

type consumerOptions struct {
	prefetch        int
	concurrency     int
	name            string
	autoAck         bool
	exclusive       bool
	args            core.Args
	log             *slog.Logger
	backoff         core.Backoff
	stream          bool
	startAt         core.StreamOffset
	offsets         core.OffsetStore
	checkpointEvery int
}

// ConsumerOption configures a Consumer.
type ConsumerOption func(*consumerOptions)

// WithPrefetch bounds messages in flight. Required, and non-zero, for streams.
func WithPrefetch(n int) ConsumerOption {
	return func(o *consumerOptions) { o.prefetch = n }
}

// WithConcurrency runs up to n handlers at once.
//
// Above one, message order is not preserved — there is no way to run handlers
// in parallel and still finish in order. It is therefore rejected together
// with offset tracking, which needs an ordered sequence of completions to
// checkpoint against.
func WithConcurrency(n int) ConsumerOption {
	return func(o *consumerOptions) { o.concurrency = n }
}

// WithConsumerName sets the consumer tag. Required for offset tracking.
func WithConsumerName(name string) ConsumerOption {
	return func(o *consumerOptions) { o.name = name }
}

// WithAutoAck acknowledges on delivery instead of after the handler.
//
// This trades the delivery guarantee for throughput: a message is gone the
// moment it is handed over, whether or not it was processed.
func WithAutoAck() ConsumerOption {
	return func(o *consumerOptions) { o.autoAck = true }
}

// WithExclusive asks the broker for exclusive access to the queue.
func WithExclusive() ConsumerOption {
	return func(o *consumerOptions) { o.exclusive = true }
}

// WithConsumerArgs passes extra arguments to basic.consume.
func WithConsumerArgs(args core.Args) ConsumerOption {
	return func(o *consumerOptions) { o.args = args }
}

// WithConsumerLogger routes the consumer's logging. The default discards.
func WithConsumerLogger(l *slog.Logger) ConsumerOption {
	return func(o *consumerOptions) { o.log = orNopLogger(l) }
}

// WithConsumerBackoff replaces the retry schedule between consume attempts.
func WithConsumerBackoff(b core.Backoff) ConsumerOption {
	return func(o *consumerOptions) { o.backoff = b }
}

// AsStream reads the queue as a stream, starting at startAt when there is no
// checkpoint to resume from.
func AsStream(startAt core.StreamOffset) ConsumerOption {
	return func(o *consumerOptions) {
		o.stream = true
		o.startAt = startAt
	}
}

// WithOffsetStore checkpoints stream progress so a reconnect resumes where it
// left off.
//
// Without one, a reconnecting stream consumer re-issues basic.consume with its
// fixed start offset: "next" skips everything published during the outage,
// "first" replays the entire stream. Implies AsStream.
func WithOffsetStore(s core.OffsetStore) ConsumerOption {
	return func(o *consumerOptions) {
		o.offsets = s
		o.stream = true
	}
}

// WithCheckpointEvery writes the offset every n messages instead of every one.
func WithCheckpointEvery(n int) ConsumerOption {
	return func(o *consumerOptions) { o.checkpointEvery = n }
}

// Consumer reads messages from a queue or a stream.
type Consumer struct {
	conn  *Connection
	queue string
	opts  consumerOptions
}

// NewConsumer builds a consumer on queue, rejecting combinations that cannot
// work.
//
// The queue is bound here rather than passed to Consume so that this type and
// kelinci/stream.Consumer share one signature, and therefore one interface.
func NewConsumer(conn *Connection, queue string, opts ...ConsumerOption) (*Consumer, error) {
	if conn == nil {
		return nil, errors.New("kelinci: consumer needs a connection")
	}
	if queue == "" {
		return nil, errors.New("kelinci: consumer needs a queue")
	}

	o := consumerOptions{
		prefetch:        defaultPrefetch,
		concurrency:     1,
		log:             nopLogger,
		backoff:         core.DefaultBackoff(),
		startAt:         core.OffsetNext(),
		checkpointEvery: 1,
	}
	for _, opt := range opts {
		opt(&o)
	}

	if o.concurrency < 1 {
		o.concurrency = 1
	}
	if o.checkpointEvery < 1 {
		o.checkpointEvery = 1
	}
	if o.prefetch < 0 {
		o.prefetch = 0
	}

	// RabbitMQ refuses basic.consume on a stream when the prefetch is zero.
	// Failing here beats a PRECONDITION_FAILED channel error at runtime.
	if o.stream && o.prefetch == 0 {
		return nil, core.ErrPrefetchRequired
	}
	if o.offsets != nil && o.concurrency > 1 {
		return nil, core.ErrOrderedOffsets
	}
	if o.offsets != nil && o.name == "" {
		return nil, core.ErrConsumerNameRequired
	}
	if o.stream && o.autoAck {
		return nil, errors.New("kelinci: streams require manual acknowledgement")
	}

	return &Consumer{conn: conn, queue: queue, opts: o}, nil
}

// Queue reports which queue or stream this consumer reads.
func (c *Consumer) Queue() string { return c.queue }

// Consume reads until ctx is cancelled, redialling when the connection drops.
//
// It returns nil on cancellation, after in-flight handlers have finished. The
// previous version was an infinite loop with no way in and no way out: there
// was no context, no stop, and messages in flight were simply lost at deploy
// time.
func (c *Consumer) Consume(ctx context.Context, h core.Handler) error {
	if h == nil {
		return errors.New("kelinci: consume needs a handler")
	}

	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return nil
		}

		if err := c.conn.Ensure(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}

		err := c.session(ctx, h)
		if ctx.Err() != nil {
			return nil
		}

		if err != nil {
			c.opts.log.Error("kelinci: consume session ended",
				"queue", c.queue, "attempt", attempt+1, "error", err)
		} else {
			// Attached and ran until the delivery channel closed, which is
			// what a connection drop looks like. Redial promptly.
			c.opts.log.Warn("kelinci: delivery channel closed, redialling", "queue", c.queue)
			attempt = 0
		}

		if waitErr := c.opts.backoff.Wait(ctx, attempt); waitErr != nil {
			return nil
		}
	}
}

// session attaches to the queue and blocks until the delivery channel closes.
func (c *Consumer) session(ctx context.Context, h core.Handler) error {
	ch, err := c.conn.Channel()
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()

	if c.opts.prefetch > 0 {
		if err := ch.Qos(c.opts.prefetch, 0, false); err != nil {
			return fmt.Errorf("kelinci: setting prefetch on %q: %w", c.queue, err)
		}
	}

	args, err := c.consumeArgs(ctx)
	if err != nil {
		return err
	}

	tag := c.consumerTag()

	// noLocal is always false: RabbitMQ does not implement it and answers
	// NOT_IMPLEMENTED, so offering it as an option only invited an outage.
	deliveries, err := ch.Consume(c.queue, tag, c.opts.autoAck, c.opts.exclusive, false, false, args)
	if err != nil {
		return fmt.Errorf("kelinci: consuming %q: %w", c.queue, err)
	}

	// Cancelling the consumer makes the broker stop sending and closes
	// deliveries, so the dispatch loop drains what is already in flight and
	// returns. That is the difference between a graceful stop and dropping
	// whatever was being processed.
	stopped := make(chan struct{})
	defer close(stopped)
	go func() {
		select {
		case <-ctx.Done():
			_ = ch.Cancel(tag, false)
		case <-stopped:
		}
	}()

	c.dispatch(ctx, deliveries, h)
	return nil
}

func (c *Consumer) consumerTag() string {
	if c.opts.name != "" {
		return c.opts.name
	}
	return fmt.Sprintf("kelinci-%s-%d", c.queue, consumerTagSeq.Add(1))
}

// consumeArgs resolves where in the stream to start reading.
func (c *Consumer) consumeArgs(ctx context.Context) (amqp091.Table, error) {
	args := table(c.opts.args)
	if !c.opts.stream {
		return args, nil
	}

	start := c.opts.startAt
	if c.opts.offsets != nil {
		off, ok, err := c.opts.offsets.Load(ctx, c.queue, c.opts.name)
		if err != nil {
			return nil, fmt.Errorf("kelinci: loading offset for %q: %w", c.queue, err)
		}
		if ok {
			// The checkpoint is the last message handled successfully, and
			// x-stream-offset is inclusive, so resume at the one after it.
			start = core.OffsetAt(off + 1)
		}
	}

	args[argStreamOffset] = streamOffsetArg(start)
	return args, nil
}

func (c *Consumer) dispatch(ctx context.Context, deliveries <-chan amqp091.Delivery, h core.Handler) {
	if c.opts.concurrency > 1 {
		c.dispatchConcurrent(ctx, deliveries, h)
		return
	}
	c.dispatchOrdered(ctx, deliveries, h)
}

// dispatchOrdered handles one message at a time, in order.
//
// Order is what makes offset checkpointing meaningful: the checkpoint has to
// mean "everything up to here is done", which cannot be said of a set of
// handlers that finished in an arbitrary sequence.
func (c *Consumer) dispatchOrdered(ctx context.Context, deliveries <-chan amqp091.Delivery, h core.Handler) {
	var (
		lastGood  uint64
		haveGood  bool
		stalled   bool
		sinceSave int
	)

	for d := range deliveries {
		msg := messageFromDelivery(&d)
		err := c.handle(ctx, &d, msg, h)

		if c.opts.offsets == nil || !msg.HasOffset {
			continue
		}

		if err != nil {
			// Stop advancing for the rest of this session. Moving the
			// checkpoint past a message that failed would mean a restart
			// skips it silently; leaving it put means the message is retried,
			// which is the guarantee worth keeping.
			stalled = true
			c.opts.log.Error("kelinci: stream handler failed, checkpoint held",
				"queue", c.queue, "offset", msg.Offset, "error", err)
			continue
		}
		if stalled {
			continue
		}

		lastGood, haveGood = msg.Offset, true
		if sinceSave++; sinceSave >= c.opts.checkpointEvery {
			c.saveOffset(ctx, lastGood)
			sinceSave = 0
		}
	}

	if haveGood && sinceSave > 0 {
		c.saveOffset(ctx, lastGood)
	}
}

// dispatchConcurrent runs up to concurrency handlers at once and waits for
// them before returning.
//
// The previous implementation was `go d(m)` per delivery with nothing bounding
// it, so a backlog became as many goroutines as there were messages.
func (c *Consumer) dispatchConcurrent(ctx context.Context, deliveries <-chan amqp091.Delivery, h core.Handler) {
	sem := make(chan struct{}, c.opts.concurrency)
	var wg sync.WaitGroup

	for d := range deliveries {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			// Stop taking new work, then fall out and wait for what is running.
		}
		if ctx.Err() != nil {
			break
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			_ = c.handle(ctx, &d, messageFromDelivery(&d), h)
		}()
	}

	wg.Wait()
}

// handle runs the handler and settles the delivery according to the result.
func (c *Consumer) handle(ctx context.Context, d *amqp091.Delivery, msg *core.Message, h core.Handler) error {
	err := c.invoke(ctx, msg, h)

	if c.opts.autoAck {
		return err
	}

	switch {
	case err == nil:
		c.settle(d.Ack(false), "ack", msg)

	case msg.HasOffset:
		// A stream is an append-only log. A message cannot be put back and
		// rejecting it does not remove it, so the ack happens either way — on
		// a stream it is flow control, not deletion. What changes on failure
		// is that the checkpoint stops moving.
		c.settle(d.Ack(false), "ack", msg)

	case errors.Is(err, core.ErrRequeue):
		c.settle(d.Nack(false, true), "requeue", msg)

	default:
		// Dead-letter rather than requeue. A message that can never succeed
		// would otherwise come straight back and spin forever.
		c.settle(d.Nack(false, false), "dead-letter", msg)
	}

	return err
}

func (c *Consumer) settle(err error, action string, msg *core.Message) {
	if err != nil {
		c.opts.log.Error("kelinci: settling delivery failed",
			"action", action, "message_id", msg.MessageID, "error", err)
	}
}

// invoke calls the handler, converting a panic into an error.
//
// A panicking handler used to take the process with it, since each ran in a
// bare goroutine. Here it fails one message.
func (c *Consumer) invoke(ctx context.Context, msg *core.Message, h core.Handler) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("kelinci: handler panicked: %v", r)
			c.opts.log.Error("kelinci: handler panicked",
				"message_id", msg.MessageID, "panic", r, "stack", string(debug.Stack()))
		}
	}()

	return h.Handle(ctx, msg)
}

func (c *Consumer) saveOffset(ctx context.Context, offset uint64) {
	// Detached from ctx: a cancelled consumer still wants its progress
	// recorded, or the work it just finished is replayed on the next start.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	if err := c.opts.offsets.Save(saveCtx, c.queue, c.opts.name, offset); err != nil {
		c.opts.log.Error("kelinci: saving offset failed",
			"queue", c.queue, "consumer", c.opts.name, "offset", offset, "error", err)
	}
}
