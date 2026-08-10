// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gsoultan/kelinci/core"
	"github.com/rabbitmq/amqp091-go"
)

// amqp091.Delivery settles through an Acknowledger interface, so the whole ack
// policy and the checkpoint logic are reachable without a broker. That was not
// obvious, and until it was noticed the trickiest code in the package sat
// behind integration tests that need Docker to run at all.
type fakeAcknowledger struct {
	mu    sync.Mutex
	acks  []uint64
	nacks []nackCall
}

type nackCall struct {
	tag     uint64
	requeue bool
}

func (f *fakeAcknowledger) Ack(tag uint64, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acks = append(f.acks, tag)
	return nil
}

func (f *fakeAcknowledger) Nack(tag uint64, _, requeue bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nacks = append(f.nacks, nackCall{tag: tag, requeue: requeue})
	return nil
}

func (f *fakeAcknowledger) Reject(tag uint64, requeue bool) error {
	return f.Nack(tag, false, requeue)
}

func (f *fakeAcknowledger) snapshot() ([]uint64, []nackCall) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uint64(nil), f.acks...), append([]nackCall(nil), f.nacks...)
}

type recordingOffsetStore struct {
	mu    sync.Mutex
	saved []uint64
}

func (s *recordingOffsetStore) Load(context.Context, string, string) (uint64, bool, error) {
	return 0, false, nil
}

func (s *recordingOffsetStore) Save(_ context.Context, _, _ string, offset uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved = append(s.saved, offset)
	return nil
}

func (s *recordingOffsetStore) snapshot() []uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uint64(nil), s.saved...)
}

// queueDeliveries feeds n classic-queue deliveries and closes the channel, the
// way a connection drop does.
func queueDeliveries(ack amqp091.Acknowledger, n int) <-chan amqp091.Delivery {
	ch := make(chan amqp091.Delivery, n)
	for i := range n {
		ch <- amqp091.Delivery{
			Acknowledger: ack,
			DeliveryTag:  uint64(i + 1),
			Body:         fmt.Appendf(nil, "m%d", i),
		}
	}
	close(ch)
	return ch
}

// streamDeliveries stamps x-stream-offset the way RabbitMQ does for a stream.
func streamDeliveries(ack amqp091.Acknowledger, n int) <-chan amqp091.Delivery {
	ch := make(chan amqp091.Delivery, n)
	for i := range n {
		ch <- amqp091.Delivery{
			Acknowledger: ack,
			DeliveryTag:  uint64(i + 1),
			Body:         fmt.Appendf(nil, "m%d", i),
			Headers:      amqp091.Table{streamOffsetHeader: int64(i)},
		}
	}
	close(ch)
	return ch
}

