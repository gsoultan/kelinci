// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/rabbitmq/amqp091-go"
)

type publisherOptions struct {
	mandatory bool
	confirms  bool
	log       *slog.Logger
}

// PublisherOption configures a Publisher.
type PublisherOption func(*publisherOptions)

// WithoutConfirms turns off publisher confirms.
//
// Confirms are on by default. Without them Publish returns as soon as the
// frame reaches the socket, which says nothing about whether the broker took
// the message — the previous publisher returned nil in exactly that
// situation, and the NotifyConfirm channel it allocated was never read by
// anything.
func WithoutConfirms() PublisherOption {
	return func(o *publisherOptions) { o.confirms = false }
}

// WithMandatory makes the broker hand back messages it cannot route, which
// Publish reports as ErrUnroutable.
//
// Without this, a message with no matching binding is discarded silently.
func WithMandatory() PublisherOption {
	return func(o *publisherOptions) { o.mandatory = true }
}

// WithPublisherLogger routes the publisher's logging. The default discards.
func WithPublisherLogger(l *slog.Logger) PublisherOption {
	return func(o *publisherOptions) { o.log = orNopLogger(l) }
}

// pending is one publish waiting for its confirmation.
type pending struct {
	done chan struct{}
	err  error
	once sync.Once
}

func (p *pending) resolve(err error) {
	p.once.Do(func() {
		p.err = err
		close(p.done)
	})
}

// Publisher sends messages, and by default waits for the broker to confirm it
// has them.
//
// It holds one long-lived channel rather than opening and closing one per
// message. Channel open and close are each a round trip, so the previous
// implementation spent three on every publish where one would do.
type Publisher struct {
	conn *Connection
	opts publisherOptions

	mu      sync.Mutex
	ch      *amqp091.Channel
	gen     uint64
	nextTag uint64
	pending map[uint64]*pending
	byMsgID map[string]uint64
	closed  bool

	msgSeq atomic.Uint64
}

// NewPublisher builds a publisher on conn.
func NewPublisher(conn *Connection, opts ...PublisherOption) (*Publisher, error) {
	if conn == nil {
		return nil, errors.New("kelinci: publisher needs a connection")
	}

	o := publisherOptions{confirms: true, log: nopLogger}
	for _, opt := range opts {
		opt(&o)
	}

	return &Publisher{
		conn:    conn,
		opts:    o,
		pending: make(map[uint64]*pending),
		byMsgID: make(map[string]uint64),
	}, nil
}

