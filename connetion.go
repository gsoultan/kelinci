package kelinci

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/rabbitmq/amqp091-go"
)

var (
	poolMu sync.Mutex
	pool   = make(map[string]*Connection)
)

// ErrConnectionClosed is delivered on Lost when the broker connection drops.
var ErrConnectionClosed = errors.New("connection closed")

type Connection struct {
	config Config
	name   string

	// mu guards conn and lost across Connect, Close and Reconnect, which are
	// called from separate goroutines: the consume loop reconnects while the
	// close watcher is still running.
	mu   sync.Mutex
	conn *amqp091.Connection

	// lost is signalled once when the current connection drops.
	//
	// It is buffered and replaced on each Connect rather than closed. The
	// previous implementation closed it in Close and then had Connect spawn a
	// watcher that sent on it, so any drop after a Reconnect panicked with
	// "send on closed channel" — unrecoverable, in a bare goroutine, taking
	// the process with it. Since Reconnect calls Close first, every connection
	// was armed that way from startup.
	lost chan error

	NotifyConfirm chan amqp091.Confirmation
	NotifyClose   chan *amqp091.Error
}

// NewConnection returns the pooled connection for name, creating it if needed.
func NewConnection(name string, config Config) *Connection {
	poolMu.Lock()
	defer poolMu.Unlock()

	if c, ok := pool[name]; ok {
		return c
	}
	c := &Connection{
		name:   name,
		config: config,
		lost:   make(chan error, 1),
	}
	pool[name] = c
	return c
}

// GetConnection returns the pooled connection for name, or nil.
func (c *Connection) GetConnection(name string) *Connection {
	poolMu.Lock()
	defer poolMu.Unlock()
	return pool[name]
}

// Channel opens a channel on the current connection.
//
// Returns an error rather than panicking when there is no connection; Close
// sets conn to nil, so the previous version nil-dereferenced on any use after
// close.
func (c *Connection) Channel() (*amqp091.Channel, error) {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()

	if conn == nil || conn.IsClosed() {
		return nil, errors.New("kelinci: not connected")
	}
	return conn.Channel()
}

// IsConnected reports whether the broker connection is currently usable.
func (c *Connection) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn != nil && !c.conn.IsClosed()
}

// Connect dials the broker.
func (c *Connection) Connect() error {
	conn, err := amqp091.Dial(c.config.GetUri())
	if err != nil {
		return fmt.Errorf("kelinci: dialling %s: %w", c.config.SafeUri(), err)
	}

	notifyClose := make(chan *amqp091.Error, 1)
	conn.NotifyClose(notifyClose)

	// A fresh lost channel per connection, so a signal from a previous
	// connection cannot be mistaken for this one dropping.
	lost := make(chan error, 1)

	c.mu.Lock()
	c.conn = conn
	c.lost = lost
	c.NotifyClose = notifyClose
	c.NotifyConfirm = make(chan amqp091.Confirmation, 1)
	c.mu.Unlock()

	go func() {
		reason, ok := <-notifyClose
		err := ErrConnectionClosed
		if ok && reason != nil {
			err = fmt.Errorf("%w: %s", ErrConnectionClosed, reason.Error())
		}
		// Non-blocking: nobody may be watching, and the watcher must not
		// outlive the connection waiting for a reader.
		select {
		case lost <- err:
		default:
		}
	}()

	return nil
}

// Lost returns a channel that receives once when the current connection drops.
//
// Re-read it after each Reconnect: Connect installs a new channel, and the one
// held across a reconnect belongs to the old connection.
func (c *Connection) Lost() <-chan error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lost
}

// OnClosedConnection blocks until the current connection drops.
func (c *Connection) OnClosedConnection() error {
	return <-c.Lost()
}

// ReconnectDelay is how long Reconnect waits before redialling.
var ReconnectDelay = 5 * time.Second

// Reconnect closes the current connection and dials again.
//
// It no longer sleeps before the first dial when there is nothing to close, so
// startup is not delayed by ReconnectDelay for a connection that was never up.
func (c *Connection) Reconnect() error {
	hadConnection := c.IsConnected()
	c.Close()

	if hadConnection {
		time.Sleep(ReconnectDelay)
	}
	return c.Connect()
}

// Close closes the broker connection. Safe to call repeatedly and on a
// connection that was never dialled.
//
// It no longer closes the lost channel: the close watcher sends on it, and
// closing under a live sender is what produced the panic.
func (c *Connection) Close() {
	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.mu.Unlock()

	if conn != nil && !conn.IsClosed() {
		_ = conn.Close()
	}
}
