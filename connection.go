// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/rabbitmq/amqp091-go"
)

// RecoveryHook runs on a fresh channel after every successful dial.
//
// This is how topology survives a reconnect. Without it the consumer redialled
// and went straight to basic.consume, so a broker restart — or an auto-delete
// queue — left it retrying a queue that no longer existed, forever.
type RecoveryHook func(ctx context.Context, ch *amqp091.Channel) error

// ConnectionOption configures a Connection at construction.
type ConnectionOption func(*Connection)

// WithLogger routes the connection's logging somewhere. The default discards.
func WithLogger(l *slog.Logger) ConnectionOption {
	return func(c *Connection) { c.log = orNopLogger(l) }
}

// WithBackoff replaces the redial schedule.
func WithBackoff(b Backoff) ConnectionOption {
	return func(c *Connection) { c.backoff = b }
}

// Connection is a broker connection that redials itself.
type Connection struct {
	cfg     Config
	name    string
	log     *slog.Logger
	backoff Backoff

	// reconnectMu serialises the whole close-then-dial sequence.
	//
	// The previous mutex guarded field access but never the sequence, so every
	// consumer sharing a connection could reconnect at once: one dialled
	// successfully and the next, already past its own IsConnected check,
	// closed the fresh connection out from under it. Recovery flapped hardest
	// under exactly the load that needed it to work.
	reconnectMu sync.Mutex

	mu     sync.Mutex
	conn   *amqp091.Connection
	lost   chan error
	gen    uint64
	closed bool

	hooksMu sync.Mutex
	hooks   []RecoveryHook

	// dialer is amqp091.DialConfig. It is a field so that tests can observe
	// how many dials actually happen, which is the only way to assert that
	// concurrent callers collapse into one.
	dialer func(uri string, cfg amqp091.Config) (*amqp091.Connection, error)
}

// NewConnection builds a connection. It does not dial; Ensure does.
//
// There is no package-level pool any more. The old one never evicted, so Close
// left a dead connection in the map to be handed to every later caller, and it
// ignored the config argument whenever the name already existed. Use a
// Registry when connections need sharing by name.
func NewConnection(name string, cfg Config, opts ...ConnectionOption) *Connection {
	c := &Connection{
		cfg:     cfg,
		name:    name,
		log:     nopLogger,
		backoff: DefaultBackoff(),
		lost:    make(chan error, 1),
		dialer:  amqp091.DialConfig,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Name returns the connection's name.
func (c *Connection) Name() string { return c.name }

// Generation counts successful dials. It changes on every reconnect, which
// makes "which connection was this channel from?" answerable in a log.
func (c *Connection) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// IsConnected reports whether the broker connection is currently usable.
func (c *Connection) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn != nil && !c.conn.IsClosed()
}

// Channel opens a channel on the current connection.
//
// It returns ErrNotConnected rather than a nil *amqp091.Channel. Handing out
// the nil was not a panic but a hang: amqp091 reaches the nil receiver inside
// Channel.IsClosed, where the atomic load spins with no error and no stack.
func (c *Connection) Channel() (*amqp091.Channel, error) {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()

	if conn == nil || conn.IsClosed() {
		return nil, ErrNotConnected
	}

	ch, err := conn.Channel()
	if err != nil {
		return nil, fmt.Errorf("kelinci: opening channel: %w", err)
	}
	return ch, nil
}

// OnRecover registers a hook to run after every successful dial, including the
// first. Hooks run in registration order on a single shared channel.
func (c *Connection) OnRecover(h RecoveryHook) {
	if h == nil {
		return
	}
	c.hooksMu.Lock()
	defer c.hooksMu.Unlock()
	c.hooks = append(c.hooks, h)
}

// DeclareTopology declares t now and re-declares it after every reconnect.
func (c *Connection) DeclareTopology(ctx context.Context, t Topology) error {
	if t.IsEmpty() {
		return nil
	}

	c.OnRecover(func(_ context.Context, ch *amqp091.Channel) error {
		return t.declare(ch)
	})

	if err := c.Ensure(ctx); err != nil {
		return err
	}

	// If Ensure had to dial, the hook above already ran and this repeats it.
	// Declaring is idempotent in AMQP, so the cost is one round trip on a
	// cold start rather than a branch that has to reason about who dialled.
	ch, err := c.Channel()
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()

	return t.declare(ch)
}

// Ensure connects if the connection is down, and is safe to call from any
// number of goroutines: only one of them dials.
//
// It retries with backoff until ctx is done, so the caller's deadline is what
// bounds it. A publisher should pass a context with a timeout; a consumer
// passes its long-lived one.
func (c *Connection) Ensure(ctx context.Context) error {
	if c.IsConnected() {
		return nil
	}

	c.reconnectMu.Lock()
	defer c.reconnectMu.Unlock()

	// Another goroutine may have dialled while we waited for the lock.
	if c.IsConnected() {
		return nil
	}
	if c.isClosed() {
		return ErrClosed
	}

	_ = c.closeCurrent()

	// lastErr is kept so that giving up reports why the broker would not take
	// us — "connection refused" is what someone reading this needs — rather
	// than the bare context deadline, which says only that time ran out.
	var lastErr error

	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			if lastErr == nil {
				return err
			}
			return fmt.Errorf("kelinci: gave up dialling %s after %d attempts: %w",
				c.cfg.SafeUri(), attempt, lastErr)
		}

		err := c.dial(ctx)
		if err == nil {
			return nil
		}
		lastErr = err

		c.log.Warn("kelinci: dial failed",
			"connection", c.name, "uri", c.cfg.SafeUri(),
			"attempt", attempt+1, "error", err)

		if waitErr := c.backoff.Wait(ctx, attempt); waitErr != nil {
			return fmt.Errorf("kelinci: gave up dialling %s after %d attempts: %w",
				c.cfg.SafeUri(), attempt+1, lastErr)
		}
	}
}

