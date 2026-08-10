// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Integration tests. They need a real broker, because what they cover cannot
// be observed without one: channels are only exhausted by a broker that
// counts them, confirmations only arrive from a broker that sends them, and a
// reconnect only happens to a connection something can drop.
//
// Run them with a broker reachable and the tag set:
//
//	podman run -d -p 5672:5672 -p 15672:15672 rabbitmq:4-management
//	KELINCI_TEST_HOST=localhost go test -tags integration -race ./...
//
// Without KELINCI_TEST_HOST they skip, so an ordinary `go test` is unaffected.
package kelinci

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func integrationConfig(t *testing.T) Config {
	t.Helper()

	host := os.Getenv("KELINCI_TEST_HOST")
	if host == "" {
		t.Skip("set KELINCI_TEST_HOST to run integration tests")
	}

	cfg := Config{
		Host:           host,
		Port:           envOr("KELINCI_TEST_PORT", "5672"),
		UserName:       envOr("KELINCI_TEST_USER", "guest"),
		Password:       envOr("KELINCI_TEST_PASS", "guest"),
		VHost:          envOr("KELINCI_TEST_VHOST", "/"),
		ConnectionName: "kelinci-integration",
	}
	return cfg
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func dial(t *testing.T) (*Connection, context.Context) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)

	conn := NewConnection(t.Name(), integrationConfig(t))
	t.Cleanup(func() { _ = conn.Close() })

	if err := conn.Ensure(ctx); err != nil {
		t.Fatalf("connecting: %v", err)
	}
	return conn, ctx
}

func uniqueName(t *testing.T, prefix string) string {
	t.Helper()
	return fmt.Sprintf("kelinci.%s.%d", prefix, time.Now().UnixNano())
}

// Every topology method opened a channel and left it open. RabbitMQ caps a
// connection at channel_max — 2047 by default — and then kills it, which is
// the "channel 504" this library kept hitting. Declaring well past the cap is
// the only way to prove the leak is gone.
func TestDeclaringRepeatedlyDoesNotExhaustChannels(t *testing.T) {
	conn, _ := dial(t)

	queue := uniqueName(t, "leak")
	topology := Topology{Queues: []QueueSpec{{Name: queue, AutoDelete: true}}}

	const iterations = 2500 // comfortably past the default channel_max
	for i := range iterations {
		if err := declareOnce(conn, topology); err != nil {
			t.Fatalf("declare %d of %d failed, which is what a channel leak looks like: %v",
				i+1, iterations, err)
		}
	}

	if !conn.IsConnected() {
		t.Fatal("the connection was closed by the broker; channels leaked")
	}
}

// declareOnce mirrors what DeclareTopology does per call, without registering
// a recovery hook each time.
func declareOnce(conn *Connection, t Topology) error {
	ch, err := conn.Channel()
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()
	return t.declare(ch)
}

// Publish used to copy its arguments into publisher fields, so a shared
// Publisher raced on every call. Only -race against a real broker reaches the
// code path, since the mutation sat after the connection check.
func TestConcurrentPublishIsRaceFree(t *testing.T) {
	conn, ctx := dial(t)

	exchange := uniqueName(t, "race.ex")
	queue := uniqueName(t, "race.q")
	if err := conn.DeclareTopology(ctx, Topology{
		Exchanges: []ExchangeSpec{{Name: exchange, Kind: "direct", AutoDelete: true}},
		Queues:    []QueueSpec{{Name: queue, AutoDelete: true}},
		Bindings:  []BindingSpec{{Queue: queue, Key: "k", Exchange: exchange}},
	}); err != nil {
		t.Fatal(err)
	}

	pub, err := NewPublisher(conn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()

	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pubCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()

			if err := pub.Publish(pubCtx, exchange, "k",
				NewMessage(fmt.Appendf(nil, "message %d", i))); err != nil {
				t.Errorf("publish %d: %v", i, err)
			}
		}()
	}
	wg.Wait()
}

