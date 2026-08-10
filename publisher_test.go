package kelinci

import (
	"context"
	"sync"
	"testing"

	"github.com/rabbitmq/amqp091-go"
)

// A Publisher is normally shared: built once at startup, used from every
// request goroutine. Every field it exposes was read and written without any
// synchronisation, so the accessors raced with each other and with Publish.
//
// The assertion here is the race detector; run with -race or this proves
// nothing.
func TestPublisherAccessorsAreSafeUnderConcurrentUse(t *testing.T) {
	p := NewPublisher(newTestConnection())

	var wg sync.WaitGroup
	for i := 0; i < 25; i++ {
		wg.Add(2)

		go func() {
			defer wg.Done()
			p.SetExchange("events")
			p.SetKey("user.created")
			p.SetMessage(amqp091.Publishing{Body: []byte("payload")})
			p.SetMandatory(true)
		}()

		go func() {
			defer wg.Done()
			_ = p.Exchange()
			_ = p.Key()
			_ = p.Message()
			_ = p.Mandatory()
		}()
	}
	wg.Wait()
}

// Publish wrote exchange, key and message into the publisher on every call,
// which raced with any concurrent publish or accessor read.
//
// There is no broker here, so every publish fails at the redial — that is
// fine. The writes happen before the connection is touched, so the racing
// paths are still exercised.
func TestConcurrentPublishDoesNotRaceWithTheAccessors(t *testing.T) {
	p := NewPublisher(newTestConnection())
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := 0; i < 25; i++ {
		wg.Add(2)

		go func() {
			defer wg.Done()
			// Fails to dial 127.0.0.1:1, which is expected and irrelevant.
			_ = p.Publish(ctx, "events", "user.created",
				amqp091.Publishing{Body: []byte("payload")})
		}()

		go func() {
			defer wg.Done()
			_ = p.Exchange()
			_ = p.Key()
			_ = p.Message()
		}()
	}
	wg.Wait()
}

// The message that goes on the wire has to be the one passed in, not whatever
// a concurrent call left in the fields between the write and the send.
func TestPublishRecordsWhatItWasGiven(t *testing.T) {
	p := NewPublisher(newTestConnection())

	_ = p.Publish(context.Background(), "events", "user.created",
		amqp091.Publishing{Body: []byte("payload")})

	if got := p.Exchange(); got != "events" {
		t.Errorf("Exchange() = %q, want %q", got, "events")
	}
	if got := p.Key(); got != "user.created" {
		t.Errorf("Key() = %q, want %q", got, "user.created")
	}
	if got := string(p.Message().Body); got != "payload" {
		t.Errorf("Message().Body = %q, want %q", got, "payload")
	}
}
