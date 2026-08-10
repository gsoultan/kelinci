// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gsoultan/kelinci/core"
)

func testConn() *Connection { return NewConnection("t", testConfig()) }

func noopHandler() Handler {
	return HandlerFunc(func(context.Context, *Message) error { return nil })
}

type failingOffsetStore struct{ err error }

func (f failingOffsetStore) Load(context.Context, string, string) (uint64, bool, error) {
	return 0, false, f.err
}
func (f failingOffsetStore) Save(context.Context, string, string, uint64) error { return f.err }

// These combinations fail at the broker, mid-run, as a channel error. Catching
// them at construction turns a production incident into a startup error.
func TestNewConsumerRejectsCombinationsThatCannotWork(t *testing.T) {
	tests := []struct {
		name string
		opts []ConsumerOption
		want error
	}{
		{
			// RabbitMQ answers PRECONDITION_FAILED on basic.consume for a
			// stream when the prefetch is zero.
			name: "a stream with no prefetch",
			opts: []ConsumerOption{AsStream(OffsetFirst()), WithPrefetch(0)},
			want: ErrPrefetchRequired,
		},
		{
			// A checkpoint means "everything up to here is done", which cannot
			// be said of handlers that finished in an arbitrary order.
			name: "offset tracking with concurrent handlers",
			opts: []ConsumerOption{
				WithConsumerName("reader"),
				WithOffsetStore(NewMemoryOffsetStore()),
				WithConcurrency(4),
			},
			want: ErrOrderedOffsets,
		},
		{
			// Offsets are stored per consumer name; a generated one changes
			// every run, so the checkpoint could never be found again.
			name: "offset tracking on an anonymous consumer",
			opts: []ConsumerOption{WithOffsetStore(NewMemoryOffsetStore())},
			want: ErrConsumerNameRequired,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewConsumer(testConn(), "events", tc.opts...)
			if !errors.Is(err, tc.want) {
				t.Fatalf("NewConsumer err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestNewConsumerRejectsAutoAckOnAStream(t *testing.T) {
	_, err := NewConsumer(testConn(), "events", AsStream(OffsetFirst()), WithAutoAck())
	if err == nil {
		t.Fatal("auto-ack accepted on a stream")
	}
}

func TestNewConsumerNeedsAConnectionAndAQueue(t *testing.T) {
	if _, err := NewConsumer(nil, "events"); err == nil {
		t.Error("nil connection accepted")
	}
	if _, err := NewConsumer(testConn(), ""); err == nil {
		t.Error("empty queue name accepted")
	}
}

// The previous consumer never called basic.qos, so with manual acks RabbitMQ
// pushed the entire ready backlog at once. Unbounded must not be the default.
func TestNewConsumerDefaultsToABoundedPrefetchAndOrderedDispatch(t *testing.T) {
	c, err := NewConsumer(testConn(), "events")
	if err != nil {
		t.Fatal(err)
	}

	if c.opts.prefetch <= 0 {
		t.Fatalf("default prefetch = %d; the broker would send the whole backlog", c.opts.prefetch)
	}
	if c.opts.concurrency != 1 {
		t.Fatalf("default concurrency = %d, want 1 so ordering holds", c.opts.concurrency)
	}
}

// Binding the queue at construction is what lets this type and
// kelinci/stream.Consumer share one interface.
func TestConsumerSatisfiesTheTransportInterface(t *testing.T) {
	c, err := NewConsumer(testConn(), "events")
	if err != nil {
		t.Fatal(err)
	}

	var transport core.Consumer = c
	if transport.(*Consumer).Queue() != "events" {
		t.Fatalf("Queue() = %q", c.Queue())
	}
}

func TestConsumeRejectsANilHandler(t *testing.T) {
	c, err := NewConsumer(testConn(), "events")
	if err != nil {
		t.Fatal(err)
	}

	if err := c.Consume(context.Background(), nil); err == nil {
		t.Error("Consume accepted a nil handler")
	}
}

func TestConsumeArgsLeavesAClassicQueueAlone(t *testing.T) {
	c, err := NewConsumer(testConn(), "events")
	if err != nil {
		t.Fatal(err)
	}

	args, err := c.consumeArgs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := args[argStreamOffset]; ok {
		t.Fatalf("a classic queue was given %s", argStreamOffset)
	}
}

func TestConsumeArgsUsesTheConfiguredStartOffset(t *testing.T) {
	tests := []struct {
		name  string
		start StreamOffset
		want  any
	}{
		{"first", OffsetFirst(), "first"},
		{"last", OffsetLast(), "last"},
		{"next", OffsetNext(), "next"},
		{"absolute", OffsetAt(1234), int64(1234)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewConsumer(testConn(), "events", WithPrefetch(10), AsStream(tc.start))
			if err != nil {
				t.Fatal(err)
			}

			args, err := c.consumeArgs(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if got := args[argStreamOffset]; got != tc.want {
				t.Fatalf("%s = %v (%T), want %v (%T)", argStreamOffset, got, got, tc.want, tc.want)
			}
		})
	}
}

// The guarantee that makes auto-reconnect safe on a stream. Without it a
// redial re-issues basic.consume with the fixed start offset: "next" skips
// everything published during the outage, "first" replays the whole log.
func TestConsumeArgsResumesAfterTheCheckpoint(t *testing.T) {
	store := NewMemoryOffsetStore()
	ctx := context.Background()

	c, err := NewConsumer(testConn(), "events",
		WithPrefetch(10),
		WithConsumerName("reader"),
		AsStream(OffsetNext()),
		WithOffsetStore(store),
	)
	if err != nil {
		t.Fatal(err)
	}

	// Nothing checkpointed yet: fall back to the configured start.
	args, err := c.consumeArgs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := args[argStreamOffset]; got != "next" {
		t.Fatalf("with no checkpoint %s = %v, want the configured start", argStreamOffset, got)
	}

	// x-stream-offset is inclusive, so resuming at the checkpoint itself would
	// redeliver the last message that was already handled.
	if err := store.Save(ctx, "events", "reader", 41); err != nil {
		t.Fatal(err)
	}
	args, err = c.consumeArgs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := args[argStreamOffset]; got != int64(42) {
		t.Fatalf("%s = %v (%T), want int64(42) — the message after the checkpoint",
			argStreamOffset, got, got)
	}
}

// Resuming at the wrong place is worse than failing to resume, so a store that
// cannot be read stops the session rather than silently starting over.
func TestConsumeArgsFailsWhenTheOffsetCannotBeLoaded(t *testing.T) {
	c, err := NewConsumer(testConn(), "events",
		WithPrefetch(10),
		WithConsumerName("reader"),
		WithOffsetStore(failingOffsetStore{err: errors.New("store is down")}),
	)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.consumeArgs(context.Background()); err == nil {
		t.Fatal("a failing offset store was ignored")
	}
}

func TestConsumeArgsDoesNotMutateCallerArgs(t *testing.T) {
	args := Args{"x-priority": 5}

	c, err := NewConsumer(testConn(), "events",
		WithPrefetch(10),
		AsStream(OffsetFirst()),
		WithConsumerArgs(args),
	)
	if err != nil {
		t.Fatal(err)
	}

	got, err := c.consumeArgs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got["x-priority"] != 5 {
		t.Error("the caller's arguments were dropped")
	}
	if _, ok := args[argStreamOffset]; ok {
		t.Fatal("consumeArgs wrote the offset into the caller's map")
	}
}

// Anonymous consumers still need a tag the library can cancel by, or graceful
// shutdown has nothing to address.
func TestConsumerTagIsStableWhenNamedAndUniqueWhenNot(t *testing.T) {
	named, err := NewConsumer(testConn(), "events", WithConsumerName("reader"))
	if err != nil {
		t.Fatal(err)
	}
	if got := named.consumerTag(); got != "reader" {
		t.Fatalf("named tag = %q", got)
	}

	anon, err := NewConsumer(testConn(), "events")
	if err != nil {
		t.Fatal(err)
	}
	first, second := anon.consumerTag(), anon.consumerTag()
	if first == "" || first == second {
		t.Fatalf("anonymous tags = %q and %q, want two distinct non-empty tags", first, second)
	}
}

// A panicking handler used to run in a bare goroutine and take the process
// down. It should cost one message.
func TestInvokeTurnsAPanicIntoAnError(t *testing.T) {
	c, err := NewConsumer(testConn(), "events")
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		done <- c.invoke(context.Background(), &Message{}, HandlerFunc(
			func(context.Context, *Message) error { panic("handler exploded") }))
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a panicking handler reported success")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("invoke never returned")
	}
}

// Middleware is why Handler is an interface. Chain has to run them in the
// order they are read, outermost first.
func TestChainRunsMiddlewareOutermostFirst(t *testing.T) {
	var order []string

	record := func(name string) Middleware {
		return func(next Handler) Handler {
			return HandlerFunc(func(ctx context.Context, m *Message) error {
				order = append(order, "enter:"+name)
				err := next.Handle(ctx, m)
				order = append(order, "exit:"+name)
				return err
			})
		}
	}

	h := Chain(
		HandlerFunc(func(context.Context, *Message) error {
			order = append(order, "handler")
			return nil
		}),
		record("outer"),
		record("inner"),
	)

	if err := h.Handle(context.Background(), &Message{}); err != nil {
		t.Fatal(err)
	}

	want := []string{"enter:outer", "enter:inner", "handler", "exit:inner", "exit:outer"}
	if len(order) != len(want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
}

func TestChainWithNoMiddlewareReturnsTheHandler(t *testing.T) {
	h := noopHandler()
	if err := Chain(h).Handle(context.Background(), &Message{}); err != nil {
		t.Fatal(err)
	}
}
