// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

// Command native-stream reads and writes a stream over RabbitMQ's own stream
// protocol.
//
// The difference from example/stream-over-amqp, which does the same thing over AMQP
// 0.9.1, is that the broker stores the consumer's offset. There is no
// core.OffsetStore to run and nothing to lose on restart — naming the
// consumer is enough.
//
// This needs the rabbitmq_stream plugin enabled and port 5552 reachable.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gsoultan/kelinci/core"
	"github.com/gsoultan/kelinci/stream"
)

const (
	streamName   = "events"
	consumerName = "example-reader"
	producerName = "example-writer"
)

func main() {
	if err := run(); err != nil {
		slog.Error("example exited", "error", err)
		os.Exit(1)
	}
}

func run() error {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	// The same core.Config as the AMQP side; only the port differs, and
	// stream.Connect supplies that.
	cfg, err := core.NewConfigBuilder().
		SetHost("localhost").
		SetUserName("guest").
		SetPassword("guest").
		Build()
	if err != nil {
		return fmt.Errorf("building config: %w", err)
	}

	env, err := stream.Connect(*cfg, stream.WithLogger(log))
	if err != nil {
		return fmt.Errorf("connecting to the stream endpoint: %w", err)
	}
	defer func() { _ = env.Close() }()

	// Retention should always be set: an append-only log with no limit grows
	// until the disk is full.
	if err := env.Declare(core.StreamSpec{
		Name:           streamName,
		MaxAge:         7 * 24 * time.Hour,
		MaxLengthBytes: 20 << 30,
	}); err != nil {
		return fmt.Errorf("declaring stream: %w", err)
	}

	// Naming the producer turns on broker-side deduplication, which makes a
	// retry after an ambiguous failure safe. The publishing id is seeded from
	// the broker on connect, so a restart does not publish into a dead zone.
	publisher, err := env.NewPublisher(streamName, stream.WithProducerName(producerName))
	if err != nil {
		return fmt.Errorf("opening producer: %w", err)
	}
	defer func() { _ = publisher.Close() }()

	for i := range 5 {
		pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := publisher.Publish(pubCtx, core.NewMessage(fmt.Appendf(nil, "event %d", i)))
		cancel()
		if err != nil {
			return fmt.Errorf("publishing: %w", err)
		}
	}

	// Named, and given no explicit start offset, so it resumes from wherever
	// the broker says this consumer got to.
	consumer, err := env.NewConsumer(streamName,
		stream.WithConsumerName(consumerName),
		stream.WithConsumerLogger(log),
	)
	if err != nil {
		return fmt.Errorf("opening consumer: %w", err)
	}

	if off, ok, err := env.StoredOffset(consumerName, streamName); err == nil && ok {
		log.Info("resuming", "stored_offset", off)
	}

	log.Info("reading the stream; press ctrl-c to stop")
	return consumer.Consume(ctx, core.HandlerFunc(handle))
}

// Returning nil advances the stored offset. Returning an error holds it, so
// the message is read again next time rather than skipped silently.
func handle(_ context.Context, m *core.Message) error {
	fmt.Printf("offset=%d body=%s\n", m.Offset, m.Body)
	return nil
}
