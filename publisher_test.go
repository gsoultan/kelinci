// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"context"
	"errors"
	"testing"
	"time"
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

	waiter := &pending{done: make(chan struct{})}
	p.mu.Lock()
	p.pending[1] = waiter
	p.byMsgID["msg-1"] = 1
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
	if len(p.pending) != 0 || len(p.byMsgID) != 0 {
		t.Fatalf("bookkeeping leaked: pending=%d byMsgID=%d", len(p.pending), len(p.byMsgID))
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

func TestForgetClearsBothIndexes(t *testing.T) {
	p, err := NewPublisher(testConn())
	if err != nil {
		t.Fatal(err)
	}

	p.mu.Lock()
	p.pending[7] = &pending{done: make(chan struct{})}
	p.byMsgID["msg-7"] = 7
	p.mu.Unlock()

	p.forget(7, "msg-7")

	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.pending) != 0 || len(p.byMsgID) != 0 {
		t.Fatalf("forget left state behind: pending=%v byMsgID=%v", p.pending, p.byMsgID)
	}
}
