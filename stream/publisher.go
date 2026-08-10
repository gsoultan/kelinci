// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package stream

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/gsoultan/kelinci/core"
	rstream "github.com/rabbitmq/rabbitmq-stream-go-client/pkg/stream"
)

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

type publisherOptions struct {
	name           string
	confirmTimeout time.Duration
	batchSize      int
	log            *slog.Logger
}

// PublisherOption configures a Publisher.
type PublisherOption func(*publisherOptions)

// WithProducerName turns on broker-side deduplication.
//
// The broker then discards any message whose publishing id it has already
// seen, which makes a retry after an ambiguous failure safe. The counter is
// seeded from the broker on connect; restarting it at zero would make every
// message after a restart look like a duplicate and vanish.
func WithProducerName(name string) PublisherOption {
	return func(o *publisherOptions) { o.name = name }
}

// WithConfirmTimeout bounds how long the client waits for a confirmation
// before reporting the publish as failed.
func WithConfirmTimeout(d time.Duration) PublisherOption {
	return func(o *publisherOptions) { o.confirmTimeout = d }
}

// WithBatchSize sets how many messages the client groups into one frame.
func WithBatchSize(n int) PublisherOption {
	return func(o *publisherOptions) { o.batchSize = n }
}

// WithPublisherLogger routes the publisher's logging.
func WithPublisherLogger(l *slog.Logger) PublisherOption {
	return func(o *publisherOptions) { o.log = l }
}

// Publisher writes to one stream and waits for the broker to confirm.
type Publisher struct {
	producer *rstream.Producer
	stream   string
	log      *slog.Logger

	mu      sync.Mutex
	pending map[int64]*pending
	seq     int64
	closed  bool
}

// NewPublisher opens a producer on streamName.
func (e *Environment) NewPublisher(streamName string, opts ...PublisherOption) (*Publisher, error) {
	if streamName == "" {
		return nil, errors.New("kelinci/stream: publisher needs a stream name")
	}

	o := publisherOptions{log: e.log}
	for _, opt := range opts {
		opt(&o)
	}
	o.log = orDiscard(o.log)

	producerOpts := rstream.NewProducerOptions().
		SetClientProvidedName("kelinci-" + streamName)
	if o.name != "" {
		producerOpts.SetProducerName(o.name)
	}
	if o.confirmTimeout > 0 {
		producerOpts.SetConfirmationTimeOut(o.confirmTimeout)
	}
	if o.batchSize > 0 {
		producerOpts.SetBatchSize(o.batchSize)
	}

	producer, err := e.env.NewProducer(streamName, producerOpts)
	if err != nil {
		return nil, fmt.Errorf("kelinci/stream: opening producer on %q: %w", streamName, err)
	}

	p := &Publisher{
		producer: producer,
		stream:   streamName,
		log:      o.log,
		pending:  make(map[int64]*pending),
	}

	// Deduplication is keyed on the publishing id, and the broker drops
	// anything at or below the highest it has recorded. Seeding from the
	// broker is what keeps a restart from publishing into that dead zone.
	if o.name != "" {
		last, err := producer.GetLastPublishingId()
		if err != nil {
			_ = producer.Close()
			return nil, fmt.Errorf("kelinci/stream: reading last publishing id for %q: %w", o.name, err)
		}
		p.seq = last
	}

	go p.drain(producer.NotifyPublishConfirmation())

	return p, nil
}

// Publish sends m and returns once the broker has confirmed it.
func (p *Publisher) Publish(ctx context.Context, m *core.Message) error {
	if m == nil {
		return errors.New("kelinci/stream: publish needs a message")
	}

	msg := toStreamMessage(m)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return core.ErrClosed
	}
	p.seq++
	id := p.seq
	msg.SetPublishingId(id)

	waiter := &pending{done: make(chan struct{})}
	p.pending[id] = waiter
	p.mu.Unlock()

	if err := p.producer.Send(msg); err != nil {
		p.forget(id)
		return fmt.Errorf("kelinci/stream: publishing to %q: %w", p.stream, err)
	}

	select {
	case <-waiter.done:
		return waiter.err
	case <-ctx.Done():
		p.forget(id)
		return ctx.Err()
	}
}

// drain resolves waiters as confirmations arrive, and fails anything still
// outstanding when the producer goes away — those confirmations are never
// coming, and a caller blocked on one would wait forever.
func (p *Publisher) drain(confirms rstream.ChannelPublishConfirm) {
	for batch := range confirms {
		for _, status := range batch {
			id := status.GetPublishingId()

			p.mu.Lock()
			waiter := p.pending[id]
			delete(p.pending, id)
			p.mu.Unlock()

			if waiter == nil {
				continue
			}

			if status.IsConfirmed() {
				waiter.resolve(nil)
				continue
			}

			err := status.GetError()
			if err == nil {
				err = core.ErrNacked
			}
			waiter.resolve(fmt.Errorf("kelinci/stream: publishing to %q: %w", p.stream, err))
		}
	}

	p.failAll(core.ErrConnectionClosed)
}

func (p *Publisher) forget(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.pending, id)
}

func (p *Publisher) failAll(err error) {
	p.mu.Lock()
	waiters := make([]*pending, 0, len(p.pending))
	for id, w := range p.pending {
		waiters = append(waiters, w)
		delete(p.pending, id)
	}
	p.mu.Unlock()

	for _, w := range waiters {
		w.resolve(err)
	}
}

// Close releases the producer and fails anything still waiting.
func (p *Publisher) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()

	p.failAll(core.ErrClosed)

	if err := p.producer.Close(); err != nil && !errors.Is(err, rstream.AlreadyClosed) {
		return fmt.Errorf("kelinci/stream: closing producer on %q: %w", p.stream, err)
	}
	return nil
}
