// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rabbitmq/amqp091-go"
)

func TestNewPublisherNeedsAConnection(t *testing.T) {
	if _, err := NewPublisher(nil); err == nil {
		t.Fatal("nil connection accepted")
	}
}

// Publish used to return nil the moment the frame reached the socket, which
// says nothing about whether the broker took the message. Confirms are the
// point of the library, so they are on unless switched off.
func TestPublisherConfirmsAreOnByDefault(t *testing.T) {
	p, err := NewPublisher(testConn())
	if err != nil {
		t.Fatal(err)
	}
	if !p.opts.confirms {
		t.Fatal("confirms default to off")
	}

	off, err := NewPublisher(testConn(), WithoutConfirms())
	if err != nil {
		t.Fatal(err)
	}
	if off.opts.confirms {
		t.Fatal("WithoutConfirms did not take effect")
	}
}

func TestPublishAfterCloseReturnsErrClosed(t *testing.T) {
	p, err := NewPublisher(testConn())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	err = p.Publish(context.Background(), "ex", "key", NewMessage([]byte("x")))
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("Publish after Close = %v, want ErrClosed", err)
	}
}

func TestPublisherCloseIsIdempotent(t *testing.T) {
	p, err := NewPublisher(testConn())
	if err != nil {
		t.Fatal(err)
	}

	for range 3 {
		if err := p.Close(); err != nil {
			t.Fatalf("Close returned %v", err)
		}
	}
}

func TestPublishRejectsANilMessage(t *testing.T) {
	p, err := NewPublisher(testConn())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Publish(context.Background(), "ex", "key", nil); err == nil {
		t.Fatal("nil message accepted")
	}
}