// Reconnect drops the current connection and dials again.
func (c *Connection) Reconnect(ctx context.Context) error {
	c.reconnectMu.Lock()
	_ = c.closeCurrent()
	c.reconnectMu.Unlock()

	return c.Ensure(ctx)
}

func (c *Connection) dial(ctx context.Context) error {
	if err := c.cfg.Validate(); err != nil {
		return err
	}

	conn, err := c.dialer(c.cfg.GetUri(), dialConfig(c.cfg))
	if err != nil {
		return fmt.Errorf("kelinci: dialling %s: %w", c.cfg.SafeUri(), err)
	}
	if conn == nil {
		return fmt.Errorf("kelinci: dialling %s: %w", c.cfg.SafeUri(), ErrNotConnected)
	}

	notifyClose := make(chan *amqp091.Error, 1)
	conn.NotifyClose(notifyClose)

	// A fresh lost channel per connection, so a signal from the previous one
	// cannot be mistaken for this one dropping.
	lost := make(chan error, 1)

	c.mu.Lock()
	c.conn = conn
	c.lost = lost
	c.gen++
	gen := c.gen
	c.mu.Unlock()

	go c.watch(notifyClose, lost, gen)

	if err := c.runHooks(ctx, conn); err != nil {
		// A connection whose topology could not be restored is not usable;
		// dropping it sends us round the backoff loop rather than handing out
		// a connection that will fail at basic.consume instead.
		_ = conn.Close()
		return err
	}

	c.log.Info("kelinci: connected",
		"connection", c.name, "uri", c.cfg.SafeUri(), "generation", gen)
	return nil
}

// watch turns the broker's close notification into a signal on lost.
//
// The send is non-blocking and lost is never closed. The previous version
// closed it in Close while this goroutine was still live, so the next drop
// panicked with "send on closed channel" — in a bare goroutine, unrecoverable,
// taking the process with it.
func (c *Connection) watch(notifyClose chan *amqp091.Error, lost chan error, gen uint64) {
	reason, ok := <-notifyClose

	err := ErrConnectionClosed
	if ok && reason != nil {
		err = fmt.Errorf("%w: %s", ErrConnectionClosed, reason.Error())
	}

	select {
	case lost <- err:
	default:
	}

	c.log.Warn("kelinci: connection lost",
		"connection", c.name, "generation", gen, "error", err)
}

func (c *Connection) runHooks(ctx context.Context, conn *amqp091.Connection) error {
	c.hooksMu.Lock()
	hooks := make([]RecoveryHook, len(c.hooks))
	copy(hooks, c.hooks)
	c.hooksMu.Unlock()

	if len(hooks) == 0 {
		return nil
	}

	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("kelinci: opening recovery channel: %w", err)
	}
	defer func() { _ = ch.Close() }()

	for _, h := range hooks {
		if err := h(ctx, ch); err != nil {
			return fmt.Errorf("kelinci: recovery: %w", err)
		}
	}
	return nil
}

// Lost returns a channel that receives once when the current connection drops.
//
// Re-read it after each reconnect: a fresh channel is installed per dial, and
// one held across a reconnect belongs to the connection that already died.
func (c *Connection) Lost() <-chan error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lost
}

// Close closes the connection for good. Later calls to Ensure return ErrClosed.
// Safe to call repeatedly and on a connection that was never dialled.
func (c *Connection) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()

	return c.closeCurrent()
}

func (c *Connection) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *Connection) closeCurrent() error {
	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.mu.Unlock()

	if conn != nil && !conn.IsClosed() {
		return conn.Close()
	}
	return nil
}