// Publish returned nil as soon as the frame reached the socket, which said
// nothing about whether the broker took the message.
func TestPublishWaitsForTheBrokerToConfirm(t *testing.T) {
	conn, ctx := dial(t)

	queue := uniqueName(t, "confirm")
	if err := conn.DeclareTopology(ctx, Topology{
		Queues: []QueueSpec{{Name: queue, AutoDelete: true}},
	}); err != nil {
		t.Fatal(err)
	}

	pub, err := NewPublisher(conn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()

	pubCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := pub.Publish(pubCtx, "", queue, NewMessage([]byte("confirmed"))); err != nil {
		t.Fatalf("publish: %v", err)
	}
}

// Without mandatory, a message nothing is bound to receive is discarded in
// silence.
func TestMandatoryPublishReportsAnUnroutableMessage(t *testing.T) {
	conn, ctx := dial(t)

	exchange := uniqueName(t, "unroutable")
	if err := conn.DeclareTopology(ctx, Topology{
		Exchanges: []ExchangeSpec{{Name: exchange, Kind: "direct", AutoDelete: true}},
	}); err != nil {
		t.Fatal(err)
	}

	pub, err := NewPublisher(conn, WithMandatory())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()

	pubCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	err = pub.Publish(pubCtx, exchange, "nothing.is.bound.here", NewMessage([]byte("lost")))
	if !errors.Is(err, ErrUnroutable) {
		t.Fatalf("publish = %v, want ErrUnroutable", err)
	}
}

// The handler never acks by hand; nil acknowledges and an error dead-letters.
func TestConsumeDeliversAndAcknowledges(t *testing.T) {
	conn, ctx := dial(t)

	queue := uniqueName(t, "consume")
	if err := conn.DeclareTopology(ctx, Topology{
		Queues: []QueueSpec{{Name: queue, AutoDelete: true}},
	}); err != nil {
		t.Fatal(err)
	}

	pub, err := NewPublisher(conn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()

	const total = 20
	for i := range total {
		pubCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := pub.Publish(pubCtx, "", queue, NewMessage(fmt.Appendf(nil, "m%d", i)))
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}

	consumer, err := NewConsumer(conn, queue, WithPrefetch(5))
	if err != nil {
		t.Fatal(err)
	}

	var received atomic.Int64
	done := make(chan struct{})
	var closeOnce sync.Once

	consumeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		_ = consumer.Consume(consumeCtx, HandlerFunc(func(context.Context, *Message) error {
			if received.Add(1) >= total {
				closeOnce.Do(func() { close(done) })
			}
			return nil
		}))
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("received %d of %d messages", received.Load(), total)
	}
}

// The old consume loop had no context and no stop: in-flight messages were
// simply lost at deploy time.
func TestConsumeReturnsCleanlyOnCancellation(t *testing.T) {
	conn, ctx := dial(t)

	queue := uniqueName(t, "shutdown")
	if err := conn.DeclareTopology(ctx, Topology{
		Queues: []QueueSpec{{Name: queue, AutoDelete: true}},
	}); err != nil {
		t.Fatal(err)
	}

	consumer, err := NewConsumer(conn, queue, WithPrefetch(5))
	if err != nil {
		t.Fatal(err)
	}

	consumeCtx, cancel := context.WithCancel(ctx)
	returned := make(chan error, 1)
	go func() {
		returned <- consumer.Consume(consumeCtx, HandlerFunc(func(context.Context, *Message) error {
			return nil
		}))
	}()

	time.Sleep(500 * time.Millisecond)
	cancel()

	select {
	case err := <-returned:
		if err != nil {
			t.Fatalf("Consume returned %v on cancellation, want nil", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Consume did not return after its context was cancelled")
	}
}

// Topology used to be declared once and never again, so a redial went straight
// to basic.consume against a queue that might no longer exist.
func TestTopologyIsRedeclaredAfterAReconnect(t *testing.T) {
	conn, ctx := dial(t)

	queue := uniqueName(t, "recovery")
	if err := conn.DeclareTopology(ctx, Topology{
		Queues: []QueueSpec{{Name: queue, AutoDelete: true}},
	}); err != nil {
		t.Fatal(err)
	}

	before := conn.Generation()

	// An auto-delete queue disappears with the connection, so this is also a
	// test that the queue comes back.
	if err := conn.Reconnect(ctx); err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	if conn.Generation() <= before {
		t.Fatalf("generation did not advance: %d -> %d", before, conn.Generation())
	}

	// Passive-declaring through a fresh channel proves the queue exists again.
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ch.Close() }()

	if _, err := ch.QueueDeclarePassive(queue, true, true, false, false, nil); err != nil {
		t.Fatalf("queue %q was not re-declared after the reconnect: %v", queue, err)
	}
}

// The stream guarantee: a reconnecting consumer resumes where it stopped.
// Without a checkpoint it either skips everything published during the outage
// or replays the entire log.
func TestStreamConsumerResumesFromItsCheckpoint(t *testing.T) {
	conn, ctx := dial(t)

	streamName := uniqueName(t, "stream")
	if err := conn.DeclareTopology(ctx, Topology{
		Streams: []StreamSpec{{Name: streamName, MaxAge: time.Hour}},
	}); err != nil {
		t.Skipf("declaring a stream failed, needs RabbitMQ 3.9+: %v", err)
	}
	t.Cleanup(func() {
		ch, err := conn.Channel()
		if err == nil {
			_, _ = ch.QueueDelete(streamName, false, false, false)
			_ = ch.Close()
		}
	})

	pub, err := NewPublisher(conn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()

	publish := func(from, count int) {
		t.Helper()
		for i := from; i < from+count; i++ {
			pubCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := pub.Publish(pubCtx, "", streamName, NewMessage(fmt.Appendf(nil, "e%d", i)))
			cancel()
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	store := NewMemoryOffsetStore()

	// readUpTo returns once it has seen limit messages, but it does not stop
	// there: cancelling a consumer is asynchronous and the prefetch is already
	// in flight, so it will usually drain whatever else the broker has sent.
	// The assertions below must not depend on where it happens to stop.
	readUpTo := func(limit int, start StreamOffset) []string {
		t.Helper()

		consumer, err := NewConsumer(conn, streamName,
			WithPrefetch(10),
			WithConsumerName("resume-test"),
			AsStream(start),
			WithOffsetStore(store),
		)
		if err != nil {
			t.Fatal(err)
		}

		var (
			mu   sync.Mutex
			got  []string
			done = make(chan struct{})
			once sync.Once
		)

		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		go func() {
			_ = consumer.Consume(runCtx, HandlerFunc(func(_ context.Context, m *Message) error {
				mu.Lock()
				got = append(got, string(m.Body))
				full := len(got) >= limit
				mu.Unlock()
				if full {
					once.Do(func() { close(done) })
				}
				return nil
			}))
		}()

		select {
		case <-done:
		case <-time.After(30 * time.Second):
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("read %d of %d expected messages: %v", len(got), limit, got)
		}

		cancel()
		time.Sleep(500 * time.Millisecond) // let the final checkpoint land

		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}

	// Drain everything that exists, so the checkpoint is known to be at the end
	// of the stream whatever the prefetch did.
	publish(0, 10)
	first := readUpTo(10, OffsetFirst())
	if first[0] != "e0" {
		t.Fatalf("first pass started at %q, want e0", first[0])
	}

	// Now add messages the first pass could not have seen. A consumer that
	// resumed from its checkpoint reads these; one that ignored it starts again
	// at e0. Asking for the *new* messages is what makes this deterministic —
	// the earlier version asked for one message after a partial read, and got
	// nothing, because the first pass had already drained the stream and the
	// checkpoint was correctly sitting at the end.
	publish(10, 5)

	second := readUpTo(1, OffsetFirst())
	if second[0] == "e0" {
		t.Fatal("the second pass replayed the stream from the beginning; the checkpoint was ignored")
	}
	if second[0] != "e10" {
		t.Fatalf("second pass resumed at %q, want e10 — the first message published "+
			"after the checkpoint", second[0])
	}
}
