// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

// Command stream consumes a RabbitMQ stream over AMQP 0.9.1.
//
// This is the path that needs no plugin and no extra dependency: a stream is
// declared as a queue with x-queue-type=stream and read with an
// x-stream-offset. See kelinci/stream for the native stream protocol.
//
// The offset store is the part that matters. Over AMQP the broker does not
// remember how far a consumer has read — the client supplies the offset on
// every basic.consume. Without a store, a consumer that reconnects resumes at
// its configured start offset: "next" skips everything published during the
// outage, "first" replays the whole stream.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gsoultan/kelinci"
)

const (
	streamName   = "events"
	consumerName = "example-reader"
)

func main() {
	if err := run(); err != nil {
		slog.Error("example exited", "error", err)
		os.Exit(1)
	}
}

func run() error {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := kelinci.NewConfigBuilder().
		SetHost("localhost").
		SetUserName("guest").
		SetPassword("guest").
		SetConnectionName("kelinci-stream-example").
		Build()
	if err != nil {
		return fmt.Errorf("building config: %w", err)
	}

	conn := kelinci.NewConnection("stream-example", *cfg, kelinci.WithLogger(log))
	defer func() { _ = conn.Close() }()

	// A stream is always durable, never exclusive and never auto-delete, so
	// those are not options here. Retention is, and it should be set: an
	// append-only log with no limit grows until the disk is full.
	topology := kelinci.Topology{
		Streams: []kelinci.StreamSpec{{
			Name:           streamName,
			MaxAge:         7 * 24 * time.Hour,
			MaxLengthBytes: 20 << 30,
		}},
	}
	if err := conn.DeclareTopology(ctx, topology); err != nil {
		return fmt.Errorf("declaring stream: %w", err)
	}

	// In production this store belongs in Redis, Postgres or a file: the
	// in-memory one survives a reconnect but not a restart.
	offsets := kelinci.NewMemoryOffsetStore()

	consumer, err := kelinci.NewConsumer(conn, streamName,
		// A stream consumer must have a prefetch — RabbitMQ refuses
		// basic.consume without one — and a stable name to key offsets by.
		kelinci.WithPrefetch(100),
		kelinci.WithConsumerName(consumerName),
		kelinci.AsStream(kelinci.OffsetFirst()),
		kelinci.WithOffsetStore(offsets),
		kelinci.WithCheckpointEvery(100),
		kelinci.WithConsumerLogger(log),
	)
	if err != nil {
		return fmt.Errorf("building stream consumer: %w", err)
	}

	publisher, err := kelinci.NewPublisher(conn, kelinci.WithPublisherLogger(log))
	if err != nil {
		return fmt.Errorf("building publisher: %w", err)
	}
	defer func() { _ = publisher.Close() }()

	// A stream is bound to nothing: publish to the default exchange with the
	// stream's name as the routing key.
	for i := range 5 {
		pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := publisher.Publish(pubCtx, "", streamName,
			kelinci.NewMessage(fmt.Appendf(nil, "event %d", i)))
		cancel()
		if err != nil {
			return fmt.Errorf("publishing: %w", err)
		}
	}

	log.Info("reading the stream; press ctrl-c to stop")
	return consumer.Consume(ctx, kelinci.HandlerFunc(handle))
}

func handle(_ context.Context, m *kelinci.Message) error {
	// HasOffset separates "position zero", a real and common offset, from
	// "this did not come from a stream".
	fmt.Printf("offset=%d body=%s\n", m.Offset, m.Body)
	return nil
}
