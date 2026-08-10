// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

// Black-box tests: this file is the only one that sees kelinci the way a
// caller does.
//
// Every other test file is in package kelinci and reaches into unexported
// state, which is right for testing the concurrency and checkpoint logic but
// proves nothing about whether the public API can actually be used. A type
// that is only constructible from inside the package passes all of those and
// none of these.
package kelinci_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gsoultan/kelinci"
	"github.com/gsoultan/kelinci/core"
)

func TestAServiceCanBeWiredUpFromTheExportedAPIAlone(t *testing.T) {
	cfg, err := kelinci.NewConfigBuilder().
		SetHost("127.0.0.1").
		SetPort("1").
		SetUserName("guest").
		SetPassword("s3cret").
		SetVHost("/").
		SetConnectionName("api-test").
		Build()
	if err != nil {
		t.Fatal(err)
	}

	conn := kelinci.NewConnection("api-test", *cfg,
		kelinci.WithBackoff(kelinci.Backoff{Min: time.Millisecond, Max: 2 * time.Millisecond}))
	defer func() { _ = conn.Close() }()

	consumer, err := kelinci.NewConsumer(conn, "events",
		kelinci.WithPrefetch(25),
		kelinci.WithConcurrency(4),
	)
	if err != nil {
		t.Fatal(err)
	}
	if consumer.Queue() != "events" {
		t.Fatalf("Queue() = %q", consumer.Queue())
	}

	publisher, err := kelinci.NewPublisher(conn, kelinci.WithMandatory())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = publisher.Close() }()

	// A stream, declared through the exported topology types.
	topology := kelinci.Topology{
		Exchanges: []kelinci.ExchangeSpec{{Name: "events.ex", Kind: "topic"}},
		Queues:    []kelinci.QueueSpec{{Name: "events.q"}},
		Streams: []kelinci.StreamSpec{{
			Name:           "events.stream",
			MaxAge:         7 * 24 * time.Hour,
			MaxLengthBytes: 1 << 30,
			Args:           kelinci.Args{"x-custom": "value"},
		}},
		Bindings: []kelinci.BindingSpec{{Queue: "events.q", Key: "k", Exchange: "events.ex"}},
	}
	if topology.IsEmpty() {
		t.Fatal("a populated topology reported itself empty")
	}
}

// A stream consumer needs a store, and a caller must be able to supply their
// own — the in-memory one does not survive a restart, so anything real will.
func TestAnOffsetStoreCanBeImplementedOutsideThePackage(t *testing.T) {
	var _ kelinci.OffsetStore = externalOffsetStore{}

	conn := kelinci.NewConnection("api-test", kelinci.Config{
		Host: "127.0.0.1:1", UserName: "guest", Password: "x", VHost: "/",
	})
	defer func() { _ = conn.Close() }()

	_, err := kelinci.NewConsumer(conn, "events",
		kelinci.WithPrefetch(10),
		kelinci.WithConsumerName("reader"),
		kelinci.AsStream(kelinci.OffsetFirst()),
		kelinci.WithOffsetStore(externalOffsetStore{}),
	)
	if err != nil {
		t.Fatal(err)
	}
}

type externalOffsetStore struct{}

func (externalOffsetStore) Load(context.Context, string, string) (uint64, bool, error) {
	return 0, false, nil
}
func (externalOffsetStore) Save(context.Context, string, string, uint64) error { return nil }

// Middleware is the reason Handler is an interface, so writing one from
// outside has to be straightforward.
func TestMiddlewareComposesFromOutsideThePackage(t *testing.T) {
	var seen []string

	tracing := func(next kelinci.Handler) kelinci.Handler {
		return kelinci.HandlerFunc(func(ctx context.Context, m *kelinci.Message) error {
			seen = append(seen, "trace")
			return next.Handle(ctx, m)
		})
	}
	retry := func(next kelinci.Handler) kelinci.Handler {
		return kelinci.HandlerFunc(func(ctx context.Context, m *kelinci.Message) error {
			seen = append(seen, "retry")
			return next.Handle(ctx, m)
		})
	}

	h := kelinci.Chain(
		kelinci.HandlerFunc(func(context.Context, *kelinci.Message) error {
			seen = append(seen, "handler")
			return nil
		}),
		tracing, retry,
	)

	if err := h.Handle(context.Background(), kelinci.NewMessage([]byte("x"))); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 3 || seen[0] != "trace" || seen[1] != "retry" || seen[2] != "handler" {
		t.Fatalf("order = %v", seen)
	}
}

// These only compile if the aliases are the *same* types rather than merely
// similar ones — a wrapper type would be rejected at every call below. Passing
// through parameters rather than annotated variables keeps the assertion out
// of reach of "this type declaration is redundant", which is a lint that would
// fire here exactly when the aliases are working.
func acceptsCoreMessage(*core.Message)        {}
func acceptsKelinciMessage(*kelinci.Message)  {}
func acceptsCoreHandler(core.Handler)         {}
func acceptsKelinciHandler(kelinci.Handler)   {}
func acceptsCoreOffset(core.StreamOffset)     {}
func acceptsKelinciConfig(kelinci.Config)     {}
func acceptsCoreOffsetStore(core.OffsetStore) {}
func acceptsKelinciStore(kelinci.OffsetStore) {}

// The aliases have to be the same types, or a handler written against
// kelinci.Message would not satisfy a kelinci/stream consumer.
func TestTheAliasesAreTheSameTypesAsCore(t *testing.T) {
	// Each line crosses the package boundary in one direction or the other.
	acceptsCoreMessage(kelinci.NewMessage([]byte("x")))
	acceptsKelinciMessage(core.NewMessage([]byte("x")))

	acceptsCoreHandler(kelinci.HandlerFunc(func(context.Context, *kelinci.Message) error { return nil }))
	acceptsKelinciHandler(core.HandlerFunc(func(context.Context, *core.Message) error { return nil }))

	acceptsCoreOffset(kelinci.OffsetFirst())
	acceptsKelinciConfig(core.Config{Host: "h", UserName: "u"})

	acceptsCoreOffsetStore(kelinci.NewMemoryOffsetStore())
	acceptsKelinciStore(core.NewMemoryOffsetStore())

	// Sentinels must be identical values, or errors.Is fails across packages.
	if !errors.Is(kelinci.ErrRequeue, core.ErrRequeue) {
		t.Error("kelinci.ErrRequeue and core.ErrRequeue are different values")
	}
	if !errors.Is(kelinci.ErrUnroutable, core.ErrUnroutable) {
		t.Error("kelinci.ErrUnroutable and core.ErrUnroutable are different values")
	}
}

// Both transports have to satisfy one interface, or the vocabulary split
// bought nothing.
func TestConsumerSatisfiesTheTransportInterfaceFromOutside(t *testing.T) {
	conn := kelinci.NewConnection("api-test", kelinci.Config{
		Host: "127.0.0.1:1", UserName: "guest", Password: "x", VHost: "/",
	})
	defer func() { _ = conn.Close() }()

	c, err := kelinci.NewConsumer(conn, "events")
	if err != nil {
		t.Fatal(err)
	}

	var transport core.Consumer = c
	_ = transport
}