// Publish sends m to exchange with the given routing key.
//
// With confirms on — the default — it returns once the broker has accepted the
// message, or ErrNacked if the broker refused it. With WithMandatory it
// returns ErrUnroutable when nothing was bound to receive it. The caller's
// context bounds the wait.
//
// It no longer copies its arguments into publisher fields first: those writes
// made a Publisher shared between goroutines race on every call.
func (p *Publisher) Publish(ctx context.Context, exchange, key string, m *Message) error {
	if m == nil {
		return errors.New("kelinci: publish needs a message")
	}
	if p.isClosed() {
		return ErrClosed
	}

	if err := p.conn.Ensure(ctx); err != nil {
		return err
	}

	pub := publishingOf(m)
	if p.opts.mandatory && pub.MessageId == "" {
		// A returned message arrives carrying only its own properties, so
		// without an id there is no way to match it back to the caller
		// waiting on it.
		pub.MessageId = p.newMessageID()
	}

	tag, waiter, err := p.send(ctx, exchange, key, pub)
	if err != nil {
		return err
	}
	if waiter == nil {
		return nil
	}
	defer p.forget(tag, pub.MessageId)

	select {
	case <-waiter.done:
		return waiter.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// send writes the message and registers a waiter for its confirmation.
//
// The lock is held across tag assignment and the write so that delivery tags
// stay in step with publish order; the wait itself happens outside, so many
// publishes can be in flight at once.
func (p *Publisher) send(ctx context.Context, exchange, key string, pub amqp091.Publishing) (uint64, *pending, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return 0, nil, ErrClosed
	}

	ch, err := p.channelLocked()
	if err != nil {
		return 0, nil, err
	}

	var (
		tag    uint64
		waiter *pending
	)
	if p.opts.confirms {
		p.nextTag++
		tag = p.nextTag
		waiter = &pending{done: make(chan struct{})}
		p.pending[tag] = waiter
		if pub.MessageId != "" {
			p.byMsgID[pub.MessageId] = tag
		}
	}

	// immediate is gone: RabbitMQ dropped support in 3.0 and answers
	// NOT_IMPLEMENTED, closing the channel. Offering it was a way to break
	// publishing with a single boolean.
	if err := ch.PublishWithContext(ctx, exchange, key, p.opts.mandatory, false, pub); err != nil {
		if waiter != nil {
			delete(p.pending, tag)
			delete(p.byMsgID, pub.MessageId)
		}
		return 0, nil, fmt.Errorf("kelinci: publishing to %q: %w", exchange, err)
	}

	return tag, waiter, nil
}

// channelLocked returns the publish channel, opening a fresh one when the
// current one is gone or belongs to a previous connection. Callers hold p.mu.
func (p *Publisher) channelLocked() (*amqp091.Channel, error) {
	gen := p.conn.Generation()
	if p.ch != nil && !p.ch.IsClosed() && p.gen == gen {
		return p.ch, nil
	}

	if p.ch != nil {
		_ = p.ch.Close()
		p.ch = nil
	}
	// Anything still waiting was published on the channel that just went away,
	// and its confirmation is never coming.
	p.failPendingLocked(ErrConnectionClosed)

	ch, err := p.conn.Channel()
	if err != nil {
		return nil, err
	}

	if p.opts.confirms {
		if err := ch.Confirm(false); err != nil {
			_ = ch.Close()
			return nil, fmt.Errorf("kelinci: enabling publisher confirms: %w", err)
		}
		go p.drainConfirms(ch.NotifyPublish(make(chan amqp091.Confirmation, 128)))
	}
	if p.opts.mandatory {
		go p.drainReturns(ch.NotifyReturn(make(chan amqp091.Return, 32)))
	}

	p.ch = ch
	p.gen = gen
	p.nextTag = 0
	return ch, nil
}

// drainConfirms resolves waiters as the broker answers. It exits when the
// channel it belongs to closes.
func (p *Publisher) drainConfirms(confirms <-chan amqp091.Confirmation) {
	for c := range confirms {
		var err error
		if !c.Ack {
			err = ErrNacked
		}

		p.mu.Lock()
		w := p.pending[c.DeliveryTag]
		delete(p.pending, c.DeliveryTag)
		p.mu.Unlock()

		if w != nil {
			w.resolve(err)
		}
	}
}

// drainReturns reports messages the broker could not route.
//
// A return arrives before the confirmation for the same message, and confirms
// carry a delivery tag while returns do not — so they are matched by message
// id, which Publish fills in when mandatory is set and the caller left it
// empty.
func (p *Publisher) drainReturns(returns <-chan amqp091.Return) {
	for r := range returns {
		p.mu.Lock()
		tag, ok := p.byMsgID[r.MessageId]
		var w *pending
		if ok {
			w = p.pending[tag]
			delete(p.pending, tag)
			delete(p.byMsgID, r.MessageId)
		}
		p.mu.Unlock()

		if w == nil {
			p.opts.log.Warn("kelinci: message returned but not matched",
				"exchange", r.Exchange, "routing_key", r.RoutingKey,
				"reply_code", r.ReplyCode, "reply_text", r.ReplyText)
			continue
		}

		w.resolve(fmt.Errorf("%w: %s (%d) exchange=%q key=%q",
			ErrUnroutable, r.ReplyText, r.ReplyCode, r.Exchange, r.RoutingKey))
	}
}

func (p *Publisher) forget(tag uint64, msgID string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	delete(p.pending, tag)
	if msgID != "" {
		delete(p.byMsgID, msgID)
	}
}

func (p *Publisher) failPendingLocked(err error) {
	for tag, w := range p.pending {
		w.resolve(err)
		delete(p.pending, tag)
	}
	clear(p.byMsgID)
}

func (p *Publisher) newMessageID() string {
	return fmt.Sprintf("kelinci-%s-%d", p.conn.Name(), p.msgSeq.Add(1))
}

func (p *Publisher) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// Close releases the publish channel and fails anything still waiting. The
// underlying connection is left alone; it may be shared.
func (p *Publisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return nil
	}
	p.closed = true
	p.failPendingLocked(ErrClosed)

	if p.ch != nil {
		err := p.ch.Close()
		p.ch = nil
		return err
	}
	return nil
}
