package kelinci

import (
	"context"
	"fmt"
	"sync"

	"github.com/rabbitmq/amqp091-go"
)

type Publisher interface {
	Publish(ctx context.Context, exchange string, key string, msg amqp091.Publishing) error
	Connection() *Connection
	SetConnection(connection *Connection)
	Mandatory() bool
	SetMandatory(mandatory bool)
	Immediate() bool
	SetImmediate(immediate bool)
	Message() amqp091.Publishing
	SetMessage(message amqp091.Publishing)
	Exchange() string
	SetExchange(exchange string)
	Key() string
	SetKey(key string)
}

type publisher struct {
	// mu guards every field below it.
	//
	// Publish wrote exchange, key and message on each call, so a Publisher
	// shared between goroutines — which is the normal way to use one — raced
	// on all three. The accessors read the same fields, so they raced too.
	//
	// The fields are kept rather than removed because Exchange, Key and
	// Message are part of the published API; a patch release is not the place
	// to change what they report.
	mu sync.Mutex

	connection *Connection
	mandatory  bool
	immediate  bool
	message    amqp091.Publishing
	exchange   string
	key        string
}

func (p *publisher) Exchange() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exchange
}

func (p *publisher) SetExchange(exchange string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exchange = exchange
}

func (p *publisher) Key() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.key
}

func (p *publisher) SetKey(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.key = key
}

func (p *publisher) Connection() *Connection {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connection
}

func (p *publisher) SetConnection(connection *Connection) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.connection = connection
}

func (p *publisher) Mandatory() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mandatory
}

func (p *publisher) SetMandatory(mandatory bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mandatory = mandatory
}

func (p *publisher) Immediate() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.immediate
}

func (p *publisher) SetImmediate(immediate bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.immediate = immediate
}

func (p *publisher) Message() amqp091.Publishing {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.message
}

func (p *publisher) SetMessage(message amqp091.Publishing) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.message = message
}

func (p *publisher) Publish(ctx context.Context, exchange string, key string, msg amqp091.Publishing) (err error) {
	// Everything this call needs is read once, under the lock. SetConnection
	// and the flag setters write these, so reading them piecemeal across the
	// call would race with a caller reconfiguring the publisher.
	p.mu.Lock()
	p.exchange = exchange
	p.key = key
	p.message = msg
	connection, mandatory, immediate := p.connection, p.mandatory, p.immediate
	p.mu.Unlock()

	// Redial only when the connection is actually down. This previously read
	// from the connection's error channel, which receives only on close — so
	// every publish blocked until the connection dropped, and worked at all
	// only because Close had closed the channel.
	if !connection.IsConnected() {
		if err := connection.Reconnect(); err != nil {
			return fmt.Errorf("kelinci: reconnect before publish: %w", err)
		}
	}

	var channel *amqp091.Channel
	if channel, err = connection.Channel(); err != nil {
		return err
	}
	defer func() { _ = channel.Close() }()

	// The arguments are published, not the fields. Reading the fields back
	// here would let a concurrent Publish swap the exchange or body out from
	// under this one between the write above and the send.
	return channel.PublishWithContext(ctx, exchange, key, mandatory, immediate, msg)
}

func NewPublisher(connection *Connection) Publisher {
	a := new(publisher)
	a.connection = connection
	return a
}
