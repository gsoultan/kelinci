// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Integration tests for the native stream protocol.
//
// These need more than the AMQP ones: the rabbitmq_stream plugin enabled and
// port 5552 reachable.
//
//	podman run -d -p 5552:5552 -p 5672:5672 \
//	  -e RABBITMQ_SERVER_ADDITIONAL_ERL_ARGS='-rabbitmq_stream advertised_host localhost' \
//	  rabbitmq:4-management \
//	  sh -c 'rabbitmq-plugins enable --offline rabbitmq_stream && rabbitmq-server'
//
//	KELINCI_TEST_HOST=localhost go test -tags integration -race ./...
package stream

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/gsoultan/kelinci/core"
)

func testEnvironment(t *testing.T) *Environment {
	t.Helper()

	host := os.Getenv("KELINCI_TEST_HOST")
	if host == "" {
		t.Skip("set KELINCI_TEST_HOST to run integration tests")
	}

	cfg := core.Config{
		Host:     host,
		UserName: envOr("KELINCI_TEST_USER", "guest"),
		Password: envOr("KELINCI_TEST_PASS", "guest"),
		VHost:    envOr("KELINCI_TEST_VHOST", "/"),
	}

	env, err := Connect(cfg)
	if err != nil {
		t.Skipf("stream endpoint unavailable, needs the rabbitmq_stream plugin: %v", err)
	}
	t.Cleanup(func() { _ = env.Close() })

	return env
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func uniqueStream(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("kelinci.native.%d", time.Now().UnixNano())
}

func TestPublishAndConsumeOverTheNativeProtocol(t *testing.T) {
	env := testEnvironment(t)

	name := uniqueStream(t)
	if err := env.Declare(core.StreamSpec{Name: name, MaxAge: time.Hour}); err != nil {
		t.Fatalf("declare: %v", err)
	}
	t.Cleanup(func() { _ = env.Delete(name) })

	// Declaring twice must be fine: every replica does it at startup.
	if err := env.Declare(core.StreamSpec{Name: name, MaxAge: time.Hour}); err != nil {
		t.Fatalf("re-declare: %v", err)
	}

	pub, err := env.NewPublisher(name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	const total = 25
	for i := range total {
		pubCtx, pubCancel := context.WithTimeout(ctx, 10*time.Second)
		err := pub.Publish(pubCtx, core.NewMessage(fmt.Appendf(nil, "e%d", i)))
		pubCancel()
		if err != nil {
			t.Fatalf("publish %d: %v", i, err)
		}
	}

	consumer, err := env.NewConsumer(name, WithStartOffset(core.OffsetFirst()))
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu       sync.Mutex
		received []string
		done     = make(chan struct{})
		once     sync.Once
	)

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	go func() {
		_ = consumer.Consume(runCtx, core.HandlerFunc(func(_ context.Context, m *core.Message) error {
			mu.Lock()
			received = append(received, string(m.Body))
			full := len(received) >= total
			mu.Unlock()
			if full {
				once.Do(func() { close(done) })
			}
			return nil
		}))
	}()

	select {
	case <-done:
	case <-time.After(45 * time.Second):
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("received %d of %d", len(received), total)
	}

	mu.Lock()
	defer mu.Unlock()
	// A stream is an ordered log, and reading it must preserve that.
	for i, got := range received {
		if want := fmt.Sprintf("e%d", i); got != want {
			t.Fatalf("message %d = %q, want %q; the log came back out of order", i, got, want)
		}
	}
}

// What the native protocol buys over AMQP: the broker remembers the offset, so
// there is no store to run and nothing to lose on restart.
func TestNamedConsumerResumesFromTheBrokersStoredOffset(t *testing.T) {
	env := testEnvironment(t)

	name := uniqueStream(t)
	if err := env.Declare(core.StreamSpec{Name: name, MaxAge: time.Hour}); err != nil {
		t.Fatalf("declare: %v", err)
	}
	t.Cleanup(func() { _ = env.Delete(name) })

	pub, err := env.NewPublisher(name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	const total = 10
	for i := range total {
		pubCtx, pubCancel := context.WithTimeout(ctx, 10*time.Second)
		err := pub.Publish(pubCtx, core.NewMessage(fmt.Appendf(nil, "e%d", i)))
		pubCancel()
		if err != nil {
			t.Fatal(err)
		}
	}

	const consumerName = "resume-test"

	read := func(limit int, opts ...ConsumerOption) []string {
		t.Helper()

		consumer, err := env.NewConsumer(name, append([]ConsumerOption{
			WithConsumerName(consumerName),
		}, opts...)...)
		if err != nil {
			t.Fatal(err)
		}

		var (
			mu   sync.Mutex
			got  []string
			done = make(chan struct{})
			once sync.Once
		)

		runCtx, runCancel := context.WithCancel(ctx)
		defer runCancel()

		go func() {
			_ = consumer.Consume(runCtx, core.HandlerFunc(func(_ context.Context, m *core.Message) error {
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
			t.Fatalf("read %d of %d: %v", len(got), limit, got)
		}

		runCancel()
		time.Sleep(time.Second) // let the last StoreOffset land

		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}

	first := read(5, WithStartOffset(core.OffsetFirst()))
	if first[0] != "e0" {
		t.Fatalf("first pass started at %q, want e0", first[0])
	}

	// Same consumer name, no explicit start: it should resume, not replay.
	second := read(1)
	if second[0] == "e0" {
		t.Fatal("the second pass replayed from the beginning; the stored offset was ignored")
	}

	off, ok, err := env.StoredOffset(consumerName, name)
	if err != nil {
		t.Fatalf("StoredOffset: %v", err)
	}
	if !ok {
		t.Fatal("the broker recorded no offset for a named consumer")
	}
	if off == 0 {
		t.Fatal("the stored offset never advanced")
	}
}

// Deduplication is keyed on the publishing id, and the broker drops anything
// at or below the highest it has recorded — so a producer that restarts its
// counter at zero would publish into a dead zone and lose every message.
func TestNamedProducerSeedsItsPublishingIDFromTheBroker(t *testing.T) {
	env := testEnvironment(t)

	name := uniqueStream(t)
	if err := env.Declare(core.StreamSpec{Name: name, MaxAge: time.Hour}); err != nil {
		t.Fatalf("declare: %v", err)
	}
	t.Cleanup(func() { _ = env.Delete(name) })

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	const producerName = "dedup-test"

	publish := func(bodies []string) {
		t.Helper()

		pub, err := env.NewPublisher(name, WithProducerName(producerName))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = pub.Close() }()

		for _, body := range bodies {
			pubCtx, pubCancel := context.WithTimeout(ctx, 10*time.Second)
			err := pub.Publish(pubCtx, core.NewMessage([]byte(body)))
			pubCancel()
			if err != nil {
				t.Fatalf("publish %q: %v", body, err)
			}
		}
	}

	publish([]string{"a", "b", "c"})
	// A fresh publisher under the same name: without seeding, these ids repeat
	// what the broker has already seen and the messages disappear.
	publish([]string{"d", "e"})

	consumer, err := env.NewConsumer(name, WithStartOffset(core.OffsetFirst()))
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu   sync.Mutex
		got  []string
		done = make(chan struct{})
		once sync.Once
	)

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	go func() {
		_ = consumer.Consume(runCtx, core.HandlerFunc(func(_ context.Context, m *core.Message) error {
			mu.Lock()
			got = append(got, string(m.Body))
			full := len(got) >= 5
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
		t.Fatalf("only %d of 5 messages survived deduplication: %v; "+
			"the second producer's publishing ids were treated as duplicates", len(got), got)
	}
}
