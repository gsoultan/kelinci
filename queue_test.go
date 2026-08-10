package kelinci

import (
	"testing"
	"time"
)

// Declare was the one topology method that discarded the channel error, so it
// ran QueueDeclare on a nil *amqp091.Channel. That does not panic: amqp091
// reaches the nil receiver inside Channel.IsClosed, where the atomic load
// spins, so the call never returns and never reports anything — a goroutine
// burning a core with no stack trace to find it by.
//
// Close sets conn to nil, so this is the state after every connection drop,
// which is exactly when topology gets re-declared.
//
// The timeout is the assertion. Without it a regression hangs the test binary
// until the whole run is killed.
func TestQueueDeclareReturnsAnErrorWhenNotConnected(t *testing.T) {
	q := NewQueue(newTestConnection())

	done := make(chan error, 1)
	go func() {
		_, err := q.Declare("some.queue")
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected an error from Declare when not connected")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Declare never returned: the discarded channel error left a nil " +
			"*amqp091.Channel spinning inside IsClosed")
	}
}

// Bind and Exchange.Declare were already guarded. Pin all three together so
// the next method added to the topology surface has an obvious template.
func TestTopologyMethodsReportNotConnected(t *testing.T) {
	conn := newTestConnection()

	if err := NewQueue(conn).Bind("some.queue", "key", "some.exchange"); err == nil {
		t.Error("Queue.Bind returned no error when not connected")
	}
	if err := NewExchange(conn).Declare("some.exchange", "direct"); err == nil {
		t.Error("Exchange.Declare returned no error when not connected")
	}
}
