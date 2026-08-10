// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"time"
)

// Args is a table of broker arguments.
//
// It is a plain map rather than amqp091.Table so that declaring a stream does
// not drag an AMQP 0.9.1 type into the vocabulary the native stream transport
// also has to speak.
type Args map[string]any

// Message is a broker message, in terms that do not name a transport.
//
// The public API used to hand out amqp091.Delivery and amqp091.Publishing
// directly. Neither type exists in the stream protocol, so a second transport
// could not be put behind the same interfaces; this is the type that lets
// kelinci/stream exist.
type Message struct {
	Body        []byte
	ContentType string
	MessageID   string
	Headers     map[string]any
	Timestamp   time.Time
	Priority    uint8

	// Transient drops the message when the broker restarts.
	//
	// The flag is negative so that the zero value is the durable one. A
	// Message built as a literal is persistent unless it opts out, rather than
	// silently losing data because a field went unset.
	Transient bool

	// Set on delivery, ignored on publish.
	Exchange    string
	RoutingKey  string
	Redelivered bool

	// Offset is the message's position in a stream, and HasOffset separates
	// "position zero" — a real, common offset — from "not from a stream".
	Offset    uint64
	HasOffset bool
}

// NewMessage builds a persistent message with the given body.
func NewMessage(body []byte) *Message {
	return &Message{Body: body}
}

// Handler processes one message.
//
// Returning nil acknowledges it. Returning an error wrapping ErrRequeue puts
// it back on the queue; any other error dead-letters it. A handler never
// acknowledges by hand, which is what made the old amqp091.Delivery signature
// so easy to get wrong.
//
// It is an interface rather than a bare function for the same reason
// http.Handler is: everything a consumer actually needs around the business
// logic — bounded retry, dead-letter routing, tracing, metrics, idempotency —
// is a decorator, and decorators need something to wrap.
type Handler interface {
	Handle(ctx context.Context, m *Message) error
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, m *Message) error

// Handle calls f.
func (f HandlerFunc) Handle(ctx context.Context, m *Message) error { return f(ctx, m) }

// Middleware wraps a Handler in another one.
type Middleware func(Handler) Handler

// Chain wraps h in mw, outermost first.
//
// Chain(h, logging, retry) calls logging, which calls retry, which calls h —
// the order the arguments are read in.
func Chain(h Handler, mw ...Middleware) Handler {
	for i := len(mw) - 1; i >= 0; i-- {
		if mw[i] != nil {
			h = mw[i](h)
		}
	}
	return h
}
