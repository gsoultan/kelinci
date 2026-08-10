// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

// Command example publishes to and consumes from a classic queue.
//
// It shows the parts that are easy to leave out and expensive to miss:
// topology declared up front so it survives a reconnect, a context wired to
// SIGTERM so a deploy does not drop in-flight messages, a deadline on publish
// because it waits for the broker to confirm, and a handler that returns an
// error instead of acknowledging by hand.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gsoultan/kelinci"
)

const (
	exchange = "user.events"
	queue    = "user.registered"
	key      = "user.registered"
)

func main() {
	if err := run(); err != nil {
		slog.Error("example exited", "error", err)
		os.Exit(1)
	}
}

func run() error {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	// Cancelled on SIGINT or SIGTERM. This is what lets the consumer finish
	// what it is holding instead of losing it mid-deploy.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := kelinci.NewConfigBuilder().
		SetHost("localhost").
		SetPort("5672").
		SetUserName("guest").
		SetPassword("guest").
		SetVHost("/").
		SetConnectionName("kelinci-example").
		Build()
	if err != nil {
		return fmt.Errorf("building config: %w", err)
	}

	conn := kelinci.NewConnection("example", *cfg, kelinci.WithLogger(log))
	defer func() { _ = conn.Close() }()

	// Declared once here and re-declared automatically after every reconnect,
	// so a broker restart does not leave the consumer attaching to a queue
	// that no longer exists.
	topology := kelinci.Topology{
		Exchanges: []kelinci.ExchangeSpec{{Name: exchange, Kind: "topic"}},
		Queues:    []kelinci.QueueSpec{{Name: queue}},
		Bindings:  []kelinci.BindingSpec{{Queue: queue, Key: key, Exchange: exchange}},
	}
	if err := conn.DeclareTopology(ctx, topology); err != nil {
		return fmt.Errorf("declaring topology: %w", err)
	}

	consumer, err := kelinci.NewConsumer(conn, queue,
		kelinci.WithPrefetch(50),
		kelinci.WithConcurrency(8),
		kelinci.WithConsumerLogger(log),
	)
	if err != nil {
		return fmt.Errorf("building consumer: %w", err)
	}

	consumed := make(chan error, 1)
	go func() {
		consumed <- consumer.Consume(ctx, kelinci.Chain(
			kelinci.HandlerFunc(handle),
			logFailures(log),
		))
	}()

	publisher, err := kelinci.NewPublisher(conn,
		kelinci.WithMandatory(),
		kelinci.WithPublisherLogger(log),
	)
	if err != nil {
		return fmt.Errorf("building publisher: %w", err)
	}
	defer func() { _ = publisher.Close() }()

	// The queue is durable and already bound, so publishing before the
	// consumer has attached is safe — the messages wait in the queue. The
	// previous example raced the two and lost whatever went out first.
	for _, body := range []string{"hi", "ho"} {
		if err := publish(ctx, publisher, body, log); err != nil {
			return err
		}
	}

	log.Info("running; press ctrl-c to stop")
	<-ctx.Done()

	return <-consumed
}

func publish(ctx context.Context, p *kelinci.Publisher, body string, log *slog.Logger) error {
	// Publish waits for the broker to confirm, so it needs a deadline.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	err := p.Publish(ctx, exchange, key, kelinci.NewMessage([]byte(body)))
	switch {
	case errors.Is(err, kelinci.ErrUnroutable):
		log.Warn("nothing is bound to receive this", "body", body)
		return nil
	case err != nil:
		return fmt.Errorf("publishing %q: %w", body, err)
	}

	log.Info("published", "body", body)
	return nil
}

// handle processes one message.
//
// Returning nil acknowledges it. Returning an error dead-letters it; wrapping
// kelinci.ErrRequeue puts it back on the queue instead. Nothing here calls
// Ack, which is what made the old signature so easy to get wrong.
func handle(_ context.Context, m *kelinci.Message) error {
	fmt.Println("received:", string(m.Body))
	return nil
}

// logFailures is a Middleware: it wraps a Handler in another one.
//
// This is why Handler is an interface rather than a bare function. Bounded
// retry, dead-letter routing, tracing spans, metrics and idempotency are all
// this shape, and none of them belong inside the business logic they wrap.
func logFailures(log *slog.Logger) kelinci.Middleware {
	return func(next kelinci.Handler) kelinci.Handler {
		return kelinci.HandlerFunc(func(ctx context.Context, m *kelinci.Message) error {
			err := next.Handle(ctx, m)
			if err != nil {
				log.Error("handler failed", "message_id", m.MessageID, "error", err)
			}
			return err
		})
	}
}