func newDispatchConsumer(t *testing.T, opts ...ConsumerOption) *Consumer {
	t.Helper()
	c, err := NewConsumer(testConn(), "events", opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The handler never acknowledges by hand, so the mapping from its return value
// to a settlement is the library's contract.
func TestHandlerResultDecidesHowTheDeliveryIsSettled(t *testing.T) {
	tests := []struct {
		name        string
		handlerErr  error
		wantAcks    int
		wantNacks   int
		wantRequeue bool
	}{
		{
			name:     "success acknowledges",
			wantAcks: 1,
		},
		{
			// Requeueing a message that can never succeed brings it straight
			// back, forever. Dead-lettering is recoverable and visible.
			name:        "a plain error dead-letters",
			handlerErr:  errors.New("downstream exploded"),
			wantNacks:   1,
			wantRequeue: false,
		},
		{
			name:        "ErrRequeue puts it back",
			handlerErr:  fmt.Errorf("try again later: %w", core.ErrRequeue),
			wantNacks:   1,
			wantRequeue: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ack := &fakeAcknowledger{}
			c := newDispatchConsumer(t)

			c.dispatchOrdered(context.Background(), queueDeliveries(ack, 1),
				HandlerFunc(func(context.Context, *Message) error { return tc.handlerErr }))

			acks, nacks := ack.snapshot()
			if len(acks) != tc.wantAcks {
				t.Errorf("acks = %v, want %d", acks, tc.wantAcks)
			}
			if len(nacks) != tc.wantNacks {
				t.Fatalf("nacks = %v, want %d", nacks, tc.wantNacks)
			}
			if tc.wantNacks > 0 && nacks[0].requeue != tc.wantRequeue {
				t.Errorf("nack requeue = %v, want %v", nacks[0].requeue, tc.wantRequeue)
			}
		})
	}
}

// A panicking handler is a failure, not a crash, and the message still has to
// be settled or it stays unacked until the connection drops.
func TestAPanickingHandlerDeadLettersTheMessage(t *testing.T) {
	ack := &fakeAcknowledger{}
	c := newDispatchConsumer(t)

	c.dispatchOrdered(context.Background(), queueDeliveries(ack, 1),
		HandlerFunc(func(context.Context, *Message) error { panic("boom") }))

	acks, nacks := ack.snapshot()
	if len(acks) != 0 {
		t.Errorf("a panicking handler acknowledged: %v", acks)
	}
	if len(nacks) != 1 || nacks[0].requeue {
		t.Fatalf("nacks = %v, want one dead-letter", nacks)
	}
}

// A stream is an append-only log: a message cannot be put back and rejecting
// it does not remove it. The ack is flow control, so it has to happen whether
// the handler succeeded or not — what changes on failure is the checkpoint.
func TestAStreamMessageIsAcknowledgedEvenWhenTheHandlerFails(t *testing.T) {
	ack := &fakeAcknowledger{}
	c := newDispatchConsumer(t,
		WithPrefetch(10),
		WithConsumerName("reader"),
		AsStream(core.OffsetFirst()),
	)

	c.dispatchOrdered(context.Background(), streamDeliveries(ack, 1),
		HandlerFunc(func(context.Context, *Message) error { return errors.New("nope") }))

	acks, nacks := ack.snapshot()
	if len(nacks) != 0 {
		t.Errorf("a stream delivery was nacked: %v; credit would stall", nacks)
	}
	if len(acks) != 1 {
		t.Fatalf("acks = %v, want the delivery acknowledged for credit", acks)
	}
}

func TestAutoAckLeavesSettlementToTheBroker(t *testing.T) {
	ack := &fakeAcknowledger{}
	c := newDispatchConsumer(t, WithAutoAck())

	c.dispatchOrdered(context.Background(), queueDeliveries(ack, 3),
		HandlerFunc(func(context.Context, *Message) error { return errors.New("nope") }))

	acks, nacks := ack.snapshot()
	if len(acks) != 0 || len(nacks) != 0 {
		t.Fatalf("auto-ack settled by hand: acks=%v nacks=%v", acks, nacks)
	}
}

func TestCheckpointAdvancesWithEverySuccess(t *testing.T) {
	store := &recordingOffsetStore{}
	c := newDispatchConsumer(t,
		WithPrefetch(10),
		WithConsumerName("reader"),
		AsStream(core.OffsetFirst()),
		WithOffsetStore(store),
	)

	c.dispatchOrdered(context.Background(), streamDeliveries(&fakeAcknowledger{}, 3), noopHandler())

	if got := store.snapshot(); len(got) != 3 || got[2] != 2 {
		t.Fatalf("saved offsets = %v, want 0,1,2", got)
	}
}

// The guarantee that makes at-least-once hold on a stream. Moving the
// checkpoint past a message that failed means a restart skips it silently,
// which is data loss that nothing reports.
func TestCheckpointStopsAdvancingAfterAFailureAndNeverCatchesUp(t *testing.T) {
	store := &recordingOffsetStore{}
	c := newDispatchConsumer(t,
		WithPrefetch(10),
		WithConsumerName("reader"),
		AsStream(core.OffsetFirst()),
		WithOffsetStore(store),
	)

	// Offsets 0..4; offset 1 fails and everything after it succeeds.
	c.dispatchOrdered(context.Background(), streamDeliveries(&fakeAcknowledger{}, 5),
		HandlerFunc(func(_ context.Context, m *Message) error {
			if m.Offset == 1 {
				return errors.New("this one is poison")
			}
			return nil
		}))

	saved := store.snapshot()
	for _, off := range saved {
		if off > 0 {
			t.Fatalf("saved offsets = %v; the checkpoint moved past the failure at offset 1, "+
				"so a restart would skip it", saved)
		}
	}
	if len(saved) == 0 {
		t.Fatal("nothing was checkpointed at all; offset 0 succeeded")
	}
}

func TestCheckpointBatchesAndFlushesTheRemainder(t *testing.T) {
	store := &recordingOffsetStore{}
	c := newDispatchConsumer(t,
		WithPrefetch(10),
		WithConsumerName("reader"),
		AsStream(core.OffsetFirst()),
		WithOffsetStore(store),
		WithCheckpointEvery(3),
	)

	// Seven messages at one write per three: writes after 3 and 6, then the
	// session ends and the remainder has to be flushed or offset 6 is lost.
	c.dispatchOrdered(context.Background(), streamDeliveries(&fakeAcknowledger{}, 7), noopHandler())

	saved := store.snapshot()
	if len(saved) != 3 {
		t.Fatalf("saved %d times (%v), want 3: two batches and a flush", len(saved), saved)
	}
	if saved[len(saved)-1] != 6 {
		t.Fatalf("final checkpoint = %d, want 6; the remainder was not flushed", saved[len(saved)-1])
	}
}

func TestClassicQueueDeliveriesAreNeverCheckpointed(t *testing.T) {
	store := &recordingOffsetStore{}
	c := newDispatchConsumer(t,
		WithPrefetch(10),
		WithConsumerName("reader"),
		AsStream(core.OffsetFirst()),
		WithOffsetStore(store),
	)

	// No x-stream-offset header: there is no position to record.
	c.dispatchOrdered(context.Background(), queueDeliveries(&fakeAcknowledger{}, 3), noopHandler())

	if got := store.snapshot(); len(got) != 0 {
		t.Fatalf("checkpointed %v for deliveries that carried no offset", got)
	}
}

// The previous implementation spawned one goroutine per delivery with nothing
// bounding it, so a backlog became as many goroutines as there were messages.
func TestConcurrentDispatchRespectsTheBound(t *testing.T) {
	const concurrency = 4

	ack := &fakeAcknowledger{}
	c := newDispatchConsumer(t, WithConcurrency(concurrency))

	var (
		mu          sync.Mutex
		inFlight    int
		maxInFlight int
	)

	c.dispatchConcurrent(context.Background(), queueDeliveries(ack, 50),
		HandlerFunc(func(context.Context, *Message) error {
			mu.Lock()
			inFlight++
			if inFlight > maxInFlight {
				maxInFlight = inFlight
			}
			mu.Unlock()

			time.Sleep(time.Millisecond)

			mu.Lock()
			inFlight--
			mu.Unlock()
			return nil
		}))

	mu.Lock()
	defer mu.Unlock()
	if maxInFlight > concurrency {
		t.Fatalf("%d handlers ran at once, want at most %d", maxInFlight, concurrency)
	}
	if maxInFlight < 2 {
		t.Fatalf("max in flight was %d; the pool never actually ran in parallel", maxInFlight)
	}

	// Every message still has to be settled, however they were scheduled.
	if acks, _ := ack.snapshot(); len(acks) != 50 {
		t.Fatalf("acknowledged %d of 50", len(acks))
	}
}

// dispatchConcurrent must wait for what is running before it returns, or a
// cancelled consumer drops work it had already taken.
func TestConcurrentDispatchWaitsForInFlightHandlers(t *testing.T) {
	ack := &fakeAcknowledger{}
	c := newDispatchConsumer(t, WithConcurrency(8))

	var finished sync.WaitGroup
	finished.Add(20)
	var completed sync.Map

	c.dispatchConcurrent(context.Background(), queueDeliveries(ack, 20),
		HandlerFunc(func(_ context.Context, m *Message) error {
			time.Sleep(2 * time.Millisecond)
			completed.Store(string(m.Body), true)
			finished.Done()
			return nil
		}))

	count := 0
	completed.Range(func(any, any) bool { count++; return true })
	if count != 20 {
		t.Fatalf("dispatch returned with %d of 20 handlers finished", count)
	}
}
