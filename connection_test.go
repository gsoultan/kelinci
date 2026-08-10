// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gsoultan/kelinci/core"
	"github.com/rabbitmq/amqp091-go"
)

func testConfig() Config {
	return Config{Host: "127.0.0.1:1", UserName: "guest", Password: "s3cret", VHost: "/"}
}

// fastBackoff keeps redial tests from spending real time asleep.
func fastBackoff() Backoff {
	return Backoff{Min: time.Millisecond, Max: 2 * time.Millisecond, Factor: 1, Jitter: 0}
}

func newTestConnection() *Connection {
	return NewConnection("test", testConfig(), WithBackoff(fastBackoff()))
}

// The fatal one. Close used to close the channel that the connection's close
// watcher sends on. Reconnect calls Close first, and bootstrap reconnects at
// startup, so every connection was armed from boot: the next drop panicked in
// a bare goroutine, unrecoverable, taking the process with it.
func TestCloseDoesNotCloseTheLostChannel(t *testing.T) {
	c := newTestConnection()
	lost := c.Lost()

	_ = c.Close()

	select {
	case _, open := <-lost:
		if !open {
			t.Fatal("Close closed the lost channel; the close watcher will panic sending on it")
		}
	default: // still open with nothing buffered, which is correct
	}

	// A send must still be safe — this is what the watcher goroutine does.
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("sending after Close panicked: %v", r)
			}
		}()
		select {
		case c.lost <- ErrConnectionClosed:
		default:
		}
	}()
}

// Close runs on every reconnect and on shutdown paths that may fire twice.
func TestCloseIsIdempotent(t *testing.T) {
	c := newTestConnection()

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("repeated Close panicked: %v", r)
		}
	}()
	for range 3 {
		if err := c.Close(); err != nil {
			t.Fatalf("Close returned %v", err)
		}
	}
}

// Close sets conn to nil, so any use afterwards used to hand out a nil
// *amqp091.Channel — which does not panic, it spins inside IsClosed.
func TestChannelReportsNotConnected(t *testing.T) {
	c := newTestConnection()

	ch, err := c.Channel()
	if !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Channel err = %v, want ErrNotConnected", err)
	}
	if ch != nil {
		t.Fatal("Channel returned a channel while not connected")
	}
	if c.IsConnected() {
		t.Fatal("IsConnected must be false before Ensure")
	}
}

func TestEnsureAfterCloseReturnsErrClosed(t *testing.T) {
	c := newTestConnection()
	_ = c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if err := c.Ensure(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("Ensure after Close = %v, want ErrClosed", err)
	}
}

// The dial error interpolated GetUri, which embeds the password, so a
// connection failure wrote the broker credentials into the log.
func TestEnsureReportsWhyItFailedWithoutLeakingThePassword(t *testing.T) {
	c := newTestConnection()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	err := c.Ensure(ctx)
	if err == nil {
		t.Skip("something is listening on 127.0.0.1:1")
	}

	if strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("the password reached the error message: %s", err)
	}
	if !strings.Contains(err.Error(), core.Redacted) {
		t.Fatalf("expected a redacted uri, got: %s", err)
	}
	// Giving up must say why the broker refused us, not merely that time ran
	// out; a bare context deadline is undiagnosable.
	if strings.Contains(err.Error(), "context deadline exceeded") &&
		!strings.Contains(err.Error(), "gave up dialling") {
		t.Fatalf("error lost the underlying dial failure: %s", err)
	}
}

// Every consumer sharing a connection reconnects when it sees the connection
// down. The old code guarded field access but never the close-then-dial
// sequence, so they all dialled at once and closed each other's fresh
// connections. maxInFlight is the assertion: one dial at a time, or none of
// the rest of the design holds.
func TestEnsureCollapsesConcurrentCallersIntoOneDial(t *testing.T) {
	var (
		mu          sync.Mutex
		inFlight    int
		maxInFlight int
		dials       int
	)

	c := NewConnection("single-flight", testConfig(), WithBackoff(fastBackoff()))
	c.dialer = func(string, amqp091.Config) (*amqp091.Connection, error) {
		mu.Lock()
		inFlight++
		dials++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		mu.Unlock()

		time.Sleep(2 * time.Millisecond)

		mu.Lock()
		inFlight--
		mu.Unlock()

		return nil, errors.New("refused")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.Ensure(ctx); err == nil {
				t.Error("Ensure succeeded against a dialer that always fails")
			}
		}()
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()

	if maxInFlight != 1 {
		t.Fatalf("%d dials ran at once; the close-then-dial sequence is not serialised", maxInFlight)
	}
	if dials == 0 {
		t.Fatal("never dialled at all")
	}
	if c.Generation() != 0 {
		t.Fatalf("generation = %d after only failed dials", c.Generation())
	}
}

// A dialer that reports success but hands back nothing must not be recorded as
// a live connection, or Channel starts handing out nil again.
func TestDialRejectsANilConnection(t *testing.T) {
	c := NewConnection("nil-conn", testConfig(), WithBackoff(fastBackoff()))
	c.dialer = func(string, amqp091.Config) (*amqp091.Connection, error) {
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	if err := c.Ensure(ctx); err == nil {
		t.Fatal("Ensure accepted a nil connection")
	}
	if c.IsConnected() {
		t.Fatal("IsConnected true after a nil connection")
	}
}

func TestEnsureStopsPromptlyWhenTheContextIsCancelled(t *testing.T) {
	c := NewConnection("cancel", testConfig(),
		WithBackoff(Backoff{Min: time.Hour, Max: time.Hour, Factor: 1}))
	c.dialer = func(string, amqp091.Config) (*amqp091.Connection, error) {
		return nil, errors.New("refused")
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	if err := c.Ensure(ctx); err == nil {
		t.Fatal("expected an error")
	}
	// An hour of backoff must not outlive a cancelled context.
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Ensure took %s to notice cancellation", elapsed)
	}
}

func TestSafeUriRedactsThePassword(t *testing.T) {
	cfg := testConfig()

	if !strings.Contains(cfg.GetUri(), "s3cret") {
		t.Fatal("GetUri is expected to carry the password; it is used to dial")
	}
	if strings.Contains(cfg.SafeUri(), "s3cret") {
		t.Fatalf("SafeUri leaked the password: %s", cfg.SafeUri())
	}
}