// Anything published on a channel that has gone away is never getting a
// confirmation. Leaving those callers blocked is how a publisher deadlocks a
// service after a broker restart.
func TestPendingPublishesFailWhenTheChannelGoesAway(t *testing.T) {
	p, err := NewPublisher(testConn())
	if err != nil {
		t.Fatal(err)
	}

	waiter := &pending{done: make(chan struct{}), msgID: "msg-1"}
	p.mu.Lock()
	p.pending[1] = waiter
	p.mu.Unlock()

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	select {
	case <-waiter.done:
		if !errors.Is(waiter.err, ErrClosed) {
			t.Fatalf("pending publish resolved with %v, want ErrClosed", waiter.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a pending publish was left waiting forever")
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.pending) != 0 {
		t.Fatalf("bookkeeping leaked: %d pending", len(p.pending))
	}
}

// resolve runs from both the confirm drain and the return drain, and a
// returned message is confirmed straight afterwards — so it happens twice for
// the same publish.
func TestPendingResolvesOnceAndKeepsTheFirstAnswer(t *testing.T) {
	w := &pending{done: make(chan struct{})}

	w.resolve(ErrUnroutable)
	w.resolve(ErrNacked)

	select {
	case <-w.done:
	default:
		t.Fatal("resolve did not release the waiter")
	}
	if !errors.Is(w.err, ErrUnroutable) {
		t.Fatalf("err = %v, want the first answer (ErrUnroutable)", w.err)
	}
}

// Returns carry no delivery tag, so they are matched by message id. A
// mandatory publish with no id could never be matched back to its caller.
func TestGeneratedMessageIDsAreUnique(t *testing.T) {
	p, err := NewPublisher(testConn(), WithMandatory())
	if err != nil {
		t.Fatal(err)
	}

	seen := make(map[string]bool, 100)
	for range 100 {
		id := p.newMessageID()
		if id == "" {
			t.Fatal("generated an empty message id")
		}
		if seen[id] {
			t.Fatalf("message id %q was generated twice", id)
		}
		seen[id] = true
	}
}

func TestForgetDropsThePendingEntry(t *testing.T) {
	p, err := NewPublisher(testConn())
	if err != nil {
		t.Fatal(err)
	}

	p.mu.Lock()
	p.pending[7] = &pending{done: make(chan struct{}), msgID: "msg-7"}
	p.mu.Unlock()

	p.forget(7)

	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.pending) != 0 {
		t.Fatalf("forget left state behind: %v", p.pending)
	}
}

// The bug CI caught. An unroutable mandatory publish gets a basic.return and
// then a basic.ack. While those were handled by two goroutines, whichever ran
// first decided the answer, so the same publish reported ErrUnroutable or nil
// depending on scheduling — it passed one CI run and failed the next.
//
// Feeding drain the frames in the order the broker sends them pins the rule:
// the return has to win, even though the ack says Ack=true.
func TestAReturnedMessageBeatsItsAcknowledgement(t *testing.T) {
	p, err := NewPublisher(testConn())
	if err != nil {
		t.Fatal(err)
	}

	waiter := &pending{done: make(chan struct{}), msgID: "msg-1"}
	p.mu.Lock()
	p.pending[1] = waiter
	p.mu.Unlock()

	confirms := make(chan amqp091.Confirmation, 1)
	returns := make(chan amqp091.Return, 1)

	// Broker order: return first, then the ack for the same message.
	returns <- amqp091.Return{
		MessageId: "msg-1", ReplyCode: 312, ReplyText: "NO_ROUTE",
		Exchange: "events", RoutingKey: "nothing.bound",
	}
	confirms <- amqp091.Confirmation{DeliveryTag: 1, Ack: true}
	close(confirms)
	close(returns)

	p.drain(confirms, returns)

	select {
	case <-waiter.done:
	default:
		t.Fatal("drain did not resolve the waiter")
	}
	if !errors.Is(waiter.err, ErrUnroutable) {
		t.Fatalf("err = %v, want ErrUnroutable; the ack was allowed to win", waiter.err)
	}
	if !strings.Contains(waiter.err.Error(), "NO_ROUTE") {
		t.Errorf("error dropped the broker's reason: %v", waiter.err)
	}
}

// A routable publish must still come back clean.
func TestAPlainAcknowledgementResolvesWithNoError(t *testing.T) {
	p, err := NewPublisher(testConn())
	if err != nil {
		t.Fatal(err)
	}

	waiter := &pending{done: make(chan struct{}), msgID: "msg-2"}
	p.mu.Lock()
	p.pending[1] = waiter
	p.mu.Unlock()

	confirms := make(chan amqp091.Confirmation, 2)
	returns := make(chan amqp091.Return)
	confirms <- amqp091.Confirmation{DeliveryTag: 1, Ack: true}
	close(confirms)
	close(returns)

	p.drain(confirms, returns)

	if waiter.err != nil {
		t.Fatalf("err = %v, want nil", waiter.err)
	}
}

// A nack is the broker refusing the message outright.
func TestANackResolvesWithErrNacked(t *testing.T) {
	p, err := NewPublisher(testConn())
	if err != nil {
		t.Fatal(err)
	}

	waiter := &pending{done: make(chan struct{}), msgID: "msg-3"}
	p.mu.Lock()
	p.pending[1] = waiter
	p.mu.Unlock()

	confirms := make(chan amqp091.Confirmation, 1)
	returns := make(chan amqp091.Return)
	confirms <- amqp091.Confirmation{DeliveryTag: 1, Ack: false}
	close(confirms)
	close(returns)

	p.drain(confirms, returns)

	if !errors.Is(waiter.err, ErrNacked) {
		t.Fatalf("err = %v, want ErrNacked", waiter.err)
	}
}

// When the channel goes away, anything still waiting is never getting an
// answer; leaving those callers blocked deadlocks the service.
func TestDrainFailsWhatIsLeftWhenTheChannelCloses(t *testing.T) {
	p, err := NewPublisher(testConn())
	if err != nil {
		t.Fatal(err)
	}

	waiter := &pending{done: make(chan struct{}), msgID: "msg-4"}
	p.mu.Lock()
	p.pending[9] = waiter
	p.mu.Unlock()

	confirms := make(chan amqp091.Confirmation)
	returns := make(chan amqp091.Return)
	close(confirms)
	close(returns)

	p.drain(confirms, returns)

	select {
	case <-waiter.done:
		if !errors.Is(waiter.err, ErrConnectionClosed) {
			t.Fatalf("err = %v, want ErrConnectionClosed", waiter.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a pending publish was left waiting forever")
	}
}
